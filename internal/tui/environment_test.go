package tui

import (
	"encoding/json"
	"io"
	"net/http"
	"reflect"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

// Use the real client and commands without a network listener.
type envTransport struct {
	t                     *testing.T
	modern                bool
	list, reveal, receipt string
	code, lists, unlocks  int
	writes                []map[string]any
}

func (s *envTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	status, data := 200, "{}"
	switch r.Method + " " + r.URL.RequestURI() {
	case "GET /api/health":
		data = `{"execution_settings":true,"project_overview":true}`
		if s.modern {
			data = `{"environment_editor":true,"execution_settings":true,"project_overview":true}`
		}
	case "GET /api/projects":
		data = `[{"project_id":"p","title":"采购 QA\u001b[2J","status":"active"}]`
	case "GET /api/projects/p/runtime/executions":
		data = `{"revision":2}`
	case "GET /api/projects/p/overview":
		data = `{"project_id":"p"}`
	case "GET /api/projects/p/runtime/env":
		s.lists++
		data = s.list
	case "POST /api/projects/p/runtime/env/reveal":
		s.unlocks++
		b, err := io.ReadAll(r.Body)
		if err != nil || string(b) != "{}" || !s.modern {
			s.t.Fatal("unexpected reveal")
		}
		data = s.reveal
	case "POST /api/projects/p/runtime":
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			s.t.Fatal(err)
		}
		s.writes = append(s.writes, body)
		status, data = s.code, s.receipt
	default:
		s.t.Fatalf("unexpected request %s %s", r.Method, r.URL.Path)
	}
	return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(data))}, nil
}

func envModel(t *testing.T, modern bool) (*model, *envTransport) {
	t.Helper()
	s := &envTransport{t: t, modern: modern, code: 200,
		list:    `{"revision":7,"active":"dev","items":["A","API_TOKEN"]}`,
		reveal:  `{"project_id":"p","revision":11,"active":"dev","items":{"A":"中文=first\nnext","API_TOKEN":"${secret.TEST}"},"profile_keys":["A","ONLY_PROFILE"]}`,
		receipt: `{"ok":true,"revision":12}`,
	}
	m := NewDashboard("http://127.0.0.1").(*model)
	m.api.http.Transport = s
	m.Update(m.refresh()())
	if !m.ready || !strings.Contains(ansi.Strip(m.View().Content), "e 环境变量") || s.lists+s.unlocks != 0 {
		t.Fatal("dashboard must advertise without loading variables")
	}
	return m, s
}

func envCtrl(c rune) tea.KeyPressMsg { return tea.KeyPressMsg{Code: c, Mod: tea.ModCtrl} }

func envFrame(t *testing.T, m *model, wants ...string) string {
	t.Helper()
	frame := m.View().Content
	assertDashboardBounds(t, frame, m.width, m.height)
	plain := ansi.Strip(frame)
	for _, s := range wants {
		if !strings.Contains(plain, s) {
			t.Fatalf("missing %q in\n%s", s, plain)
		}
	}
	return plain
}

