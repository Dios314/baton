package agent

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"alwayson/internal/core"
)

func imageHash(data []byte) string {
	return fmt.Sprintf("%x", sha256.Sum256(data))
}

func imageEntry(mime string, data []byte, name string) core.Image {
	return core.Image{ID: imageHash(data), Name: name, Path: "/untrusted/path", MIME: mime, Bytes: len(data)}
}

func fakeImageReader(files map[string][]byte, mimes map[string]string) func(string) (core.Image, []byte, error) {
	return func(id string) (core.Image, []byte, error) {
		data, ok := files[id]
		if !ok {
			return core.Image{}, nil, core.ErrMissing
		}
		return core.Image{ID: id, MIME: mimes[id], Bytes: len(data)}, data, nil
	}
}

func TestImageMaterializePathsAndTrust(t *testing.T) {
	for _, tc := range []struct{ mime, ext string }{
		{"image/png", "png"},
		{"image/jpeg", "jpg"},
		{"image/gif", "gif"},
		{"image/webp", "webp"},
	} {
		t.Run(tc.ext, func(t *testing.T) {
			dir := t.TempDir()
			data := []byte("raw-" + tc.ext + "-bytes")
			img := imageEntry(tc.mime, data, "../../evil-"+tc.ext+" name.png")
			files := map[string][]byte{img.ID: data}
			mimes := map[string]string{img.ID: tc.mime}
			out, err := prepareImages(dir, []core.Image{img}, nil, fakeImageReader(files, mimes))
			if err != nil {
				t.Fatal(err)
			}
			want := "images/" + img.ID + "." + tc.ext
			if len(out.event) != 1 || out.event[0] != want || out.total != int64(len(data)) || out.skipped != 0 {
				t.Fatalf("unexpected result %+v, want %s", out, want)
			}
			if !trustedImagePath(want) {
				t.Fatal("generated path not trusted")
			}
			stored, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(want)))
			if err != nil || string(stored) != string(data) {
				t.Fatal(err, string(stored))
			}
			info, err := os.Lstat(filepath.Join(dir, filepath.FromSlash(want)))
			if err != nil || info.Mode().Perm() != 0600 {
				t.Fatal(err, info)
			}
			if strings.Contains(want, "evil") || strings.Contains(want, "name") {
				t.Fatal("user name leaked into path", want)
			}
			entries, err := os.ReadDir(filepath.Join(dir, "images"))
			if err != nil || len(entries) != 1 {
				t.Fatal(err, entries)
			}
		})
	}
}

func TestImageValidationRejectsBadEntries(t *testing.T) {
	good := []byte("valid-image-data")
	goodID := imageHash(good)
	cases := []struct {
		name  string
		img   core.Image
		data  []byte
		got   core.Image
		readE error
	}{
		{"uppercase-id", core.Image{ID: strings.ToUpper(goodID), MIME: "image/png", Bytes: len(good)}, good, core.Image{}, nil},
		{"short-id", core.Image{ID: "abcd", MIME: "image/png", Bytes: len(good)}, good, core.Image{}, nil},
		{"traversal-id", core.Image{ID: "../escape", MIME: "image/png", Bytes: len(good)}, good, core.Image{}, nil},
		{"unsupported-mime", core.Image{ID: goodID, MIME: "image/svg+xml", Bytes: len(good)}, good, core.Image{}, nil},
		{"zero-bytes", core.Image{ID: goodID, MIME: "image/png", Bytes: 0}, good, core.Image{}, nil},
		{"size-mismatch", core.Image{ID: goodID, MIME: "image/png", Bytes: len(good) + 1}, good, core.Image{}, nil},
		{"oversized", core.Image{ID: goodID, MIME: "image/png", Bytes: core.MaxImageBytes + 1}, good, core.Image{}, nil},
		{"hash-mismatch", core.Image{ID: imageHash([]byte("other")), MIME: "image/png", Bytes: len(good)}, good, core.Image{}, nil},
		{"read-error", core.Image{ID: goodID, MIME: "image/png", Bytes: len(good)}, good, core.Image{}, errors.New("gone")},
		{"returned-id-mismatch", core.Image{ID: goodID, MIME: "image/png", Bytes: len(good)}, good, core.Image{ID: imageHash([]byte("other")), MIME: "image/png", Bytes: len(good)}, nil},
		{"returned-mime-mismatch", core.Image{ID: goodID, MIME: "image/png", Bytes: len(good)}, good, core.Image{ID: goodID, MIME: "image/jpeg", Bytes: len(good)}, nil},
		{"returned-size-mismatch", core.Image{ID: goodID, MIME: "image/png", Bytes: len(good)}, good, core.Image{ID: goodID, MIME: "image/png", Bytes: len(good) + 2}, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			read := func(id string) (core.Image, []byte, error) {
				if tc.readE != nil {
					return core.Image{}, nil, tc.readE
				}
				return tc.got, tc.data, nil
			}
			out, err := prepareImages(dir, []core.Image{tc.img}, nil, read)
			if err != nil {
				t.Fatal(err)
			}
			if len(out.event) != 0 || out.skipped != 1 || out.total != 0 {
				t.Fatalf("invalid image was not rejected: %+v", out)
			}
			if _, err := os.Stat(filepath.Join(dir, "images")); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("unexpected images directory: %v", err)
			}
		})
	}
}

