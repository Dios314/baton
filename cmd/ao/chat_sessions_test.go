package main

import (
	"strings"
	"testing"
)

func TestChatSessionsList(t *testing.T) {
	const reply = `[{"project_id":"p","thread_id":"chat","chat_agent":"default"}]`
	t.Setenv("BATON_PROJECT_ID", "")
	t.Setenv("AO_PROJECT_ID", "")
	for _, tc := range []struct {
		project string
		args    []string
		uri     string
	}{
		{"", []string{"chat", "sessions"}, "/cli/api/chat/sessions"},
		{"p", []string{"chat", "sessions"}, "/cli/api/projects/p/chat/sessions"},
		{"p", []string{"chat", "sessions", "other"}, "/cli/api/projects/other/chat/sessions"},
	} {
		t.Setenv("BATON_PROJECT_ID", tc.project)
		got, calls := exchange(t, "", tc.args, reply)
		if got != (output{0, reply, ""}) || len(calls) != 1 || calls[0].method != "GET" || calls[0].uri != tc.uri || calls[0].body != "" {
			t.Fatalf("%v: %+v %+v", tc.args, got, calls)
		}
	}
	// AO_PROJECT_ID remains a compatible fallback.
	t.Setenv("BATON_PROJECT_ID", "")
	t.Setenv("AO_PROJECT_ID", "legacy")
	got, calls := exchange(t, "", []string{"chat", "sessions"}, reply)
	if got.code != 0 || calls[0].method != "GET" || calls[0].uri != "/cli/api/projects/legacy/chat/sessions" {
		t.Fatalf("legacy session project %+v %+v", got, calls)
	}
	for _, args := range [][]string{
		{"chat", "sessions", "../bad"},
		{"chat", "sessions", "p", "extra"},
		{"chat", "sessions", "--unknown"},
	} {
		got, calls := exchange(t, "", args)
		if got.code == 0 || got.out != "" || got.diag == "" || len(calls) != 0 {
			t.Fatalf("invalid list %v: %+v %+v", args, got, calls)
		}
	}
}

func TestChatSessionShow(t *testing.T) {
	const summary = `{"project_id":"p","thread_id":"dev","title":"开发","chat_agent":"claude"}`
	t.Setenv("BATON_PROJECT_ID", "p")
	for _, tc := range []struct {
		args []string
		uri  string
	}{
		{[]string{"chat", "session", "dev"}, "/cli/api/projects/p/chat/sessions/dev"},
		{[]string{"chat", "session", "other", "dev"}, "/cli/api/projects/other/chat/sessions/dev"},
	} {
		got, calls := exchange(t, "", tc.args, summary)
		if got != (output{0, summary, ""}) || len(calls) != 1 || calls[0].method != "GET" || calls[0].uri != tc.uri || calls[0].body != "" {
			t.Fatalf("%v: %+v %+v", tc.args, got, calls)
		}
	}
	// Without a project argument or session environment, no request is made.
	t.Setenv("BATON_PROJECT_ID", "")
	for _, args := range [][]string{
		{"chat", "session"},
		{"chat", "session", "dev"},
		{"chat", "session", "../bad", "dev"},
		{"chat", "session", "p", "../bad"},
		{"chat", "session", "p", "dev", "extra"},
	} {
		got, calls := exchange(t, "", args)
		if got.code == 0 || got.out != "" || got.diag == "" || len(calls) != 0 {
			t.Fatalf("invalid session %v: %+v %+v", args, got, calls)
		}
	}
}

