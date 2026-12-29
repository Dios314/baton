package httpapi

import (
	"alwayson/internal/core"
	"testing"
	"time"
)

func TestChatSessionDiscovery(t *testing.T) {
	demo, done := serve(t, t.TempDir())
	defer done()
	if read[map[string]any](t, demo+"/api/health")["chat_sessions"] != false {
		t.Fatal("demo advertises chat sessions")
	}
	req(t, "GET", demo+"/api/chat/sessions", nil, 404)

	host := &apiHost{infos: apiChatInfos(), fn: func(in core.Turn, _ *core.Tools) (core.Output, error) {
		return core.Output{Outcome: "send", Message: "reply", Session: "native-" + in.Project.ID, Model: "model-01"}, nil
	}}
	root := t.TempDir()
	srv, _, closeHost := serveAgent(t, root, host)
	api := srv.URL + "/api"
	if read[map[string]any](t, api+"/health")["chat_sessions"] != true {
		t.Fatal("missing feature")
	}
	if s := read[[]core.ChatSession](t, api+"/chat/sessions"); s == nil || len(s) != 0 {
		t.Fatal(s)
	}
	var expected []core.ChatSession
	for _, id := range []string{"a", "b"} {
		req(t, "POST", api+"/projects", Create{ID: id, Title: id}, 200)
		base := api + "/projects/" + id
		req(t, "GET", base+"/chat/sessions/absent", nil, 404)
		req(t, "POST", base+"/chat", core.ChatInput{Agent: "claude", Thread: "same", Text: "first " + id, Key: "first"}, 200)
		end := time.Now().Add(4 * time.Second)
		for {
			s := read[core.ChatSession](t, base+"/chat/sessions/same")
			if s.State == "ready" && s.Session != "" {
				expected = append(expected, s)
				break
			}
			if time.Now().After(end) {
				t.Fatal("never ready", s)
			}
			time.Sleep(15 * time.Millisecond)
		}
	}
	closeHost()
	srv, _, closeHost = serveAgent(t, root, host)
	defer closeHost()
	api = srv.URL + "/api"
	sessions := read[[]core.ChatSession](t, api+"/chat/sessions")
	// The wall clock can move backwards between the two requests.
	if expected[1].Updated.After(expected[0].Updated) {
		expected[0], expected[1] = expected[1], expected[0]
	}
	if len(sessions) != 2 || sessions[0] != expected[0] || sessions[1] != expected[1] {
		t.Fatal(sessions)
	}
	for _, s := range sessions {
		base := api + "/projects/" + s.ProjectID
		got := read[[]core.ChatSession](t, base+"/chat/sessions")
		if len(got) != 1 || got[0] != s || s.Turns != 1 || s.Title != "first "+s.ProjectID || s.Thread != "same" || s.Session != "native-"+s.ProjectID || s.Agent != "claude" || s.LastAgent != "claude" || s.Model != "model-01" {
			t.Fatal(got, s)
		}
		if len(read[[]core.Run](t, base+"/runs")) != 1 {
			t.Fatal("reading list replayed an event")
		}
	}
}
