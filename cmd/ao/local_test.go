package main

import (
	"encoding/json"
	"net/url"
	"path/filepath"
	"testing"
)

func TestWorkspaceCLI(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)
	for _, tc := range []struct {
		args         []string
		method, path string
		body         object
	}{
		{[]string{"init"}, "POST", "/workspace", object{"path": dir}},
		{[]string{"init", "app", "--title", "本地仓库", "--path", "."}, "POST", "/workspace", object{"project_id": "app", "title": "本地仓库", "path": dir}},
		{[]string{"here"}, "GET", "/workspace?path=" + url.QueryEscape(dir), nil},
		{[]string{"project", "bind", "app", "."}, "PUT", "/projects/app/workspace", object{"path": dir}},
		{[]string{"project", "workspace", "app"}, "GET", "/projects/app/workspace", nil},
		{[]string{"project", "unbind", "app"}, "DELETE", "/projects/app/workspace", nil},
	} {
		got, reqs := exchange(t, "", tc.args, "{}")
		r := reqs[0]
		if got.code != 0 || r.method != tc.method || r.uri != "/cli/api"+tc.path {
			t.Fatalf("%v got %+v %+v", tc.args, got, r)
		}
		if tc.body != nil {
			desired, _ := json.Marshal(tc.body)
			equalJSON(t, r.body, string(desired))
		} else if r.body != "" {
			t.Fatal(r)
		}
	}
	for _, args := range [][]string{{"daemon", "start"}, {"daemon", "bad"}, {"init", "../bad"}, {"here", ".", "b"}, {"project", "bind", "../bad"}} {
		got, _ := exchange(t, "", args)
		if got.code != 2 {
			t.Fatal(got)
		}
	}
	t.Setenv("BATON_API", "https://example.invalid/api")
	if got := invoke("", "here"); got.code != 1 || got.diag != "baton 工作区需要本机 API\n" {
		t.Fatal(got)
	}
}
