package httpapi

import (
	"bytes"
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func workspaceAPI(t *testing.T, root string) (*Service, *http.ServeMux) {
	t.Helper()
	s, err := New(root, &apiHost{infos: apiChatInfos()}, nil, true)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	api := http.NewServeMux()
	s.workspaceRoutes(api)
	return s, api
}

func workspaceCall(t *testing.T, api http.Handler, method, target string, body map[string]string, status int) map[string]string {
	t.Helper()
	data, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	api.ServeHTTP(w, httptest.NewRequest(method, target, bytes.NewReader(data)))
	if w.Code != status {
		t.Fatalf("%s %s %v: got %d, want %d: %s", method, target, body, w.Code, status, w.Body)
	}
	var got map[string]string
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || got == nil {
		t.Fatalf("expected JSON object: %s", w.Body)
	}
	return got
}

func checkWorkspace(t *testing.T, got map[string]string, id, path string) {
	t.Helper()
	if !maps.Equal(got, map[string]string{"project_id": id, "path": path}) {
		t.Fatalf("got %v, want project %q with path %q", got, id, path)
	}
}

func workspaceQuery(path string) string {
	return "/workspace?path=" + url.QueryEscape(path)
}

func TestWorkspaceDirectoryBoundary(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "repo")
	if !workspaceContains(dir, dir) || !workspaceContains(dir, filepath.Join(dir, "child")) ||
		workspaceContains(dir, dir+"2") || workspaceContains(dir, filepath.Dir(dir)) {
		t.Fatal("workspace matching must respect directory boundaries")
	}
}

func TestWorkspaceValidation(t *testing.T) {
	base := t.TempDir()
	storage := t.TempDir()
	if err := os.Symlink(storage, filepath.Join(base, "linked-storage")); err != nil {
		t.Fatal(err)
	}
	s, api := workspaceAPI(t, filepath.Join(base, "linked-storage"))
	if _, err := s.create(Create{ID: "existing", Title: "existing"}, nil); err != nil {
		t.Fatal(err)
	}
	const project = "/projects/existing/workspace"
	checkWorkspace(t, workspaceCall(t, api, "GET", project, nil, 200), "existing", "")
	alias := filepath.Join(base, "alias")
	if err := os.Symlink(filepath.Join(storage, "existing", ".runtime"), alias); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(base, "file")
	if err := os.WriteFile(file, nil, 0600); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"", ".", "relative", "/", filepath.Join(base, "missing"),
		file, storage, filepath.Join(storage, "existing"), alias} {
		body := map[string]string{"path": path}
		workspaceCall(t, api, "GET", workspaceQuery(path), nil, 400)
		workspaceCall(t, api, "POST", "/workspace", body, 400)
		workspaceCall(t, api, "PUT", project, body, 400)
	}
	free := t.TempDir()
	if got := workspaceCall(t, api, "GET", workspaceQuery(free), nil, 200); len(got) != 0 {
		t.Fatal(got)
	}
	for _, method := range []string{"GET", "PUT", "DELETE"} {
		workspaceCall(t, api, method, "/projects/absent/workspace", map[string]string{"path": free}, 404)
	}
	workspaceCall(t, api, "POST", "/workspace", map[string]string{"path": free, "project_id": "../escape"}, 400)
	workspaceCall(t, api, "POST", "/workspace", map[string]string{"path": free, "goal": "extra"}, 400)
	workspaceCall(t, api, "PUT", project, map[string]string{"path": free, "project_id": "existing"}, 400)
	workspaceCall(t, api, "POST", "/workspace", map[string]string{"path": free, "project_id": "existing"}, 409)
	if entries, err := os.ReadDir(storage); err != nil || len(entries) != 1 || entries[0].Name() != "existing" {
		t.Fatalf("unexpected project data: %v, %v", entries, err)
	}
	reserved := filepath.Join(storage, "reserved")
	if err := os.Mkdir(reserved, 0700); err != nil {
		t.Fatal(err)
	}
	workspaceCall(t, api, "POST", "/workspace", map[string]string{"path": free, "project_id": "reserved"}, 409)
	if entries, err := os.ReadDir(reserved); err != nil || len(entries) != 0 {
		t.Fatalf("changed existing directory: %v, %v", entries, err)
	}
	workspaceCall(t, api, "GET", "/projects/reserved/workspace", nil, 404)
}

func TestWorkspaceCreate(t *testing.T) {
	s, api := workspaceAPI(t, t.TempDir())
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(t.TempDir(), "alias")
	if err := os.Symlink(dir, alias); err != nil {
		t.Fatal(err)
	}
	got := workspaceCall(t, api, "POST", "/workspace", map[string]string{"path": alias}, 200)
	id := got["project_id"]
	if !strings.HasPrefix(id, "p-") {
		t.Fatalf("generated ID: %q", id)
	}
	checkWorkspace(t, got, id, dir)
	p, err := s.get(id)
	if err != nil {
		t.Fatal(err)
	}
	if info, err := p.Info(); err != nil || info.Title != filepath.Base(dir) {
		t.Fatal(info, err)
	}
	workspaceCall(t, api, "POST", "/workspace", map[string]string{"path": t.TempDir(), "project_id": id}, 409)
}