func TestEnvironmentUnlockEditAndSave(t *testing.T) {
	m, s := envModel(t, true)
	enter, esc := keySpecial(tea.KeyEnter), keySpecial(tea.KeyEscape)
	taskPress(t, m, keyRune('o'))
	envFrame(t, m, "e 环境变量")
	taskPress(t, m, keyRune('e'))
	pressKey(m, keyRune('b'))
	pressKey(m, keyRune('n'))
	if s.lists != 1 || s.unlocks != 0 || m.env.form != nil || strings.Contains(envFrame(t, m, "采购 QA", "已锁定", "2 项", "API_TOKEN", "Enter 解锁"), envMask) {
		t.Fatal("locked screen read or displayed a value")
	}
	taskPress(t, m, enter)
	for _, size := range [][2]int{{36, 12}, {46, 16}, {80, 24}} {
		m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		text := envFrame(t, m, "同名覆盖", "被覆盖", "已解锁", "Ctrl+S", "Esc", envMask)
		if strings.Contains(text, "first") || strings.Contains(text, "secret.TEST") || strings.Contains(m.View().Content, "\x1b[2J") {
			t.Fatal("unmasked or unsafe text")
		}
	}
	pressKey(m, keyRune('v'))
	if strings.Contains(envFrame(t, m, "first", envMask), "secret.TEST") {
		t.Fatal("multiple values visible")
	}
	pressKey(m, keySpecial(tea.KeyDown))
	if strings.Count(envFrame(t, m), envMask) != 2 {
		t.Fatal("selection must remask")
	}
	pressKey(m, keySpecial(tea.KeyUp))
	pressKey(m, enter)
	pressKey(m, envCtrl('u'))
	pressKey(m, tea.PasteMsg{Content: "UPDATED"})
	pressKey(m, enter)
	pressKey(m, tea.PasteMsg{Content: "=two\nthree"})
	for _, r := range "qsr" {
		pressKey(m, keyRune(r))
	}
	if strings.Contains(envFrame(t, m, "UPDATED"), "first") {
		t.Fatal("edit exposed value")
	}
	pressKey(m, enter)
	for _, k := range []tea.KeyPressMsg{keyRune('r'), esc} {
		pressKey(m, k)
		envFrame(t, m, "放弃")
		pressKey(m, keyRune('n'))
	}
	if len(s.writes) != 0 || !m.env.dirty() || s.lists != 1 {
		t.Fatal("draft was lost or sent")
	}
	taskPress(t, m, keyRune('s'))
	want := map[string]any{"op": "env.replace", "revision": float64(11), "value": map[string]any{"UPDATED": "中文=first\nnext=two\nthreeqsr", "API_TOKEN": "${secret.TEST}"}}
	if len(s.writes) != 1 || !reflect.DeepEqual(s.writes[0], want) || m.env.unlocked || m.env.form != nil || m.env.original != nil || m.retry != nil {
		t.Fatal("wrong project layer, value or revision, or sensitive state retained")
	}
	envFrame(t, m, "已保存", "已锁定")
	for _, r := range m.env.rows {
		if r.Value != "" {
			t.Fatal("saved value retained")
		}
	}
	taskPress(t, m, esc)
	if m.env != nil || m.title != overviewTitle {
		t.Fatal("lost overview")
	}
}

func TestEnvironmentPasteAndBulkShareDraft(t *testing.T) {
	m, s := envModel(t, true)
	s.reveal = strings.Replace(s.reveal, `first\nnext`, "first", 1)
	taskPress(t, m, keyRune('e'))
	taskPress(t, m, keySpecial(tea.KeyEnter))
	pressKey(m, keyRune('n'))
	pressKey(m, tea.PasteMsg{Content: "ONE=first\nTWO=2=3"})
	if len(m.env.rows) != 4 || m.env.rows[3].Value != "2=3" || len(s.writes) != 0 {
		t.Fatal("paste did not stage both rows")
	}
	pressKey(m, keyRune('b'))
	if strings.Contains(envFrame(t, m, "明文", "确认"), "secret.TEST") {
		t.Fatal("plaintext before confirmation")
	}
	pressKey(m, keyRune('y'))
	if f := m.env.form; f == nil || !strings.Contains(f.area.Value(), "TWO") || !strings.Contains(f.area.Value(), "secret.TEST") {
		t.Fatal("bulk lost staged values")
	}
	for _, w := range []int{36, 80} {
		m.Update(tea.WindowSizeMsg{Width: w, Height: 12})
		envFrame(t, m, "明文", "Ctrl+D", "Ctrl+S")
	}
	pressKey(m, envCtrl('u'))
	pressKey(m, tea.PasteMsg{Content: "1BAD=invalid"})
	if pressKey(m, envCtrl('s')) != nil || m.env.form == nil || m.env.notice == "" || len(s.writes) != 0 {
		t.Fatal("invalid batch accepted")
	}
	pressKey(m, envCtrl('u'))
	pressKey(m, tea.PasteMsg{Content: "BULK=last"})
	pressKey(m, envCtrl('d'))
	if len(m.env.rows) != 1 || m.env.rows[0] != (envEntry{Key: "BULK", Value: "last"}) || len(s.writes) != 0 {
		t.Fatal("batch did not return to rows")
	}
	pressKey(m, keyRune('d'))
	pressKey(m, keyRune('y'))
	taskPress(t, m, envCtrl('s'))
	if len(s.writes) != 1 || !reflect.DeepEqual(s.writes[0]["value"], map[string]any{}) {
		t.Fatal("expected empty object")
	}
}