func TestChatResumeSends(t *testing.T) {
	t.Setenv("BATON_PROJECT_ID", "p")
	const summaryClaude = `{"project_id":"p","thread_id":"dev","chat_agent":"claude"}`
	const receipt = `{"event_id":"ev-1","state":"pending"}`

	// The optional project is omitted using the session environment.
	got, calls := exchange(t, "", []string{"chat", "resume", "dev", "--text", "继续"}, summaryClaude, receipt)
	if got != (output{0, receipt, ""}) || len(calls) != 2 {
		t.Fatalf("resume send %+v %+v", got, calls)
	}
	if calls[0].method != "GET" || calls[0].uri != "/cli/api/projects/p/chat/sessions/dev" || calls[0].body != "" {
		t.Fatalf("session lookup %+v", calls[0])
	}
	body := bodyObject(t, calls[1].body)
	key, _ := body["key"].(string)
	if calls[1].method != "POST" || calls[1].uri != "/cli/api/projects/p/chat" || calls[1].mime != "application/json" ||
		body["thread_id"] != "dev" || body["text"] != "继续" || body["agent"] != "claude" || !idPattern.MatchString(key) {
		t.Fatalf("resume request %+v %+v", calls[1], body)
	}

	// Explicit agent and key override the summary; --thread cannot change the target.
	got, calls = exchange(t, "", []string{"chat", "resume", "p", "dev", "--text", "重试", "--agent", "codex", "--thread", "alt", "--key", "retry-1"}, summaryClaude, receipt)
	body = bodyObject(t, calls[1].body)
	if got.code != 0 || calls[1].uri != "/cli/api/projects/p/chat" || body["thread_id"] != "dev" ||
		body["agent"] != "codex" || body["key"] != "retry-1" || body["text"] != "重试" {
		t.Fatalf("explicit resume %+v %+v", got, body)
	}

	// Missing chat_agent or "default" selects the default provider.
	for _, summary := range []string{`{"project_id":"p","thread_id":"dev","chat_agent":"default"}`, `{"project_id":"p","thread_id":"dev"}`} {
		got, calls = exchange(t, "", []string{"chat", "resume", "p", "dev", "--text", "hi"}, summary, receipt)
		body = bodyObject(t, calls[1].body)
		if got.code != 0 || body["agent"] != "default" || body["thread_id"] != "dev" {
			t.Fatalf("default agent %s: %+v %+v", summary, got, body)
		}
	}

	// --file and stdin replace --text.
	path := tempInput(t, "文件消息")
	got, calls = exchange(t, "", []string{"chat", "resume", "p", "dev", "--file", path}, summaryClaude, receipt)
	if body = bodyObject(t, calls[1].body); got.code != 0 || body["text"] != "文件消息" || body["thread_id"] != "dev" {
		t.Fatalf("named file resume %+v %+v", got, body)
	}
	got, calls = exchange(t, "来自标准输入\n", []string{"chat", "resume", "p", "dev", "--file", "-"}, summaryClaude, receipt)
	if body = bodyObject(t, calls[1].body); got.code != 0 || body["text"] != "来自标准输入\n" {
		t.Fatalf("stdin resume %+v %+v", got, body)
	}

	// Image-only resume reuses an existing image ID.
	reuse := strings.Repeat("a", 64)
	got, calls = exchange(t, "", []string{"chat", "resume", "p", "dev", "--image-id", reuse}, summaryClaude, receipt)
	body = bodyObject(t, calls[1].body)
	images, ok := body["images"].([]any)
	if got.code != 0 || len(calls) != 2 || body["text"] != "" || !ok || len(images) != 1 || images[0] != reuse || body["agent"] != "claude" {
		t.Fatalf("image id resume %+v %+v", got, body)
	}

	// Local image files are uploaded after verifying the session, then sent.
	dir := t.TempDir()
	data := testImageData("png")
	imgPath := writeImage(t, dir, "shot.png", data)
	uploadReply := imageUploadReply(t, data, "shot.png", "image/png")
	got, calls = exchange(t, "", []string{"chat", "resume", "p", "dev", "--image", imgPath}, summaryClaude, uploadReply, receipt)
	if got.code != 0 || len(calls) != 3 {
		t.Fatalf("image file resume %+v %+v", got, calls)
	}
	if calls[0].method != "GET" || calls[1].method != "POST" || calls[1].uri != "/cli/api/projects/p/images?name=shot.png" || calls[2].uri != "/cli/api/projects/p/chat" {
		t.Fatalf("image file calls %+v", calls)
	}
	body = bodyObject(t, calls[2].body)
	if images, ok = body["images"].([]any); !ok || len(images) != 1 || images[0] != imageDigest(data) || body["thread_id"] != "dev" || body["agent"] != "claude" {
		t.Fatalf("image file body %+v", body)
	}
}

func TestChatResumeHistory(t *testing.T) {
	t.Setenv("BATON_PROJECT_ID", "p")
	const summary = `{"project_id":"p","thread_id":"dev","chat_agent":"claude"}`
	const history = `{"thread_id":"dev","events":[{"type":"user.message"}]}`
	for _, args := range [][]string{
		{"chat", "resume", "p", "dev"},
		{"chat", "resume", "dev"},
	} {
		got, calls := exchange(t, "", args, summary, history)
		if got != (output{0, history, ""}) || len(calls) != 2 || calls[0].method != "GET" || calls[1].method != "GET" ||
			calls[0].uri != "/cli/api/projects/p/chat/sessions/dev" || calls[1].uri != "/cli/api/projects/p/threads/dev" {
			t.Fatalf("resume history %v: %+v %+v", args, got, calls)
		}
	}
}

func TestChatResumeUsageDoesNotSend(t *testing.T) {
	t.Setenv("BATON_PROJECT_ID", "p")
	imageID := strings.Repeat("b", 64)
	five := []string{"chat", "resume", "p", "dev"}
	for range 5 {
		five = append(five, "--image-id", imageID)
	}
	cases := [][]string{
		{"chat", "resume"},
		{"chat", "resume", "p", "../bad", "--text", "x"},
		{"chat", "resume", "../bad", "dev", "--text", "x"},
		{"chat", "resume", "p", "dev", "--text", "x", "--file", "y"},
		{"chat", "resume", "p", "dev", "--text", "   "},
		{"chat", "resume", "p", "dev", "--image-id", "bad"},
		five,
		{"chat", "resume", "p", "dev", "--text", "x", "--unknown", "y"},
		{"chat", "resume", "p", "dev", "--text", "x", "--thread", "../bad"},
		{"chat", "resume", "p", "dev", "--image", "/no/such/image.png"},
	}
	for _, args := range cases {
		got, calls := exchange(t, "", args)
		if got.code == 0 || got.out != "" || got.diag == "" || len(calls) != 0 {
			t.Fatalf("invalid resume %v: %+v %+v", args, got, calls)
		}
	}
	t.Setenv("BATON_PROJECT_ID", "")
	got, calls := exchange(t, "", []string{"chat", "resume", "dev", "--text", "x"})
	if got.code == 0 || got.out != "" || got.diag == "" || len(calls) != 0 {
		t.Fatalf("resume without project: %+v %+v", got, calls)
	}
}

func TestChatSessionHelp(t *testing.T) {
	got := invoke("", "--help")
	if got.code != 0 || got.diag != "" {
		t.Fatalf("help %+v", got)
	}
	for _, want := range []string{"chat sessions", "chat session", "chat resume", "--steer-run ID", "chat pull", "chat queue", "edit|cancel|now"} {
		if !strings.Contains(got.out, want) {
			t.Fatalf("help missing %q", want)
		}
	}
}