func TestWorkspaceResolution(t *testing.T) {
	root := t.TempDir()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	parent := filepath.Join(base, "repo")
	child := filepath.Join(parent, "sub")
	leaf := filepath.Join(child, "a + b")
	sibling := filepath.Join(parent, "sub2")
	outside := filepath.Join(base, "repo2")
	for _, dir := range []string{leaf, sibling, outside} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	alias := filepath.Join(base, "link")
	if err := os.Symlink(child, alias); err != nil {
		t.Fatal(err)
	}
	t.Run("register", func(t *testing.T) {
		s, api := workspaceAPI(t, root)
		for _, binding := range []workspaceBinding{{"parent", parent}, {"child", child}} {
			id, path := binding.ID, binding.Path
			body := map[string]string{"project_id": id, "title": "Project " + id, "path": path}
			checkWorkspace(t, workspaceCall(t, api, "POST", "/workspace", body, 200), id, path)
		}
		for _, id := range []string{"", "child"} {
			body := map[string]string{"path": alias, "project_id": id, "title": "ignored"}
			checkWorkspace(t, workspaceCall(t, api, "POST", "/workspace", body, 200), "child", child)
		}
		workspaceCall(t, api, "POST", "/workspace", map[string]string{"path": alias, "project_id": "other"}, 409)
		p, err := s.get("child")
		if err != nil {
			t.Fatal(err)
		}
		if info, err := p.Info(); err != nil || info.Title != "Project child" {
			t.Fatal(info, err)
		}
	})
	// The bindings must also resolve after the service reopens its stores.
	_, api := workspaceAPI(t, root)
	for _, path := range []string{child, leaf, filepath.Join(alias, "a + b")} {
		checkWorkspace(t, workspaceCall(t, api, "GET", workspaceQuery(path), nil, 200), "child", child)
	}
	checkWorkspace(t, workspaceCall(t, api, "GET", workspaceQuery(sibling), nil, 200), "parent", parent)
	if got := workspaceCall(t, api, "GET", workspaceQuery(outside), nil, 200); len(got) != 0 {
		t.Fatal(got)
	}
	checkWorkspace(t, workspaceCall(t, api, "DELETE", "/projects/child/workspace", nil, 200), "child", "")
	checkWorkspace(t, workspaceCall(t, api, "GET", workspaceQuery(leaf), nil, 200), "parent", parent)
}

func TestWorkspaceBindAndRecover(t *testing.T) {
	s, api := workspaceAPI(t, t.TempDir())
	for _, id := range []string{"a", "b"} {
		if _, err := s.create(Create{ID: id, Title: id}, nil); err != nil {
			t.Fatal(err)
		}
	}
	const a, b = "/projects/a/workspace", "/projects/b/workspace"
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "keep")
	if err := os.WriteFile(file, []byte("data"), 0600); err != nil {
		t.Fatal(err)
	}
	body := map[string]string{"path": dir}
	checkWorkspace(t, workspaceCall(t, api, "PUT", a, body, 200), "a", dir)
	checkWorkspace(t, workspaceCall(t, api, "GET", a, nil, 200), "a", dir)
	workspaceCall(t, api, "PUT", b, body, 409)
	workspaceCall(t, api, "PUT", a, map[string]string{"path": t.TempDir()}, 409)
	checkWorkspace(t, workspaceCall(t, api, "DELETE", a, nil, 200), "a", "")
	checkWorkspace(t, workspaceCall(t, api, "GET", a, nil, 200), "a", "")
	if data, err := os.ReadFile(file); err != nil || string(data) != "data" {
		t.Fatal("unbind changed workspace contents", err)
	}
	checkWorkspace(t, workspaceCall(t, api, "PUT", b, body, 200), "b", dir)
	if err := os.Rename(dir, filepath.Join(t.TempDir(), "moved")); err != nil {
		t.Fatal(err)
	}
	checkWorkspace(t, workspaceCall(t, api, "GET", b, nil, 200), "b", dir)
	workspaceCall(t, api, "GET", workspaceQuery(dir), nil, 400)
	checkWorkspace(t, workspaceCall(t, api, "DELETE", b, nil, 200), "b", "")
}

func TestWorkspaceConcurrentCreate(t *testing.T) {
	s, api := workspaceAPI(t, t.TempDir())
	data, err := json.Marshal(map[string]string{"path": t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	var results [8]*httptest.ResponseRecorder
	for i := range results {
		wg.Go(func() {
			results[i] = httptest.NewRecorder()
			api.ServeHTTP(results[i], httptest.NewRequest("POST", "/workspace", bytes.NewReader(data)))
		})
	}
	wg.Wait()
	for _, w := range results {
		if w.Code != 200 || w.Body.String() != results[0].Body.String() {
			t.Fatalf("inconsistent registration: %d %s vs %s", w.Code, w.Body, results[0].Body)
		}
	}
	if projects, err := s.projects(); err != nil || len(projects) != 1 {
		t.Fatal(projects, err)
	}
}

func TestWorkspaceCreateAfterClose(t *testing.T) {
	root := t.TempDir()
	s, api := workspaceAPI(t, root)
	s.Close()
	workspaceCall(t, api, "POST", "/workspace", map[string]string{"path": t.TempDir()}, http.StatusServiceUnavailable)
	if entries, err := os.ReadDir(root); err != nil || len(entries) != 0 {
		t.Fatalf("unexpected workspace data: %v, %v", entries, err)
	}
}