func TestEnvironmentConflictAndStaleRead(t *testing.T) {
	m, s := envModel(t, true)
	enter, esc := keySpecial(tea.KeyEnter), keySpecial(tea.KeyEscape)
	taskPress(t, m, keyRune('e'))
	late := pressKey(m, enter)()
	taskPress(t, m, esc)
	taskPress(t, m, keyRune('e'))
	m.Update(late)
	if m.env.unlocked {
		t.Fatal("stale read unlocked a new editor")
	}
	s.reveal = `{"project_id":"other","revision":8,"items":{"OTHER":"private"}}`
	taskPress(t, m, enter)
	if m.env.unlocked || strings.Contains(envFrame(t, m, "解锁失败"), "private") {
		t.Fatal("accepted wrong project")
	}
	s.reveal = `{"project_id":"p","revision":15,"items":{"KEY":"\u001b[2Jprivate"},"profile_keys":[]}`
	taskPress(t, m, enter)
	pressKey(m, keyRune('v'))
	if strings.Contains(m.View().Content, "\x1b[2J") {
		t.Fatal("terminal control forwarded")
	}
	pressKey(m, keyRune('d'))
	pressKey(m, keyRune('y'))
	s.code, s.receipt = 409, `{"error":"private"}`
	cmd := pressKey(m, keyRune('s'))
	if pressKey(m, keyRune('s')) != nil || pressKey(m, keyRune('p')) != nil {
		t.Fatal("input during write")
	}
	m.Update(cmd())
	if strings.Contains(envFrame(t, m, "冲突", "未保存"), "private") || m.retry != nil || m.env.Revision != 15 || !m.env.dirty() {
		t.Fatal("conflict leaked or replaced draft")
	}
	pressKey(m, keyRune('r'))
	if s.lists != 2 || len(s.writes) != 1 {
		t.Fatal("blind retry or refresh")
	}
	taskPress(t, m, keyRune('y'))
	if m.env.unlocked || m.env.dirty() || s.lists != 3 {
		t.Fatal("confirmed refresh did not relock")
	}
}

func TestEnvironmentLegacySingleWrites(t *testing.T) {
	m, s := envModel(t, false)
	enter := keySpecial(tea.KeyEnter)
	taskPress(t, m, keyRune('e'))
	pressKey(m, keyRune('b'))
	envFrame(t, m, "升级", "替换")
	pressKey(m, enter)
	pressKey(m, tea.PasteMsg{Content: "a=b"})
	taskPress(t, m, enter)
	pressKey(m, keyRune('n'))
	pressKey(m, tea.PasteMsg{Content: "NEW"})
	pressKey(m, enter)
	pressKey(m, tea.PasteMsg{Content: strings.Repeat("x\n", 10001)})
	if pressKey(m, enter) != nil || m.env.notice == "" || m.env.form.area.Value() != "" {
		t.Fatal("paste silently truncated")
	}
	pressKey(m, tea.PasteMsg{Content: "new"})
	taskPress(t, m, envCtrl('s'))
	pressKey(m, keySpecial(tea.KeyHome))
	pressKey(m, keyRune('d'))
	if len(s.writes) != 2 {
		t.Fatal("unconfirmed delete")
	}
	taskPress(t, m, keyRune('y'))
	want := []map[string]any{
		{"op": "env.set", "revision": float64(7), "name": "A", "value": "a=b"},
		{"op": "env.set", "revision": float64(12), "name": "NEW", "value": "new"},
		{"op": "env.unset", "revision": float64(12), "name": "A"},
	}
	if s.unlocks != 0 || !reflect.DeepEqual(s.writes, want) {
		t.Fatal("unexpected legacy operation")
	}
}