func TestImageBudgetPrioritizesEventAttachments(t *testing.T) {
	dir := t.TempDir()
	var events []core.Image
	files := map[string][]byte{}
	mimes := map[string]string{}
	for i := 0; i < 4; i++ {
		data := make([]byte, core.MaxImageBytes)
		for j := range data {
			data[j] = byte(i + 1)
		}
		img := imageEntry("image/png", data, fmt.Sprintf("event-%d.png", i))
		events = append(events, img)
		files[img.ID] = data
		mimes[img.ID] = "image/png"
	}
	projectData := make([]byte, core.MaxImageBytes)
	for j := range projectData {
		projectData[j] = 9
	}
	projectImg := imageEntry("image/jpeg", projectData, "project.jpg")
	files[projectImg.ID] = projectData
	mimes[projectImg.ID] = "image/jpeg"
	out, err := prepareImages(dir, events, []core.Image{projectImg}, fakeImageReader(files, mimes))
	if err != nil {
		t.Fatal(err)
	}
	if out.total != int64(imageTotalLimit) || out.skipped != 1 {
		t.Fatalf("budget wrong: %+v", out)
	}
	if len(out.event) != 4 {
		t.Fatalf("event images should be prioritized: %+v", out.event)
	}
	for _, img := range events {
		if _, err := os.Stat(filepath.Join(dir, "images", img.ID+".png")); err != nil {
			t.Fatal("event image not materialized", err)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "images", projectImg.ID+".jpg")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("over-budget project image materialized", err)
	}
}

func TestImageDuplicateMaterializedOnce(t *testing.T) {
	dir := t.TempDir()
	data := []byte("same-image")
	img := imageEntry("image/png", data, "dup.png")
	calls := 0
	read := func(id string) (core.Image, []byte, error) {
		calls++
		return img, data, nil
	}
	out, err := prepareImages(dir, []core.Image{img}, []core.Image{img}, read)
	if err != nil {
		t.Fatal(err)
	}
	if calls != 1 || out.total != int64(len(data)) || len(out.event) != 1 || out.skipped != 0 {
		t.Fatalf("duplicate handling wrong: calls=%d %+v", calls, out)
	}
}

func TestImagePromptTrustedPathsOnly(t *testing.T) {
	if got := imagePrompt("codex", nil, 0); got != "" {
		t.Fatalf("unexpected prompt without images: %q", got)
	}
	data := []byte("prompt-image")
	id := imageHash(data)
	rel := "images/" + id + ".png"
	for _, name := range providers {
		got := imagePrompt(name, []string{rel, "images/../evil.png", "images/" + id + ".svg"}, 2)
		if !strings.Contains(got, rel) {
			t.Errorf("%s prompt missing trusted path: %q", name, got)
		}
		if strings.Contains(got, "evil") || strings.Contains(got, ".svg") {
			t.Errorf("%s prompt leaked untrusted path: %q", name, got)
		}
		if !strings.Contains(got, "视觉") || !strings.Contains(got, "不要编造") || !strings.Contains(got, "image download") {
			t.Errorf("%s prompt missing vision/download guidance: %q", name, got)
		}
		if !strings.Contains(got, "Bash") || !strings.Contains(got, "images/") {
			t.Errorf("%s prompt missing Bash access note: %q", name, got)
		}
		if name == "codebuddy" {
			if !strings.Contains(got, "@"+rel) {
				t.Errorf("codebuddy prompt must use @images path: %q", got)
			}
		} else if strings.Contains(got, "@images/") {
			t.Errorf("%s prompt should not use codebuddy @ syntax: %q", name, got)
		}
	}
}

