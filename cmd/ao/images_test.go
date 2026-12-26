package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func testImageData(kind string) []byte {
	switch kind {
	case "png":
		return []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR-test")
	case "jpeg":
		return []byte("\xff\xd8\xff\xe0\x00\x10JFIF-test")
	case "gif":
		return []byte("GIF89a-test")
	case "webp":
		return []byte("RIFF\x10\x00\x00\x00WEBPVP8 test")
	}
	return nil
}

func writeImage(t *testing.T, dir, name string, data []byte) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func imageUploadReply(t *testing.T, data []byte, name, mime string) string {
	t.Helper()
	id := imageDigest(data)
	b, err := json.Marshal(object{
		"id": id, "name": name, "path": "images/" + id + filepath.Ext(name),
		"bytes": len(data), "mime": mime, "width": 1, "height": 2,
	})
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestImageUpload(t *testing.T) {
	cases := []struct {
		kind, name, mime string
	}{
		{"png", "pic one.png", "image/png"},
		{"jpeg", "photo.jpg", "image/jpeg"},
		{"gif", "anim.gif", "image/gif"},
		{"webp", "shot.webp", "image/webp"},
	}
	for _, tc := range cases {
		data := testImageData(tc.kind)
		dir := t.TempDir()
		path := writeImage(t, dir, tc.name, data)
		reply := imageUploadReply(t, data, tc.name, tc.mime)
		got, calls := exchange(t, "", []string{"image", "upload", "p", path}, reply)
		if got != (output{0, reply, ""}) || len(calls) != 1 {
			t.Fatalf("%s upload %+v %+v", tc.kind, got, calls)
		}
		r := calls[0]
		wantURI := "/cli/api/projects/p/images?name=" + strings.ReplaceAll(tc.name, " ", "+")
		if r.method != "POST" || r.uri != wantURI || r.mime != tc.mime || r.body != string(data) {
			t.Fatalf("%s request %+v", tc.kind, r)
		}
	}

	// Session project is used when only the file is given.
	setSession(t, "BATON_", "p", "chat", "run-1")
	data := testImageData("png")
	dir := t.TempDir()
	path := writeImage(t, dir, "a.png", data)
	reply := imageUploadReply(t, data, "a.png", "image/png")
	got, calls := exchange(t, "", []string{"image", "upload", path}, reply)
	if got.code != 0 || calls[0].uri != "/cli/api/projects/p/images?name=a.png" {
		t.Fatalf("session upload %+v %+v", got, calls)
	}
}

func TestImageUploadValidation(t *testing.T) {
	dir := t.TempDir()
	data := testImageData("png")
	valid := writeImage(t, dir, "a.png", data)
	text := writeImage(t, dir, "a.txt", []byte("not an image"))
	link := filepath.Join(dir, "link.png")
	if err := os.Symlink(valid, link); err != nil {
		t.Fatal(err)
	}
	big := filepath.Join(dir, "big.png")
	f, err := os.Create(big)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(imageLimit + 1); err != nil {
		t.Fatal(err)
	}
	f.Close()

	for _, args := range [][]string{
		{"image", "upload"},
		{"image", "upload", "p"},
		{"image", "upload", "p", filepath.Join(dir, "missing.png")},
		{"image", "upload", "p", text},
		{"image", "upload", "p", dir},
		{"image", "upload", "p", link},
		{"image", "upload", "p", big},
		{"image", "upload", "p", "-"},
		{"image", "upload", "../bad", valid},
		{"image", "upload", "p", valid, "extra"},
	} {
		got, calls := exchange(t, "", args)
		if got.code == 0 || got.out != "" || got.diag == "" || len(calls) != 0 {
			t.Fatalf("%v result %+v calls %+v", args, got, calls)
		}
	}

	// A response whose ID does not match the uploaded bytes is rejected.
	mismatch := fmt.Sprintf(`{"id":%q,"name":"a.png","path":"images/x.png","bytes":1,"mime":"image/png","width":1,"height":2}`, strings.Repeat("a", 64))
	got, calls := exchange(t, "", []string{"image", "upload", "p", valid}, mismatch)
	if got.code == 0 || got.out != "" || !strings.Contains(got.diag, "ID") || len(calls) != 1 {
		t.Fatalf("mismatched id %+v %+v", got, calls)
	}
}

func TestImageList(t *testing.T) {
	setSession(t, "BATON_", "p", "chat", "run-1")
	const reply = `{"images":[]}`
	for _, tc := range []struct {
		args []string
		uri  string
	}{
		{[]string{"image", "list"}, "/cli/api/projects/p/images"},
		{[]string{"image", "list", "p"}, "/cli/api/projects/p/images"},
		{[]string{"image", "list", "other"}, "/cli/api/projects/other/images"},
	} {
		got, calls := exchange(t, "", tc.args, reply)
		if got != (output{0, reply, ""}) || len(calls) != 1 || calls[0].method != "GET" || calls[0].uri != tc.uri || calls[0].body != "" {
			t.Fatalf("%v -> %+v %+v", tc.args, got, calls)
		}
	}
	for _, args := range [][]string{
		{"image", "list", "p", "extra"},
		{"image", "list", "../bad"},
	} {
		got, calls := exchange(t, "", args)
		if got.code == 0 || got.diag == "" || len(calls) != 0 {
			t.Fatalf("%v result %+v calls %+v", args, got, calls)
		}
	}
	t.Setenv("BATON_PROJECT_ID", "")
	got, _ := exchange(t, "", []string{"image", "list"})
	if got.code == 0 || got.diag == "" {
		t.Fatalf("missing project %+v", got)
	}
}

func TestImageDownload(t *testing.T) {
	data := testImageData("png")
	id := imageDigest(data)
	out := filepath.Join(t.TempDir(), "downloaded.png")
	got, calls := exchange(t, "", []string{"image", "download", "p", id, "--out", out}, string(data))
	if got != (output{0, "", ""}) || len(calls) != 1 || calls[0].method != "GET" || calls[0].uri != "/cli/api/projects/p/images/"+id || calls[0].body != "" {
		t.Fatalf("download %+v %+v", got, calls)
	}
	if b, err := os.ReadFile(out); err != nil || string(b) != string(data) {
		t.Fatalf("downloaded file %q %v", b, err)
	}

	// Existing output is never overwritten and no request is made.
	keep := filepath.Join(t.TempDir(), "keep.png")
	if err := os.WriteFile(keep, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, calls = exchange(t, "", []string{"image", "download", "p", id, "--out", keep})
	if got.code == 0 || got.diag == "" || len(calls) != 0 {
		t.Fatalf("existing output %+v %+v", got, calls)
	}
	if b, _ := os.ReadFile(keep); string(b) != "keep" {
		t.Fatalf("overwrote %q", b)
	}

	// Digest mismatch leaves no output file.
	badOut := filepath.Join(t.TempDir(), "bad.png")
	got, calls = exchange(t, "", []string{"image", "download", "p", id, "--out", badOut}, "tampered")
	if got.code == 0 || got.out != "" || got.diag == "" || len(calls) != 1 {
		t.Fatalf("digest mismatch %+v %+v", got, calls)
	}
	if _, err := os.Stat(badOut); !os.IsNotExist(err) {
		t.Fatalf("mismatch created output: %v", err)
	}

	// Session project default works with only the ID.
	setSession(t, "BATON_", "p", "chat", "run-1")
	envOut := filepath.Join(t.TempDir(), "env.png")
	got, calls = exchange(t, "", []string{"image", "download", id, "--out", envOut}, string(data))
	if got.code != 0 || calls[0].uri != "/cli/api/projects/p/images/"+id {
		t.Fatalf("session download %+v %+v", got, calls)
	}
}

func TestImageDownloadValidation(t *testing.T) {
	id := imageDigest(testImageData("png"))
	out := filepath.Join(t.TempDir(), "out.png")
	for _, args := range [][]string{
		{"image", "download"},
		{"image", "download", "p"},
		{"image", "download", "p", "short", "--out", out},
		{"image", "download", "p", "../bad", "--out", out},
		{"image", "download", "p", id},
		{"image", "download", "p", id, "--out", "-"},
		{"image", "download", "p", id, "--out", ""},
		{"image", "download", "p", id, "--out", out, "extra"},
	} {
		got, calls := exchange(t, "", args)
		if got.code == 0 || got.out != "" || got.diag == "" || len(calls) != 0 {
			t.Fatalf("%v result %+v calls %+v", args, got, calls)
		}
	}

	// Oversized downloads are rejected.
	big := strings.Repeat("x", imageLimit+1)
	got, _ := exchange(t, "", []string{"image", "download", "p", id, "--out", out}, big)
	if got.code == 0 || !strings.Contains(got.diag, "8 MiB") {
		t.Fatalf("oversized download %+v", got)
	}
	if _, err := os.Stat(out); !os.IsNotExist(err) {
		t.Fatalf("oversized download created output: %v", err)
	}
}

func TestChatSendImages(t *testing.T) {
	dir := t.TempDir()
	png := testImageData("png")
	jpg := testImageData("jpeg")
	pngPath := writeImage(t, dir, "photo.png", png)
	jpgPath := writeImage(t, dir, "cat.jpg", jpg)
	pngID, jpgID := imageDigest(png), imageDigest(jpg)
	reuse1 := strings.Repeat("1", 64)
	reuse2 := strings.Repeat("2", 64)
	const chatReply = `{"event_id":"e"}`
	replyPNG := imageUploadReply(t, png, "photo.png", "image/png")
	replyJPG := imageUploadReply(t, jpg, "cat.jpg", "image/jpeg")

	// Interleaved flags stay in command-line order; uploads use basename only.
	args := []string{"chat", "send", "p", "--text", "看看", "--image-id", reuse1, "--image", pngPath, "--image-id", reuse2, "--image", jpgPath}
	got, calls := exchange(t, "", args, replyPNG, replyJPG, chatReply)
	if got != (output{0, chatReply, ""}) || len(calls) != 3 {
		t.Fatalf("chat images %+v %+v", got, calls)
	}
	if calls[0].method != "POST" || calls[0].uri != "/cli/api/projects/p/images?name=photo.png" || calls[0].mime != "image/png" || calls[0].body != string(png) {
		t.Fatalf("first upload %+v", calls[0])
	}
	if calls[1].method != "POST" || calls[1].uri != "/cli/api/projects/p/images?name=cat.jpg" || calls[1].mime != "image/jpeg" || calls[1].body != string(jpg) {
		t.Fatalf("second upload %+v", calls[1])
	}
	body := bodyObject(t, calls[2].body)
	wantImages := []any{reuse1, pngID, reuse2, jpgID}
	if calls[2].method != "POST" || calls[2].uri != "/cli/api/projects/p/chat" || body["thread_id"] != "chat" || body["text"] != "看看" {
		t.Fatalf("chat request %+v %+v", calls[2], body)
	}
	images, ok := body["images"].([]any)
	if !ok || len(images) != len(wantImages) {
		t.Fatalf("images field %+v", body["images"])
	}
	for i := range wantImages {
		if images[i] != wantImages[i] {
			t.Fatalf("images[%d] = %v, want %v", i, images[i], wantImages[i])
		}
	}

	// Image-only message sends empty text and images.
	got, calls = exchange(t, "", []string{"chat", "send", "p", "--image", pngPath}, replyPNG, chatReply)
	body = bodyObject(t, calls[1].body)
	if got.code != 0 || body["text"] != "" || len(body["images"].([]any)) != 1 || body["images"].([]any)[0] != pngID {
		t.Fatalf("image only %+v %+v", got, body)
	}

	// Reusing an image ID needs no upload and still works with text.
	got, calls = exchange(t, "", []string{"chat", "send", "p", "--image-id", reuse1}, chatReply)
	body = bodyObject(t, calls[0].body)
	if got.code != 0 || len(calls) != 1 || len(body["images"].([]any)) != 1 || body["images"].([]any)[0] != reuse1 {
		t.Fatalf("image id only %+v %+v", got, body)
	}

	// No images keeps the original body without an images field.
	got, calls = exchange(t, "", []string{"chat", "send", "p", "--text", "纯文本"}, chatReply)
	body = bodyObject(t, calls[0].body)
	if got.code != 0 || body["text"] != "纯文本" {
		t.Fatalf("plain text %+v %+v", got, body)
	}
	if _, exists := body["images"]; exists {
		t.Fatalf("unexpected images field %+v", body)
	}

	// With --file, images can be combined with text file content.
	textFile := tempInput(t, "文件消息")
	got, calls = exchange(t, "", []string{"chat", "send", "p", "--file", textFile, "--image-id", reuse1}, chatReply)
	body = bodyObject(t, calls[0].body)
	if got.code != 0 || body["text"] != "文件消息" || len(body["images"].([]any)) != 1 {
		t.Fatalf("file and image %+v %+v", got, body)
	}
}

func TestChatSendImageValidation(t *testing.T) {
	dir := t.TempDir()
	png := testImageData("png")
	pngPath := writeImage(t, dir, "photo.png", png)
	textPath := writeImage(t, dir, "note.txt", []byte("not an image"))
	replyPNG := imageUploadReply(t, png, "photo.png", "image/png")
	id := imageDigest(png)

	// Five images exceed the limit before any request is sent.
	five := []string{"chat", "send", "p"}
	for range 5 {
		five = append(five, "--image-id", id)
	}
	for _, args := range [][]string{
		five,
		{"chat", "send", "p"},
		{"chat", "send", "p", "--image-id", id, "--text", "x", "--file", "-"},
		{"chat", "send", "p", "--image-id", "../bad"},
		{"chat", "send", "p", "--image-id", "ABCDEF" + strings.Repeat("0", 58)},
		{"chat", "send", "p", "--image-id", strings.Repeat("0", 63)},
		{"chat", "send", "p", "--image", textPath},
		{"chat", "send", "p", "--image", dir},
		{"chat", "send", "p", "--image", "-"},
		{"chat", "send", "p", "--image", pngPath, "--image", textPath},
		{"chat", "send", "p", "--image", pngPath, "--image-id", "../bad"},
	} {
		got, calls := exchange(t, "", args)
		if got.code == 0 || got.out != "" || got.diag == "" || len(calls) != 0 {
			t.Fatalf("%v result %+v calls %+v", args, got, calls)
		}
	}

	// A bad upload receipt stops before the chat POST.
	badReply := fmt.Sprintf(`{"id":%q,"name":"photo.png","path":"images/x.png","bytes":1,"mime":"image/png","width":1,"height":2}`, strings.Repeat("f", 64))
	got, calls := exchange(t, "", []string{"chat", "send", "p", "--text", "x", "--image", pngPath}, badReply)
	if got.code == 0 || got.out != "" || len(calls) != 1 || calls[0].uri != "/cli/api/projects/p/images?name=photo.png" {
		t.Fatalf("bad upload receipt %+v %+v", got, calls)
	}

	// Four images are accepted (three reuses and one upload), and help documents the command.
	args := []string{"chat", "send", "p", "--image-id", id, "--image-id", id, "--image-id", id, "--image", pngPath}
	got, calls = exchange(t, "", args, replyPNG, `{"event_id":"e"}`)
	if got.code != 0 || len(calls) != 2 || len(bodyObject(t, calls[1].body)["images"].([]any)) != 4 {
		t.Fatalf("four images %+v %+v", got, calls)
	}
	got = invoke("", "image", "--help")
	if got.code != 0 || !strings.Contains(got.out, "image upload") || !strings.Contains(got.out, "image download") {
		t.Fatalf("help %+v", got)
	}
}