func TestEnvironmentLongInputAndAmbiguousReceipt(t *testing.T) {
	m, s := envModel(t, true)
	m.Update(tea.WindowSizeMsg{Width: 36, Height: 12})
	pressKey(m, keyRune('?'))
	envFrame(t, m, "e 打开项目环境变量")
	taskPress(t, m, keySpecial(tea.KeyEscape))
	s.list = `{"revision":7,"items":["A"],"active":"dev","profile_keys":["A","BAD=private","\u001b[2J"]}`
	taskPress(t, m, keyRune('e'))
	if strings.Contains(envFrame(t, m, "同名覆盖"), "private") || strings.Contains(m.View().Content, "\x1b[2J") {
		t.Fatal("profile key injection")
	}
	enter := keySpecial(tea.KeyEnter)
	taskPress(t, m, enter)
	pressKey(m, keyRune('n'))
	pressKey(m, tea.PasteMsg{Content: "A"})
	pressKey(m, enter)
	if pressKey(m, envCtrl('s')) != nil || m.env.form == nil || m.env.notice == "" {
		t.Fatal("duplicate key accepted")
	}
	pressKey(m, keySpecial(tea.KeyTab))
	pressKey(m, envCtrl('u'))
	key := strings.Repeat("Z", 64)
	pressKey(m, tea.PasteMsg{Content: key})
	pressKey(m, enter)
	value := strings.Repeat("测试 QA=x\n", 180) + "end"
	pressKey(m, tea.PasteMsg{Content: value})
	pressKey(m, enter)
	if len(m.env.rows) != 3 || m.env.rows[2].Value != value {
		t.Fatal("long input truncated")
	}
	envFrame(t, m, fieldRow("选中键", strings.Repeat("Z", 22)), "\n            ZZZ")
	pressKey(m, keyRune('v'))
	envFrame(t, m, "PgUp/PgDn", "测试 QA")
	pressKey(m, keySpecial(tea.KeyPgDown))
	if m.env.preview.AtTop() {
		t.Fatal("long value cannot scroll")
	}
	m.Update(tea.BlurMsg{})
	if m.env.preview != nil || strings.Contains(envFrame(t, m, envMask), "测试 QA") {
		t.Fatal("preview retained on blur")
	}
	s.code, s.receipt = 500, `{"error":"private"}`
	taskPress(t, m, envCtrl('s'))
	if strings.Contains(envFrame(t, m, "结果未知"), "private") || pressKey(m, keyRune('s')) != nil || len(s.writes) != 1 || !m.env.dirty() {
		t.Fatal("retried uncertain write or lost draft")
	}
	m.loc.project = "other"
	if pressKey(m, keyRune('s')) != nil || m.env != nil {
		t.Fatal("draft remained accessible across projects")
	}
}

func TestEnvironmentOnlyLocalAndCompleteSnapshots(t *testing.T) {
	m, s := envModel(t, true)
	m.api.base = "https://remote.invalid"
	taskPress(t, m, keyRune('r'))
	if pressKey(m, keyRune('e')) != nil || m.env != nil || s.lists != 0 {
		t.Fatal("opened remote environment")
	}
	m.api.base = "http://localhost"
	taskPress(t, m, keyRune('r'))
	taskPress(t, m, keyRune('e'))
	for _, bad := range []string{
		`{"project_id":"p","revision":0,"items":{}}`,
		`{"project_id":"p","revision":1,"items":null}`,
		`{"project_id":"p","revision":2,"items":{"A":null}}`,
	} {
		s.reveal = bad
		taskPress(t, m, keySpecial(tea.KeyEnter))
		if m.env.unlocked || m.env.Revision != 7 || pressKey(m, keyRune('s')) != nil {
			t.Fatal("unlocked incomplete data")
		}
	}
}

func TestEnvironmentLegacyBlankRequiresConfirmation(t *testing.T) {
	m, s := envModel(t, false)
	enter := keySpecial(tea.KeyEnter)
	taskPress(t, m, keyRune('e'))
	pressKey(m, enter)
	pressKey(m, enter)
	envFrame(t, m, "空值替换")
	pressKey(m, keyRune('n'))
	if len(s.writes) != 0 || m.env.form == nil {
		t.Fatal("replaced value without confirmation")
	}
	pressKey(m, enter)
	taskPress(t, m, keyRune('y'))
	if len(s.writes) != 1 || s.writes[0]["value"] != "" {
		t.Fatal("missing blank replacement")
	}
}

func TestEnvironmentMultilineRefusesBulkWithoutLoss(t *testing.T) {
	m, s := envModel(t, true)
	taskPress(t, m, keyRune('e'))
	taskPress(t, m, keySpecial(tea.KeyEnter))
	pressKey(m, keyRune('b'))
	pressKey(m, keyRune('y'))
	if m.env.form != nil || m.env.notice == "" || !strings.Contains(m.env.rows[0].Value, "\n") || m.env.dirty() || len(s.writes) != 0 {
		t.Fatal("multiline data mutated")
	}
}