func TestAppendCLIArgsCodexImagesAndCompatibility(t *testing.T) {
	base, _ := arguments("codex", "fixture-model", "prompt", 10*time.Second)
	if len(base) == 0 || base[len(base)-1] != "-" {
		t.Fatalf("codex base args must end with stdin marker: %v", base)
	}
	noImages := appendCLIArgs("codex", append([]string{}, base...), nil, nil)
	if !slicesEqual(noImages, base) {
		t.Fatalf("no-image args changed:\n got %v\nwant %v", noImages, base)
	}
	flags := []string{"--mcp-config", "/tmp/mcp.json"}
	withFlags := appendCLIArgs("codex", append([]string{}, base...), flags, nil)
	want := append(append([]string{}, base[:len(base)-1]...), "--mcp-config", "/tmp/mcp.json", "-")
	if !slicesEqual(withFlags, want) {
		t.Fatalf("flagged args changed:\n got %v\nwant %v", withFlags, want)
	}
	data := []byte("codex-image")
	id := imageHash(data)
	rel := "images/" + id + ".png"
	got := appendCLIArgs("codex", append([]string{}, base...), flags, []string{rel, "images/../bad.png"})
	if got[len(got)-1] != "-" {
		t.Fatalf("stdin marker not last: %v", got)
	}
	joined := strings.Join(got, " ")
	if strings.Count(joined, "-i ") != 1 || !strings.Contains(joined, "-i "+rel) {
		t.Fatalf("codex image args wrong: %v", got)
	}
	if strings.Contains(joined, "bad.png") {
		t.Fatalf("untrusted image passed to codex: %v", got)
	}
	// Multiple images each get their own native -i pair before the final marker.
	rel2 := "images/" + imageHash([]byte("second")) + ".jpg"
	got = appendCLIArgs("codex", append([]string{}, base...), nil, []string{rel, rel2})
	if strings.Count(strings.Join(got, " "), "-i ") != 2 || got[len(got)-1] != "-" {
		t.Fatalf("multiple codex images wrong: %v", got)
	}
	claudeBase, _ := arguments("claude", "fixture-model", "prompt", 10*time.Second)
	claudeArgs := appendCLIArgs("claude", append([]string{}, claudeBase...), flags, []string{rel})
	if strings.Contains(strings.Join(claudeArgs, " "), "-i ") || !slicesEqual(claudeArgs, append(append([]string{}, claudeBase...), flags...)) {
		t.Fatalf("non-codex args changed: %v", claudeArgs)
	}
}

func slicesEqual(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestRunCodexGetsImagesInArgsAndPrompt(t *testing.T) {
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 4, 3))); err != nil {
		t.Fatal(err)
	}
	data := buf.Bytes()
	img := imageEntry("image/png", data, "evil-name.png")
	script := filepath.Join(t.TempDir(), "codex")
	body := `#!/bin/sh
set -eu
last=""
for a in "$@"; do last="$a"; done
test "$last" = "-"
case "$*" in *"-i images/$ID.png"*) :;; *) exit 41;; esac
test -f "images/$ID.png"
prompt=$(cat)
case "$prompt" in *"images/$ID.png"*) :;; *) exit 42;; esac
case "$prompt" in *"evil-name"*) exit 43;; esac
case "$prompt" in *"image download"*) exit 44;; esac
cat <<'RESULT'
{"type":"thread.started","thread_id":"sid"}
{"type":"item.completed","item":{"type":"agent_message","text":"done"}}
{"type":"turn.completed","usage":{"input_tokens":2,"output_tokens":3}}
RESULT
`
	body = strings.ReplaceAll(body, "$ID", img.ID)
	if err := os.WriteFile(script, []byte(body), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ALWAYSON_CODEX_BIN", script)
	t.Setenv("ALWAYSON_CODEX_MODEL", "fixture-model")
	h, err := NewHost("codex", 10*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	s, err := core.New(t.TempDir(), "p", "test", "demo", "UTC")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := s.PutImage(img.Name, data); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Chat(core.ChatInput{Key: "img-once", Text: "look", Images: []string{img.ID}}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Step(t.Context(), h, nil); err != nil {
		t.Fatal(err)
	}
	msgs, err := s.Messages()
	if err != nil || len(msgs) != 1 || msgs[0].Text != "done" {
		t.Fatal(msgs, err)
	}
}
