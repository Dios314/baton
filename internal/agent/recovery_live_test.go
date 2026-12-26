package agent

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"alwayson/internal/core"
)

// Explicit opt-in. Only the checkpoint is corrupted, after the real CLI exits.
// The second host is given the project archive, never the first working directory.
func TestLiveCodeBuddyRecovery(t *testing.T) {
	if os.Getenv("ALWAYSON_LIVE_RECOVERY") != "1" {
		t.Skip("uses two paid CodeBuddy CLI sessions")
	}
	const model = "deepseek-v4.1-flash"
	const path = "artifacts/cover.go"
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("ALWAYSON_CODEBUDDY_MODEL", model)
	h, err := NewHost("codebuddy", 4*time.Minute)
	check(err)
	real, _ := h.resolve("codebuddy")
	if real.path == "" {
		t.Fatal("CodeBuddy is not installed")
	}
	bin := t.TempDir()
	check(os.Symlink(real.path, filepath.Join(bin, "native")))
	wrapper := filepath.Join(bin, "inject")
	check(os.WriteFile(wrapper, []byte(`#!/bin/sh
set -eu
"$(dirname "$0")/native" "$@"
test -s artifacts/cover.go
for name in progress.txt done.txt; do
  if test -f ".alwayson/$name"; then mv ".alwayson/$name" ".alwayson/$name.original"; fi
done
printf '%s' '{"alwayson":"checkpoint","done":' > .alwayson/result.json
`), 0700))
	h.programs["codebuddy"] = program{wrapper, model}
	project := core.ID("recovery")
	s, err := core.New(t.TempDir(), project, "DS Flash · 检查点故障恢复", "合并重叠时间区间，验证从失败草稿继续工作。仅用本目录，不联网、不操作外部系统。", "Asia/Shanghai")
	check(err)
	defer func() {
		if s != nil {
			s.Close()
		}
	}()
	s.EnableWork(true)
	check(s.SetAgent("codebuddy"))
	spec := core.WorkSpec{ID: "cover", Thread: "main", Output: path, Contains: "func Covered(", MaxSteps: 2, Goal: `这是小型离线 Go 编程验收。只在 artifacts/ 里交付 cover.go，package cover，函数 func Covered(spans [][2]int) int 接收可能乱序的半开区间，忽略反向和零长度，返回并集的整数总长度，不能修改输入。仅用 Go 标准库。若 turn.json 有 recovery 且该文件已存在，直接复核原代码，绝对不要改写已恢复的源码。不要生成其他交付文件。不要访问外部项目、联网或调用其他 Agent。交付完成只需在 .alwayson/done.txt 写一行纯文本进度，不写 JSON。`}
	_, err = s.StartWork(spec)
	check(err)
	_, err = s.Step(t.Context(), h, nil)
	if !errors.Is(err, core.ErrInvalidResult) {
		t.Fatalf("expected injected checkpoint failure, got %v", err)
	}
	rs, err := s.Runs()
	check(err)
	if len(rs) != 1 {
		t.Fatal("expected one launch")
	}
	failed := rs[0]
	if failed.Model != model || failed.Session == "" || !failed.UsageReported || failed.Tokens <= 0 || failed.State != "failed" {
		t.Fatalf("missing failure accounting: %s %d", failed.Model, failed.Tokens)
	}
	_, _, err = s.File(path)
	if !errors.Is(err, core.ErrMissing) {
		t.Fatal("unapproved source became visible")
	}
	d, src, err := s.Draft(failed.ID, path)
	check(err)
	if !strings.Contains(src, spec.Contains) {
		t.Fatal("missing implementation in failed draft")
	}
	st, err := s.Status()
	check(err)
	if st.Failed != 1 || st.Pending != 0 {
		t.Fatal("unexpected automatic retry")
	}
	ops, err := s.Operations()
	check(err)
	if len(ops) != 0 {
		t.Fatal("external write")
	}
	t.Logf("injected malformed checkpoint: %d bytes preserved, %s, %d reported tokens; session ID present, published files=0", len(src), failed.Model, failed.Tokens)
	snap, err := s.Export()
	check(err)
	check(s.Close())
	s, err = core.Import(t.TempDir(), snap)
	check(err)
	s.EnableWork(true)
	check(s.Control("activate"))
	h.programs["codebuddy"] = real
	check(s.Retry(failed.EventID))
	_, err = s.Step(t.Context(), h, nil)
	check(err)
	rs, err = s.Runs()
	check(err)
	w, err := s.Works()
	check(err)
	doc, got, err := s.File(path)
	check(err)
	if len(rs) != 2 || rs[0].RestoredFrom != failed.ID || rs[0].Session == "" || rs[0].Session == failed.Session ||
		rs[0].Model != model || rs[0].Tokens <= 0 || rs[0].State != "completed" || doc.Source != rs[0].ID ||
		got != src || len(w) != 1 || w[0].State != "completed" || w[0].Version != 1 || w[0].Evidence != d.SHA {
		t.Fatal("recovery did not commit the original draft exactly once")
	}
	for {
		sent, err := s.Deliver(t.Context(), nil)
		check(err)
		if !sent {
			break
		}
	}
	check(s.Control("pause"))
	t.Logf("new host: same file verified, approved once, %d tokens, project %s", rs[0].Tokens, project)
	if file := os.Getenv("ALWAYSON_LIVE_EXPORT"); file != "" {
		data, err := s.Export()
		check(err)
		f, err := os.OpenFile(file, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		check(err)
		_, err = f.Write(data)
		closeErr := f.Close()
		check(err)
		check(closeErr)
	}
}
