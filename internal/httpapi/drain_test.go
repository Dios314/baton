package httpapi

import (
	"alwayson/internal/core"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func drainRequest(t *testing.T, h http.Handler, method, path string) core.DrainStatus {
	t.Helper()
	r := httptest.NewRequest(method, "http://localhost"+path, nil)
	r.RemoteAddr = "127.0.0.1:9000"
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	var st core.DrainStatus
	var fields map[string]any
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &st) != nil || json.Unmarshal(w.Body.Bytes(), &fields) != nil ||
		len(fields) != 3 || fields["draining"] != st.Draining || fields["active"] != float64(st.Active) || fields["drained"] != st.Drained {
		t.Fatalf("%s %s: %d %s", method, path, w.Code, w.Body.String())
	}
	return st
}

func TestDrainLocalOnly(t *testing.T) {
	s := &Service{gate: new(core.DrainGate)}
	mux := http.NewServeMux()
	s.drainRoutes(mux)
	for _, tc := range []struct{ method, path, peer, host string }{
		{"POST", "/daemon/drain", "10.0.0.1:80", "localhost"},
		{"GET", "/daemon/drain", "127.0.0.1:80", "untrusted.test"},
		{"POST", "/daemon/resume", "invalid", "localhost:8787"},
	} {
		r := httptest.NewRequest(tc.method, tc.path, nil)
		r.RemoteAddr, r.Host = tc.peer, tc.host
		r.Header.Set("X-Forwarded-For", "127.0.0.1")
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		if w.Code != 404 || s.gate.Status().Draining {
			t.Fatal(tc, w.Code)
		}
	}
	if st := drainRequest(t, mux, "GET", "/daemon/drain"); st != (core.DrainStatus{}) {
		t.Fatal(st)
	}
	for range 2 {
		if st := drainRequest(t, mux, "POST", "/daemon/drain"); !st.Draining || !st.Drained || st.Active != 0 {
			t.Fatal(st)
		}
	}
	if st := drainRequest(t, mux, "POST", "/daemon/resume"); st != (core.DrainStatus{}) {
		t.Fatal(st)
	}
}

func TestDrainSharedServicesNewProjectsAndRestart(t *testing.T) {
	calls := make(chan string, 4)
	host := &apiHost{infos: apiChatInfos(), fn: func(in core.Turn, _ *core.Tools) (core.Output, error) {
		calls <- in.Project.ID
		return core.Output{Outcome: "silent"}, nil
	}}
	root := t.TempDir()
	gate := new(core.DrainGate)
	open := func(dir string) *Service {
		t.Helper()
		s, err := NewWithDrain(dir, host, nil, true, gate)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	enqueue := func(s *Service, id, key string) {
		t.Helper()
		p, err := s.get(id)
		if err != nil {
			t.Fatal(err)
		}
		ev, err := p.Enqueue(core.Event{Thread: "main", Type: "user.message", Key: key, Source: "test", Payload: map[string]any{"text": key}})
		if err != nil {
			t.Fatal(err)
		}
		if ok, err := p.Step(t.Context(), host, nil); err != nil || ok {
			t.Fatal(ok, err)
		}
		got, err := p.Event(ev.ID)
		if err != nil || got.State != "pending" || got.Attempts != 0 {
			t.Fatal(got, err)
		}
	}
	wait := func() string {
		t.Helper()
		select {
		case id := <-calls:
			return id
		case <-time.After(4 * time.Second):
			t.Fatal("queued work did not resume")
			return ""
		}
	}
	func() {
		local := open(root)
		defer local.Close()
		preview := open(t.TempDir())
		defer preview.Close()
		mux := http.NewServeMux()
		local.drainRoutes(mux)
		if _, err := preview.create(Create{ID: "demo", Title: "demo"}, nil); err != nil {
			t.Fatal(err)
		}
		drainRequest(t, mux, "POST", "/daemon/drain")
		if _, err := local.create(Create{ID: "new", Title: "new"}, nil); err != nil {
			t.Fatal(err)
		}
		enqueue(preview, "demo", "first")
		enqueue(local, "new", "first")
		drainRequest(t, mux, "POST", "/daemon/resume")
		if a, b := wait(), wait(); a == b {
			t.Fatal("expected one run per service", a, b)
		}
		drainRequest(t, mux, "POST", "/daemon/drain")
		for until := time.Now().Add(4 * time.Second); !drainRequest(t, mux, "GET", "/daemon/drain").Drained; time.Sleep(5 * time.Millisecond) {
			if time.Now().After(until) {
				t.Fatal("drain never completed")
			}
		}
		enqueue(local, "new", "second")
	}()
	restarted, err := New(root, host, nil, true)
	if err != nil {
		t.Fatal(err)
	}
	defer restarted.Close()
	if restarted.gate.Status().Draining || wait() != "new" {
		t.Fatal("restart did not recover pending work")
	}
}

func TestDrainHTTPAllowsCallbackUntilProviderExit(t *testing.T) {
	started, exit := make(chan string, 1), make(chan struct{}, 1)
	host := &apiHost{infos: apiChatInfos(), fn: func(in core.Turn, tools *core.Tools) (core.Output, error) {
		if err := tools.BeginExternal(); err != nil {
			return core.Output{}, err
		}
		unbind := tools.BindSession(t.Context(), in, func(*core.Tools) error { return nil })
		defer unbind()
		started <- in.RunID
		<-exit
		return core.Output{Tokens: 19}, nil
	}}
	s, err := New(t.TempDir(), host, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	defer close(exit)
	controls, mux := http.NewServeMux(), http.NewServeMux()
	s.drainRoutes(controls)
	mux.Handle("/api/daemon/", http.StripPrefix("/api", controls))
	mux.Handle("/", s.Handler(""))
	server := httptest.NewServer(mux)
	defer server.Close()
	api := server.URL + "/api"
	base := api + "/projects/live"
	req(t, "POST", api+"/projects", Create{ID: "live", Title: "live"}, 200)
	req(t, "POST", base+"/events", core.Event{Thread: "main", Key: "one", Payload: map[string]any{"text": "first"}}, 200)
	var id string
	select {
	case id = <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("provider did not start")
	}
	req(t, "POST", api+"/daemon/drain", nil, 200)
	req(t, "GET", base+"/context?run_id="+id, nil, 200)
	req(t, "POST", base+"/runs/"+id+"/actions", core.RunAction{Action: "send", Message: "ok"}, 200)
	if st := read[core.DrainStatus](t, api+"/daemon/drain"); !st.Draining || st.Drained || st.Active < 1 {
		t.Fatal(st)
	}
	exit <- struct{}{}
	for until := time.Now().Add(5 * time.Second); !read[core.DrainStatus](t, api+"/daemon/drain").Drained; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(until) {
			t.Fatal("provider exit not observed")
		}
	}
	if run := read[core.Run](t, base+"/runs/"+id); run.State != "completed" || run.Tokens != 19 {
		t.Fatal(run)
	}
	if out := read[[]core.Message](t, base+"/outbox"); len(out) != 1 || out[0].State != "pending" {
		t.Fatal(out)
	}
	req(t, "POST", api+"/daemon/resume", nil, 200)
	idle(t, base, 1)
}
