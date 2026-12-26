package agent

import (
	"os"
	"strings"
	"testing"

	"alwayson/internal/core"
)

func TestQoderProfileEffortFlag(t *testing.T) {
	h, s, path := effortFixture(t, "qodercli", "sample", "")
	_, err := s.ChangeRuntime(core.RuntimeChange{Op: "profile.put", Name: "deep", Value: []byte(`{"provider":"qodercli","effort":"high"}`)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.ChangeRuntime(core.RuntimeChange{Op: "profile.use", Name: "deep"}); err != nil {
		t.Fatal(err)
	}
	if _, err = s.Step(t.Context(), h, nil); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(path)
	if err != nil || !strings.Contains(string(b), "--reasoning-effort high") || strings.Contains(string(b), "--effort ") {
		t.Fatal(string(b), err)
	}
}
