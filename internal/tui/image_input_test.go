package tui

import (
	"bytes"
	"context"
	"encoding/binary"
	"hash/crc32"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func writePNGChunk(buf *bytes.Buffer, typ string, payload []byte) {
	var hdr [4]byte
	binary.BigEndian.PutUint32(hdr[:], uint32(len(payload)))
	buf.Write(hdr[:])
	buf.WriteString(typ)
	buf.Write(payload)
	crc := crc32.NewIEEE()
	crc.Write([]byte(typ))
	crc.Write(payload)
	binary.BigEndian.PutUint32(hdr[:], crc.Sum32())
	buf.Write(hdr[:])
}

// craftedPNG 构造仅包含头部的最小 PNG，供 DecodeConfig 校验尺寸。
func craftedPNG(width, height int) []byte {
	var buf bytes.Buffer
	buf.Write([]byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'})
	ihdr := make([]byte, 13)
	binary.BigEndian.PutUint32(ihdr[0:4], uint32(width))
	binary.BigEndian.PutUint32(ihdr[4:8], uint32(height))
	ihdr[8] = 8 // bit depth
	ihdr[9] = 0 // grayscale
	writePNGChunk(&buf, "IHDR", ihdr)
	writePNGChunk(&buf, "IDAT", []byte{0x78, 0x9c, 0x03, 0x00, 0x00, 0x00, 0x00, 0x01})
	writePNGChunk(&buf, "IEND", nil)
	return buf.Bytes()
}

func realPNG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 4, 4))
	img.Set(1, 1, color.RGBA{R: 255, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func realJPEG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 4, 4))
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, nil); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func realGIF(t *testing.T) []byte {
	t.Helper()
	img := image.NewPaletted(image.Rect(0, 0, 4, 4), color.Palette{color.Black, color.White})
	var buf bytes.Buffer
	if err := gif.Encode(&buf, img, nil); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func webpVP8X(width, height int) []byte {
	payload := make([]byte, 10)
	w, h := uint32(width-1), uint32(height-1)
	payload[4], payload[5], payload[6] = byte(w), byte(w>>8), byte(w>>16)
	payload[7], payload[8], payload[9] = byte(h), byte(h>>8), byte(h>>16)
	var buf bytes.Buffer
	buf.WriteString("RIFF")
	var size [4]byte
	binary.LittleEndian.PutUint32(size[:], uint32(4+8+len(payload)))
	buf.Write(size[:])
	buf.WriteString("WEBP")
	buf.WriteString("VP8X")
	binary.LittleEndian.PutUint32(size[:], uint32(len(payload)))
	buf.Write(size[:])
	buf.Write(payload)
	return buf.Bytes()
}

func webpVP8L(width, height int) []byte {
	payload := make([]byte, 5)
	payload[0] = 0x2f
	bits := uint32(width-1)&0x3fff | (uint32(height-1)&0x3fff)<<14
	binary.LittleEndian.PutUint32(payload[1:5], bits)
	var buf bytes.Buffer
	buf.WriteString("RIFF")
	var size [4]byte
	binary.LittleEndian.PutUint32(size[:], uint32(4+8+len(payload)))
	buf.Write(size[:])
	buf.WriteString("WEBP")
	buf.WriteString("VP8L")
	binary.LittleEndian.PutUint32(size[:], uint32(len(payload)))
	buf.Write(size[:])
	buf.Write(payload)
	return buf.Bytes()
}

func webpVP8(width, height int) []byte {
	payload := make([]byte, 10)
	payload[3], payload[4], payload[5] = 0x9d, 0x01, 0x2a
	binary.LittleEndian.PutUint16(payload[6:8], uint16(width))
	binary.LittleEndian.PutUint16(payload[8:10], uint16(height))
	var buf bytes.Buffer
	buf.WriteString("RIFF")
	var size [4]byte
	binary.LittleEndian.PutUint32(size[:], uint32(4+8+len(payload)))
	buf.Write(size[:])
	buf.WriteString("WEBP")
	buf.WriteString("VP8 ")
	binary.LittleEndian.PutUint32(size[:], uint32(len(payload)))
	buf.Write(size[:])
	buf.Write(payload)
	return buf.Bytes()
}

func writeTemp(t *testing.T, dir, name string, data []byte) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, data, 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestReadPendingImageValidFormats(t *testing.T) {
	dir := t.TempDir()
	cases := []struct {
		name string
		data []byte
	}{
		{"pic.png", realPNG(t)},
		{"photo.jpg", realJPEG(t)},
		{"anim.gif", realGIF(t)},
		{"x.webp", webpVP8X(800, 600)},
		{"l.webp", webpVP8L(32, 16)},
		{"v.webp", webpVP8(320, 240)},
	}
	for _, tc := range cases {
		p := writeTemp(t, filepath.Join(dir, "sub"), tc.name, tc.data)
		got, err := readPendingImage(p)
		if err != nil {
			t.Fatalf("%s: unexpected error: %v", tc.name, err)
		}
		if got.Name != tc.name {
			t.Fatalf("name = %q, want basename %q", got.Name, tc.name)
		}
		if !bytes.Equal(got.Data, tc.data) {
			t.Fatalf("%s: data mismatch", tc.name)
		}
	}
}

func TestReadPendingImageRejectsOversizedFile(t *testing.T) {
	dir := t.TempDir()
	p := writeTemp(t, dir, "big.png", realPNG(t))
	f, err := os.OpenFile(p, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(maxImageBytes + 1); err != nil {
		f.Close()
		t.Fatal(err)
	}
	f.Close()
	_, err = readPendingImage(p)
	if err == nil || !strings.Contains(err.Error(), "8 MiB") {
		t.Fatalf("err = %v, want size limit error", err)
	}
}

func TestReadPendingImagePixelLimit(t *testing.T) {
	dir := t.TempDir()
	ok := writeTemp(t, dir, "ok.png", craftedPNG(4000, 5000)) // exactly 20M pixels
	if _, err := readPendingImage(ok); err != nil {
		t.Fatalf("20M pixels should pass: %v", err)
	}
	tooMany := writeTemp(t, dir, "big.png", craftedPNG(4001, 5000))
	if _, err := readPendingImage(tooMany); err == nil || !strings.Contains(err.Error(), "像素") {
		t.Fatalf("err = %v, want pixel limit error", err)
	}
	webpBig := writeTemp(t, dir, "big.webp", webpVP8X(6000, 6000))
	if _, err := readPendingImage(webpBig); err == nil || !strings.Contains(err.Error(), "像素") {
		t.Fatalf("webp err = %v, want pixel limit error", err)
	}
}

func TestReadPendingImageRejectsInvalid(t *testing.T) {
	dir := t.TempDir()
	empty := writeTemp(t, dir, "empty.png", nil)
	if _, err := readPendingImage(empty); err == nil {
		t.Fatal("empty file should fail")
	}
	if _, err := readPendingImage(dir); err == nil {
		t.Fatal("directory should fail")
	}
	text := writeTemp(t, dir, "fake.png", []byte("hello, this is not an image"))
	if _, err := readPendingImage(text); err == nil {
		t.Fatal("text masquerading as png should fail")
	}
	if _, err := readPendingImage(filepath.Join(dir, "missing.png")); err == nil {
		t.Fatal("missing file should fail")
	}
}

func installFakeTool(t *testing.T, dir, name, body string) {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
}

func absTool(t *testing.T, name string) string {
	t.Helper()
	p, err := exec.LookPath(name)
	if err != nil {
		t.Skipf("required host tool %s not found: %v", name, err)
	}
	return p
}

func TestReadClipboardWaylandPNG(t *testing.T) {
	if len(clipboardTools()) == 0 || clipboardTools()[0].name != "wl-paste" {
		t.Skip("not a Linux/Wayland-tool test platform")
	}
	cat := absTool(t, "cat")
	dir := t.TempDir()
	pngFile := writeTemp(t, dir, "clip.png", realPNG(t))
	fakeDir := filepath.Join(dir, "bin")
	if err := os.Mkdir(fakeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	installFakeTool(t, fakeDir, "wl-paste", `
seen=0
for a in "$@"; do [ "$a" = "image/png" ] && seen=1; done
[ "$seen" = 1 ] || exit 2
exec `+cat+` "`+pngFile+`"`)
	t.Setenv("WSL_INTEROP", "")
	t.Setenv("PATH", fakeDir)
	got, err := readClipboardImage(context.Background())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got.Name != "clipboard.png" {
		t.Fatalf("name = %q", got.Name)
	}
	if !bytes.Equal(got.Data, realPNG(t)) {
		t.Fatal("clipboard data mismatch")
	}
}

func TestReadClipboardFallsBackToXclip(t *testing.T) {
	if len(clipboardTools()) == 0 || clipboardTools()[0].name != "wl-paste" {
		t.Skip("not a Linux clipboard test platform")
	}
	cat := absTool(t, "cat")
	dir := t.TempDir()
	pngFile := writeTemp(t, dir, "clip.png", realPNG(t))
	fakeDir := filepath.Join(dir, "bin")
	if err := os.Mkdir(fakeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	installFakeTool(t, fakeDir, "wl-paste", "exit 1")
	installFakeTool(t, fakeDir, "xclip", `
seen=0
for a in "$@"; do [ "$a" = "image/png" ] && seen=1; done
[ "$seen" = 1 ] || exit 2
exec `+cat+` "`+pngFile+`"`)
	t.Setenv("WSL_INTEROP", "")
	t.Setenv("PATH", fakeDir)
	got, err := readClipboardImage(context.Background())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !bytes.Equal(got.Data, realPNG(t)) {
		t.Fatal("xclip data mismatch")
	}
}

func TestReadClipboardMissingToolsHint(t *testing.T) {
	if len(clipboardTools()) == 0 || clipboardTools()[0].name != "wl-paste" {
		t.Skip("not a Linux clipboard test platform")
	}
	t.Setenv("WSL_INTEROP", "")
	t.Setenv("PATH", t.TempDir())
	_, err := readClipboardImage(context.Background())
	if err == nil {
		t.Fatal("expected error when no clipboard tool exists")
	}
	msg := err.Error()
	for _, want := range []string{"wl-paste", "xclip", "安装"} {
		if !strings.Contains(msg, want) {
			t.Fatalf("error %q should mention %q", msg, want)
		}
	}
}

func TestReadClipboardDoesNotReadText(t *testing.T) {
	if len(clipboardTools()) == 0 || clipboardTools()[0].name != "wl-paste" {
		t.Skip("not a Linux clipboard test platform")
	}
	dir := t.TempDir()
	fakeDir := filepath.Join(dir, "bin")
	if err := os.Mkdir(fakeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	// 只有文本时请求 image/png 应当失败；即使被错误调用也不应把文本当图片。
	installFakeTool(t, fakeDir, "wl-paste", `
for a in "$@"; do [ "$a" = "image/png" ] && exit 1; done
echo "TOP-SECRET-CLIPBOARD-TEXT"
exit 0`)
	t.Setenv("WSL_INTEROP", "")
	t.Setenv("PATH", fakeDir)
	_, err := readClipboardImage(context.Background())
	if err == nil {
		t.Fatal("expected error for text-only clipboard")
	}
	if strings.Contains(err.Error(), "TOP-SECRET") {
		t.Fatalf("error leaked clipboard text: %v", err)
	}
}

func TestReadClipboardTimeout(t *testing.T) {
	if len(clipboardTools()) == 0 || clipboardTools()[0].name != "wl-paste" {
		t.Skip("not a Linux clipboard test platform")
	}
	sleep := absTool(t, "sleep")
	dir := t.TempDir()
	fakeDir := filepath.Join(dir, "bin")
	if err := os.Mkdir(fakeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	installFakeTool(t, fakeDir, "wl-paste", "exec "+sleep+" 5")
	t.Setenv("WSL_INTEROP", "")
	t.Setenv("PATH", fakeDir)
	old := clipboardTimeout
	clipboardTimeout = 150 * time.Millisecond
	defer func() { clipboardTimeout = old }()
	start := time.Now()
	_, err := readClipboardImage(context.Background())
	if err == nil || !strings.Contains(err.Error(), "超时") {
		t.Fatalf("err = %v, want timeout error", err)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("clipboard timeout did not stop promptly: %v", elapsed)
	}
}

func TestReadClipboardOutputLimit(t *testing.T) {
	if len(clipboardTools()) == 0 || clipboardTools()[0].name != "wl-paste" {
		t.Skip("not a Linux clipboard test platform")
	}
	cat := absTool(t, "cat")
	dir := t.TempDir()
	fakeDir := filepath.Join(dir, "bin")
	if err := os.Mkdir(fakeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	big := writeTemp(t, dir, "big.bin", nil)
	f, err := os.OpenFile(big, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(maxImageBytes + 1024); err != nil {
		f.Close()
		t.Fatal(err)
	}
	f.Close()
	installFakeTool(t, fakeDir, "wl-paste", "exec "+cat+` "`+big+`"`)
	t.Setenv("WSL_INTEROP", "")
	t.Setenv("PATH", fakeDir)
	_, err = readClipboardImage(context.Background())
	if err == nil || !strings.Contains(err.Error(), "8 MiB") {
		t.Fatalf("err = %v, want output limit error", err)
	}
}

func TestReadClipboardValidatesContent(t *testing.T) {
	if len(clipboardTools()) == 0 || clipboardTools()[0].name != "wl-paste" {
		t.Skip("not a Linux clipboard test platform")
	}
	cat := absTool(t, "cat")
	dir := t.TempDir()
	fakeDir := filepath.Join(dir, "bin")
	if err := os.Mkdir(fakeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	jpgFile := writeTemp(t, dir, "clip.jpg", realJPEG(t))
	installFakeTool(t, fakeDir, "wl-paste", "exec "+cat+` "`+jpgFile+`"`)
	t.Setenv("WSL_INTEROP", "")
	t.Setenv("PATH", fakeDir)
	if _, err := readClipboardImage(context.Background()); err == nil || !strings.Contains(err.Error(), "PNG") {
		t.Fatalf("err = %v, want non-PNG rejection", err)
	}

	bigPNG := writeTemp(t, dir, "huge.png", craftedPNG(5000, 5000))
	installFakeTool(t, fakeDir, "wl-paste", "exec "+cat+` "`+bigPNG+`"`)
	if _, err := readClipboardImage(context.Background()); err == nil || !strings.Contains(err.Error(), "像素") {
		t.Fatalf("err = %v, want pixel limit error", err)
	}
}

func TestDroppedImagePaths(t *testing.T) {
	home, _ := os.UserHomeDir()
	cases := []struct {
		name string
		in   string
		want []string
	}{
		{"absolute", "/tmp/a.png", []string{"/tmp/a.png"}},
		{"relative dot", "./img/a.jpg", []string{"./img/a.jpg"}},
		{"relative parent", "../img/a.webp", []string{"../img/a.webp"}},
		{"tilde", "~/Pictures/x.gif", []string{filepath.Join(home, "Pictures/x.gif")}},
		{"file uri", "file:///tmp/a%20b.png", []string{"/tmp/a b.png"}},
		{"file uri localhost", "file://localhost/tmp/a.png", []string{"/tmp/a.png"}},
		{"double quoted space", "\"/tmp/my image.png\"", []string{"/tmp/my image.png"}},
		{"single quoted space", "'/tmp/my image.png'", []string{"/tmp/my image.png"}},
		{"escaped space", `/tmp/my\ image.png`, []string{"/tmp/my image.png"}},
		{"newline separated", "/tmp/a.png\n/tmp/b.gif\n", []string{"/tmp/a.png", "/tmp/b.gif"}},
		{"multiple quoted", "\"/tmp/my img.png\" /tmp/b.png", []string{"/tmp/my img.png", "/tmp/b.png"}},
		{"escaped multiple", `/tmp/a\ b.png /tmp/c.png`, []string{"/tmp/a b.png", "/tmp/c.png"}},
		{"mixed text", "看看这张图 /tmp/a.png", nil},
		{"mixed after newline", "/tmp/a.png\nhello", nil},
		{"remote url", "https://example.com/a.png", nil},
		{"remote file host", "file://server/share/a.png", nil},
		{"plain chat", "你好呀，今天怎么样？", nil},
		{"empty", "   \n\t ", nil},
		{"non-image path", "/tmp/notes.txt", nil},
		{"bare filename", "a.png", nil},
		{"unclosed quote", "\"/tmp/a.png", nil},
		{"shell metachar", "/tmp/a.png; rm -rf /", nil},
		{"shell substitution", "/tmp/$(whoami).png", nil},
	}
	for _, tc := range cases {
		got := droppedImagePaths(tc.in)
		if len(got) != len(tc.want) {
			t.Fatalf("%s: got %v, want %v", tc.name, got, tc.want)
		}
		for i := range got {
			if got[i] != tc.want[i] {
				t.Fatalf("%s: got %v, want %v", tc.name, got, tc.want)
			}
		}
	}
}

func TestClipboardWSL(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("WSL")
	}
	t.Setenv("WSL_INTEROP", "fixture")
	paths := droppedImagePaths("\"C:\\Users\\Example\\test 1.png\" D:\\foo.jpg")
	if len(paths) != 2 || paths[0] != "/mnt/c/Users/Example/test 1.png" || paths[1] != "/mnt/d/foo.jpg" {
		t.Fatal(paths)
	}
	cat := absTool(t, "cat")
	dir := t.TempDir()
	img := realPNG(t)
	p := writeTemp(t, dir, "clip.png", img)
	installFakeTool(t, dir, "powershell.exe", "[ \"$1\" = -NoProfile ] || exit 1\nexec "+cat+" \""+p+"\"")
	t.Setenv("PATH", dir)
	got, err := readClipboardImage(t.Context())
	if err != nil || !bytes.Equal(got.Data, img) {
		t.Fatal(err)
	}
}
