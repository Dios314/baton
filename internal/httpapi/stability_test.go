package httpapi

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"alwayson/internal/core"
)

type taskVerifyHost struct{ *apiHost }

func (*taskVerifyHost) BashAvailable() bool                     { return true }
func (*taskVerifyHost) CheckBash(context.Context, string) error { return nil }

func TestTaskVerificationHTTP(t *testing.T) {
	store, err := core.New(t.TempDir(), "p", "test", "", "UTC")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	store.EnableWork(true)
	// Register scripts and exercise the real routes without starting workers.
	s := &Service{agent: &taskVerifyHost{&apiHost{}}, longWork: true, stores: map[string]*core.Store{"p": store}}
	h := s.Handler("")
	request := func(method, path, body string, want int) []byte {
		t.Helper()
		w := wakeupRequest(h, method, "projects/p/"+path, body)
		if w.Code != want || !json.Valid(w.Body.Bytes()) {
			t.Fatalf("%s %s %s got %d %s, want %d", method, path, body, w.Code, w.Body, want)
		}
		return w.Body.Bytes()
	}
	for _, name := range []string{"check", "check.v2"} {
		request("PUT", "scripts/"+name, `{"content":"echo ok"}`, 200)
	}
	for _, field := range []string{
		`"verify":" "`, `"verify":"../check"`, `"verify":"check v2"`,
		`"verify":"` + strings.Repeat("x", 65) + `"`, `"verify":true`,
		`"verify_attempts":1`, `"verify_event_id":"ev-1"`, `"clear_verify":true`,
	} {
		request("POST", "tasks", `{"task_id":"t","title":"开发",`+field+`}`, 400)
		request("PATCH", "tasks/missing", `{"version":1,`+field+`}`, 400)
	}
	check := func(data []byte, version int, verify string) {
		t.Helper()
		var task core.Task
		if json.Unmarshal(data, &task) != nil || task.ID != "t" || task.Thread != "t" ||
			task.Version != version || task.Verify != verify {
			t.Fatalf("unexpected task: %s", data)
		}
	}
	check(request("POST", "tasks", `{"task_id":"t","title":"开发","verify":"check"}`, 200), 1, "check")
	check(request("PATCH", "tasks/t", `{"version":1,"priority":10}`, 200), 2, "check")
	check(request("PATCH", "tasks/t", `{"version":2,"verify":"check.v2"}`, 200), 3, "check.v2")
	request("PATCH", "tasks/t", `{"version":2,"verify":""}`, 409)
	check(request("GET", "tasks/t", "", 200), 3, "check.v2")
	check(request("PATCH", "tasks/t", `{"version":3,"verify":""}`, 200), 4, "")
	check(request("GET", "tasks/t", "", 200), 4, "")

	// Tasks without a verifier retain the original manual completion path.
	request("POST", "tasks", `{"task_id":"plain","title":"常规任务"}`, 200)
	data := request("POST", "tasks/plain/complete", `{"version":1}`, 200)
	var plain map[string]any
	if json.Unmarshal(data, &plain) != nil || plain["status"] != "done" {
		t.Fatalf("unexpected completion: %s", data)
	}
	for _, key := range []string{"verify", "verify_attempts", "verify_event_id"} {
		if _, ok := plain[key]; ok {
			t.Errorf("unexpected %s in %s", key, data)
		}
	}
}
