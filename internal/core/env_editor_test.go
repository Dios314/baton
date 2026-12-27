package core

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
)

func TestEnvReplaceProjectLayer(t *testing.T) {
	s, _ := testStore(t)
	configureProjectProfile(t, s)
	before, err := loadRuntime(s.db)
	check(t, err)
	list, err := s.RuntimeView("env", "", "", nil)
	check(t, err)
	if !slices.Equal(list.Items.([]string), []string{"PROJECT_FLAG"}) || !slices.Equal(list.ProfileKeys, []string{"PROFILE_FLAG"}) {
		t.Fatal("expected separate project and profile keys")
	}

	want := map[string]string{"PROFILE_FLAG": "project", "API_TOKEN": "${secret.EDITOR}", "MULTI": "a\n=b ", "EMPTY": ""}
	body, err := json.Marshal(want)
	check(t, err)
	change := RuntimeChange{Op: "env.replace", Value: body, Revision: &list.Revision}
	rev, err := s.ChangeRuntime(change)
	check(t, err)
	view, err := s.RevealEnvironment()
	check(t, err)
	if rev != list.Revision+1 || view.ProjectID != "sample" || view.Revision != rev || view.Active != "team" ||
		!maps.Equal(view.Items, want) || !slices.Equal(view.ProfileKeys, list.ProfileKeys) {
		t.Fatal("unexpected replacement snapshot")
	}
	if _, err := s.ChangeRuntime(change); !errors.Is(err, ErrConflict) {
		t.Fatal("stale revision accepted", err)
	}
	change.Revision = &rev
	change.Value = json.RawMessage(`{"PROFILE_FLAG":"project","MULTI":"a\n=b ","EMPTY":"","API_TOKEN":"${secret.EDITOR}"}`)
	if next, err := s.ChangeRuntime(change); err != nil || next != rev {
		t.Fatal("reordering a map changed its revision", next, err)
	}
	change.Value = json.RawMessage(`{}`)
	next, err := s.ChangeRuntime(change)
	check(t, err)
	after, err := loadRuntime(s.db)
	check(t, err)
	before.Env = map[string]string{}
	if next != rev+1 || !reflect.DeepEqual(after, before) {
		t.Fatal("clearing project variables changed other runtime settings")
	}
}

func TestEnvReplaceInvalidIsAtomic(t *testing.T) {
	s, _ := testStore(t)
	rev, err := s.ChangeRuntime(RuntimeChange{Op: "env.set", Name: "KEEP", Value: json.RawMessage(`"old"`)})
	check(t, err)
	empty := json.RawMessage(`{}`)
	zero, negative := int64(0), int64(-1)
	invalid := []RuntimeChange{
		{Value: empty}, {Revision: &zero, Value: empty}, {Revision: &negative, Value: empty},
		{Revision: &rev}, {Revision: &rev, Value: empty, Name: "KEEP"}, {Revision: &rev, Value: empty, Profile: "dev"},
	}
	tooMany := make(map[string]string)
	for i := range 257 {
		tooMany[fmt.Sprintf("K%d", i)] = "v"
	}
	large, err := json.Marshal(tooMany)
	check(t, err)
	for _, raw := range []string{
		"", "null", "[]", `"text"`, `{"K":null}`, `{"K":0}`, `{"K":true}`, `{"K":[]}`, `{"K":{}}`,
		`{"K":"one","K":"two"}`, `{"K":"one","\u004b":"two"}`, `{"K":"x"`, `{} {}`, `{bad}`,
		`{"OK":"new","path":"x"}`, `{"BATON_API":"x"}`, `{"A-B":"x"}`, `{"K":"a\u0000"}`,
		`{"K":"${secret.}"}`, `{"OK":"new","API_KEY":"private-value"}`, `{"PASSWORD":"${secret.A}private-value"}`,
		"{\"K\":\"\xff\"}", `{"K":"` + strings.Repeat("a", 16385) + `"}`, string(large),
	} {
		invalid = append(invalid, RuntimeChange{Revision: &rev, Value: json.RawMessage(raw)})
	}
	for i, a := range invalid {
		a.Op = "env.replace"
		if _, err := s.ChangeRuntime(a); !errors.Is(err, ErrInvalid) || strings.Contains(err.Error(), "private-value") {
			t.Fatalf("case %d: expected a redacted validation error", i)
		}
	}
	view, err := s.RevealEnvironment()
	check(t, err)
	if view.Revision != rev || !maps.Equal(view.Items, map[string]string{"KEEP": "old"}) {
		t.Fatal("invalid replacement changed data or revision")
	}
}

