package tui

import (
	"alwayson/internal/core"
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const (
	maxImageBytes  = core.MaxImageBytes
	maxImagePixels = core.MaxImagePixels
	clipboardName  = "clipboard.png"
)

// clipboardTimeout 是读取剪贴板的总硬超时，测试可临时调整。
var clipboardTimeout = 3 * time.Second

var errImageTooLarge = fmt.Errorf("图片超过 %d MiB 上限", maxImageBytes>>20)

// pendingImage 是尚未上传的本地图片。
type pendingImage struct {
	Name string
	Data []byte
}

// readPendingImage 读取一个普通图片文件，校验大小、格式与像素上限。
func readPendingImage(path string) (pendingImage, error) {
	if strings.TrimSpace(path) == "" {
		return pendingImage{}, errors.New("图片路径为空")
	}
	fi, err := os.Lstat(path)
	if err != nil {
		return pendingImage{}, fmt.Errorf("读取图片失败: %w", err)
	}
	if !fi.Mode().IsRegular() {
		return pendingImage{}, fmt.Errorf("只能读取普通文件: %s", filepath.Base(path))
	}
	if fi.Size() > maxImageBytes {
		return pendingImage{}, errImageTooLarge
	}
	if fi.Size() == 0 {
		return pendingImage{}, errors.New("图片文件为空")
	}
	f, err := os.Open(path)
	if err != nil {
		return pendingImage{}, fmt.Errorf("读取图片失败: %w", err)
	}
	defer f.Close()
	if ffi, err := f.Stat(); err != nil {
		return pendingImage{}, fmt.Errorf("读取图片失败: %w", err)
	} else if !ffi.Mode().IsRegular() {
		return pendingImage{}, fmt.Errorf("只能读取普通文件: %s", filepath.Base(path))
	} else if ffi.Size() > maxImageBytes {
		return pendingImage{}, errImageTooLarge
	}
	data, err := io.ReadAll(io.LimitReader(f, maxImageBytes+1))
	if err != nil {
		return pendingImage{}, fmt.Errorf("读取图片失败: %w", err)
	}
	if len(data) > maxImageBytes {
		return pendingImage{}, errImageTooLarge
	}
	if err := validateImageData(data, false); err != nil {
		return pendingImage{}, err
	}
	return pendingImage{Name: filepath.Base(path), Data: data}, nil
}

// validateImageData 按内容检测图片格式并校验尺寸，不信任扩展名。
func validateImageData(data []byte, requirePNG bool) error {
	if len(data) == 0 {
		return errors.New("图片数据为空")
	}
	if len(data) > maxImageBytes {
		return errImageTooLarge
	}
	ctype := http.DetectContentType(data)
	if requirePNG && ctype != "image/png" {
		return errors.New("剪贴板内容不是 PNG 图片")
	}
	switch ctype {
	case "image/png", "image/jpeg", "image/gif", "image/webp":
	default:
		return errors.New("不支持的图片格式（仅支持 PNG、JPEG、GIF、WebP）")
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	w, h := cfg.Width, cfg.Height
	if err != nil {
		return fmt.Errorf("图片数据无效: %w", err)
	}
	if w <= 0 || h <= 0 {
		return errors.New("图片尺寸无效")
	}
	if w > maxImagePixels/h {
		return fmt.Errorf("图片像素 %dx%d 超过 %d 上限", w, h, maxImagePixels)
	}
	return nil
}

type clipboardTool struct {
	name string
	args []string
}

// WSL may not import the Windows PATH. Use the fixed PowerShell command only
// on an explicit paste. Never interpolate clipboard contents into a command.
func wslClipboard() bool {
	if v, ok := os.LookupEnv("WSL_INTEROP"); ok {
		return v != ""
	}
	_, err := os.Stat("/proc/sys/fs/binfmt_misc/WSLInterop")
	return err == nil
}
func windowsClipboard() clipboardTool {
	bin := "powershell.exe"
	if runtime.GOOS == "linux" {
		if _, err := exec.LookPath(bin); err != nil {
			bin = "/mnt/c/Windows/System32/WindowsPowerShell/v1.0/powershell.exe"
		}
	}
	const readPNG = `$ErrorActionPreference='Stop'
Add-Type -AssemblyName System.Windows.Forms
$img=[Windows.Forms.Clipboard]::GetImage()
if ($null -eq $img -or [long]$img.Width*$img.Height -gt 20000000) {exit 1}
$img.Save([Console]::OpenStandardOutput(), [Drawing.Imaging.ImageFormat]::Png)`
	return clipboardTool{bin, []string{"-NoProfile", "-NonInteractive", "-STA", "-Command", readPNG}}
}
func clipboardTools() []clipboardTool {
	switch runtime.GOOS {
	case "darwin":
		return []clipboardTool{
			{name: "pngpaste", args: []string{"-"}},
		}
	case "windows":
		return []clipboardTool{windowsClipboard()}
	case "linux", "freebsd", "openbsd", "netbsd":
		tools := []clipboardTool{
			{name: "wl-paste", args: []string{"--no-newline", "--type", "image/png"}},
			{name: "xclip", args: []string{"-selection", "clipboard", "-t", "image/png", "-o"}},
		}
		if runtime.GOOS == "linux" && wslClipboard() {
			tools = append(tools, windowsClipboard())
		}
		return tools
	default:
		return nil
	}
}

// readClipboardImage 通过本机剪贴板工具读取 PNG 图片，只执行固定命令。
func readClipboardImage(ctx context.Context) (pendingImage, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithTimeout(ctx, clipboardTimeout)
	defer cancel()
	tools := clipboardTools()
	if len(tools) == 0 {
		return pendingImage{}, errors.New("当前平台不支持读取剪贴板图片：macOS 请安装 pngpaste")
	}
	found := false
	var lastErr error
	for _, tool := range tools {
		if ctx.Err() != nil {
			break
		}
		bin, err := exec.LookPath(tool.name)
		if err != nil {
			if lastErr == nil {
				lastErr = fmt.Errorf("未找到 %s", tool.name)
			}
			continue
		}
		found = true
		data, err := runClipboardTool(ctx, bin, tool.args)
		if err != nil {
			if errors.Is(err, context.DeadlineExceeded) || ctx.Err() == context.DeadlineExceeded {
				return pendingImage{}, errors.New("读取剪贴板图片超时")
			}
			if errors.Is(err, errImageTooLarge) {
				return pendingImage{}, err
			}
			lastErr = err
			continue
		}
		if err := validateImageData(data, true); err != nil {
			lastErr = err
			continue
		}
		return pendingImage{Name: clipboardName, Data: data}, nil
	}
	if ctx.Err() == context.DeadlineExceeded {
		return pendingImage{}, errors.New("读取剪贴板图片超时")
	}
	if !found {
		return pendingImage{}, errors.New("未找到剪贴板图片读取工具：Wayland 请安装 wl-clipboard（wl-paste），X11 请安装 xclip，macOS 请安装 pngpaste")
	}
	if lastErr != nil {
		return pendingImage{}, fmt.Errorf("未能从剪贴板读取 PNG 图片: %w", lastErr)
	}
	return pendingImage{}, errors.New("未能从剪贴板读取 PNG 图片")
}

// limitedBuffer 在超过上限时触发回调并拒绝继续写入。
type limitedBuffer struct {
	buf        bytes.Buffer
	max        int
	overflow   bool
	onOverflow func()
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	if b.buf.Len()+len(p) > b.max {
		b.overflow = true
		if b.onOverflow != nil {
			b.onOverflow()
		}
		return 0, errImageTooLarge
	}
	return b.buf.Write(p)
}

func runClipboardTool(parent context.Context, bin string, args []string) ([]byte, error) {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	lb := &limitedBuffer{max: maxImageBytes, onOverflow: cancel}
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Stdin = nil
	cmd.Stdout = lb
	cmd.Stderr = io.Discard
	cmd.WaitDelay = 200 * time.Millisecond
	err := cmd.Run()
	if lb.overflow {
		return nil, errImageTooLarge
	}
	if err != nil {
		if parent.Err() == context.DeadlineExceeded {
			return nil, context.DeadlineExceeded
		}
		if parent.Err() != nil {
			return nil, parent.Err()
		}
		return nil, fmt.Errorf("%s 读取失败: %w", filepath.Base(bin), err)
	}
	if lb.buf.Len() == 0 {
		return nil, errors.New("剪贴板为空")
	}
	return lb.buf.Bytes(), nil
}

// droppedImagePaths 识别整段文本是否仅为终端拖入/粘贴的一个或多个本地图片路径。
// 仅在整段内容都是合法本地图片路径时返回路径列表，不读取文件；普通对话或远程 URL 返回 nil。
func droppedImagePaths(text string) []string {
	// Windows Terminal may send Explorer paths directly to WSL.
	if runtime.GOOS == "linux" && strings.Contains(text, ":\\") && wslClipboard() {
		text = strings.ReplaceAll(text, "\\", "/")
	}
	tokens, ok := splitDropTokens(text)
	if !ok || len(tokens) == 0 {
		return nil
	}
	paths := make([]string, 0, len(tokens))
	for _, tok := range tokens {
		p, ok := dropTokenToPath(tok)
		if !ok {
			return nil
		}
		paths = append(paths, p)
	}
	return paths
}

// splitDropTokens 按类 shell 规则拆分引号与反斜杠转义后的词元。
func splitDropTokens(text string) ([]string, bool) {
	var tokens []string
	var cur strings.Builder
	hasToken := false
	inSingle, inDouble := false, false
	runes := []rune(text)
	for i := 0; i < len(runes); i++ {
		r := runes[i]
		switch {
		case inSingle:
			if r == '\'' {
				inSingle = false
			} else {
				cur.WriteRune(r)
			}
		case inDouble:
			switch r {
			case '"':
				inDouble = false
			case '\\':
				if i+1 >= len(runes) {
					return nil, false
				}
				i++
				cur.WriteRune(runes[i])
			default:
				cur.WriteRune(r)
			}
		default:
			switch r {
			case ' ', '\t', '\n', '\r', '\v', '\f':
				if hasToken {
					tokens = append(tokens, cur.String())
					cur.Reset()
					hasToken = false
				}
			case '\'':
				inSingle = true
				hasToken = true
			case '"':
				inDouble = true
				hasToken = true
			case '\\':
				if i+1 >= len(runes) {
					return nil, false
				}
				i++
				cur.WriteRune(runes[i])
				hasToken = true
			default:
				cur.WriteRune(r)
				hasToken = true
			}
		}
	}
	if inSingle || inDouble {
		return nil, false
	}
	if hasToken {
		tokens = append(tokens, cur.String())
	}
	return tokens, true
}

func dropTokenToPath(tok string) (string, bool) {
	if tok == "" {
		return "", false
	}
	for _, r := range tok {
		if r < 0x20 || r == 0x7f {
			return "", false
		}
		switch r {
		case '$', '`', ';', '|', '&', '<', '>':
			return "", false
		}
	}
	lower := strings.ToLower(tok)
	if len(tok) > 3 && lower[0] >= 'a' && lower[0] <= 'z' && lower[1:3] == ":/" && runtime.GOOS == "linux" && wslClipboard() {
		tok = "/mnt/" + lower[:1] + tok[2:]
		lower = strings.ToLower(tok)
	}
	if strings.HasPrefix(lower, "file://") {
		u, err := url.Parse(tok)
		if err != nil || !strings.EqualFold(u.Scheme, "file") {
			return "", false
		}
		if u.Host != "" && !strings.EqualFold(u.Host, "localhost") {
			return "", false
		}
		if u.RawQuery != "" || u.Fragment != "" {
			return "", false
		}
		p := u.Path
		if !strings.HasPrefix(p, "/") || !hasImageExt(p) {
			return "", false
		}
		return p, true
	}
	if strings.Contains(tok, "://") {
		return "", false
	}
	switch {
	case strings.HasPrefix(tok, "/"):
		if !hasImageExt(tok) {
			return "", false
		}
		return tok, true
	case strings.HasPrefix(tok, "~/"):
		home, err := os.UserHomeDir()
		if err != nil || home == "" {
			return "", false
		}
		p := filepath.Join(home, tok[2:])
		if !hasImageExt(p) {
			return "", false
		}
		return p, true
	case strings.HasPrefix(tok, "./"), strings.HasPrefix(tok, "../"), strings.Contains(tok, "/"):
		if !hasImageExt(tok) {
			return "", false
		}
		return tok, true
	}
	return "", false
}

func hasImageExt(p string) bool {
	switch strings.ToLower(filepath.Ext(p)) {
	case ".png", ".jpg", ".jpeg", ".gif", ".webp":
		return true
	}
	return false
}