func TestEnvReplaceWriterExclusion(t *testing.T) {
	s, _ := testStore(t)
	info, err := s.Info()
	check(t, err)
	write := func(key string) error {
		_, err := s.ChangeRuntime(RuntimeChange{Op: "env.replace", Revision: &info.Revision, Value: json.RawMessage(`{"` + key + `":"x"}`)})
		return err
	}
	var wg sync.WaitGroup
	var results [2]error
	keys := []string{"FIRST", "SECOND"}
	for i, key := range keys {
		wg.Go(func() { results[i] = write(key) })
	}
	wg.Wait()
	view, err := s.RevealEnvironment()
	check(t, err)
	if len(view.Items) != 1 || view.Revision != info.Revision+1 {
		t.Fatal("two writes committed at one revision")
	}
	for i, key := range keys {
		if view.Items[key] == "x" && results[i] != nil || view.Items[key] != "x" && !errors.Is(results[i], ErrConflict) {
			t.Fatal("expected exactly one winner and one conflict", results)
		}
	}
	push(t, s, "test", "start")
	_, _, _, err = s.claimFor("writer", Lease, nil)
	check(t, err)
	info, err = s.Info()
	check(t, err)
	if info.Owner == "" || !errors.Is(write("BUSY"), ErrConflict) {
		t.Fatal("write during a run")
	}
	workExecFreeze(t, s)
	if !errors.Is(write("FROZEN"), ErrPaused) {
		t.Fatal("write to a frozen project")
	}
}

func TestEnvReplaceCommitBoundary(t *testing.T) {
	s, _ := testStore(t)
	rev := int64(1)
	change := RuntimeChange{Op: "env.replace", Revision: &rev, Value: json.RawMessage(`{"K":"new"}`)}
	// Fail the revision update after the runtime row has been written.
	_, err := s.db.Exec(`CREATE TEMP TRIGGER reject_revision BEFORE UPDATE ON records
		WHEN OLD.kind='meta' BEGIN SELECT RAISE(ABORT, 'test failure'); END`)
	check(t, err)
	if _, err = s.ChangeRuntime(change); err == nil {
		t.Fatal("missing transaction error")
	}
	view, err := s.RevealEnvironment()
	check(t, err)
	if view.Revision != rev || len(view.Items) != 0 {
		t.Fatal("partial transaction visible")
	}
	_, err = s.db.Exec("DROP TRIGGER reject_revision")
	check(t, err)

	// A blocked file projection after commit cannot undo the write.
	check(t, os.WriteFile(filepath.Join(s.dir, ".baton"), nil, 0600))
	next, err := s.ChangeRuntime(change)
	check(t, err)
	view, err = s.RevealEnvironment()
	check(t, err)
	if next != rev+1 || view.Revision != next || view.Items["K"] != "new" {
		t.Fatal("committed revision not acknowledged")
	}
}

func TestRuntimeRenderFailureAfterCommit(t *testing.T) {
	s, _ := testStore(t)
	check(t, os.WriteFile(filepath.Join(s.dir, ".baton"), nil, 0600))
	var audit strings.Builder
	defer log.SetOutput(log.Writer())
	log.SetOutput(&audit)
	for i, change := range []RuntimeChange{
		{Op: "env.set", Name: "PRIVATE_FLAG", Value: json.RawMessage(`"private-value"`)},
		{Op: "env.unset", Name: "PRIVATE_FLAG"},
		{Op: "profile.put", Name: "dev", Value: json.RawMessage("{}")},
	} {
		rev, err := s.ChangeRuntime(change)
		info, readErr := s.Info()
		check(t, readErr)
		if err != nil || rev != int64(i+2) || rev != info.Revision {
			t.Errorf("%s returned revision %d, error %v, stored revision %d", change.Op, rev, err, info.Revision)
		}
	}
	logs := audit.String()
	if strings.Count(logs, "ERROR") != 3 || strings.Contains(logs, "private-value") || strings.Contains(logs, "PRIVATE_FLAG") {
		t.Error("expected a metadata-only error for each failed refresh")
	}
}

func TestRuntimeInvalidValueIsAtomic(t *testing.T) {
	s, _ := testStore(t)
	for _, raw := range []string{`"x" "y"`, `"x"!`, "\"\xff\""} {
		_, err := s.ChangeRuntime(RuntimeChange{Op: "env.set", Name: "K", Value: json.RawMessage(raw)})
		if !errors.Is(err, ErrInvalid) {
			t.Errorf("accepted malformed value %q: %v", raw, err)
		}
	}
	view, err := s.RevealEnvironment()
	check(t, err)
	if view.Revision != 1 || len(view.Items) != 0 {
		t.Fatal("invalid value changed data or revision")
	}
}
