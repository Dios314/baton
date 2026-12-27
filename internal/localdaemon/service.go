// Package localdaemon manages the shared, per-user Baton service on Linux.
package localdaemon

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	unit    = "batond.service"
	addr    = "127.0.0.1:8787"
	budget  = 2 * time.Minute
	logHint = "journalctl --user -u batond.service -n 80 --no-pager --output=json --output-fields=PRIORITY,MESSAGE"
)

type controller struct {
	probe func(context.Context) (bool, error)
	run   func(context.Context, string, ...string) (string, error)
}

func local() controller {
	return controller{
		probe: func(ctx context.Context) (bool, error) {
			return probe(ctx, "http://"+addr+"/cli/api/health")
		},
		run: runTool,
	}
}

// Ensure is for callers that selected the default local API. API overrides
// belong to the caller and are never sent to the user manager.
func Ensure(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	return local().ensure(ctx)
}

// Command controls only the named user unit, even if an unmanaged daemon
// currently serves the local API.
func Command(ctx context.Context, action string, out io.Writer) error {
	ctx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	return local().command(ctx, action, out)
}

var healthClient = &http.Client{
	Timeout:       750 * time.Millisecond,
	Transport:     &http.Transport{DisableKeepAlives: true, DisableCompression: true, MaxResponseHeaderBytes: 32 << 10},
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

// Only a refused connection means it is safe to try starting a daemon.
func probe(ctx context.Context, url string) (bool, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return false, err
	}
	res, err := healthClient.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
		if errors.Is(err, syscall.ECONNREFUSED) {
			return false, nil
		}
		return false, fmt.Errorf("%s 可能已被占用，无法确认 Baton 服务: %w", req.URL.Host, err)
	}
	defer res.Body.Close()
	var h struct {
		OK, Chat    bool
		Mode, Agent string
	}
	const limit = 64 << 10
	if res.StatusCode == http.StatusOK {
		data, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
		if err == nil && len(data) <= limit && json.Unmarshal(data, &h) == nil &&
			h.OK && h.Chat && h.Mode == "privileged" && strings.TrimSpace(h.Agent) != "" {
			return true, nil
		}
	}
	return false, fmt.Errorf("%s 已被占用，%s 未返回兼容的 Baton 健康信息 (HTTP %d)，请检查端口或指定 --api", req.URL.Host, req.URL.Path, res.StatusCode)
}

func probeTimedOut(err error) bool {
	var e net.Error
	return errors.Is(err, context.DeadlineExceeded) || errors.As(err, &e) && e.Timeout()
}

// batond listens before restoring project databases. Only wait through a
// header timeout if the user manager confirms a live service process.
func (c controller) checkExisting(ctx context.Context) (bool, error) {
	ready, err := c.probe(ctx)
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	if err == nil || !probeTimedOut(err) {
		return ready, err
	}
	s, showErr := c.show(ctx)
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	if showErr != nil || s.missing || !s.Active || s.PID <= 0 {
		return false, err
	}
	err = c.waitReady(ctx)
	return err == nil, err
}

func (c controller) ensure(ctx context.Context) error {
	if ready, err := c.checkExisting(ctx); ready || err != nil {
		return err
	}
	return c.install(ctx, true)
}

func (c controller) command(ctx context.Context, action string, out io.Writer) error {
	switch action {
	case "logs":
		logs, err := c.run(ctx, "journalctl", "--user", "-u", unit, "-n", "80", "--no-pager", "--output=json", "--output-fields=PRIORITY,MESSAGE")
		if err != nil {
			return err
		}
		_, err = io.WriteString(out, logs)
		return err
	case "install":
		if err := c.install(ctx, false); err != nil {
			return err
		}
	case "start":
		if err := c.ensure(ctx); err != nil {
			return err
		}
	case "stop", "restart":
		if _, err := c.run(ctx, "systemctl", "--user", action, unit); err != nil {
			return err
		}
	case "status":
	default:
		return fmt.Errorf("未知的服务操作 %q", action)
	}
	s, err := c.show(ctx)
	if err != nil {
		return err
	}
	if action == "restart" {
		if err := c.waitReady(ctx); err != nil {
			return err
		}
		s, err = c.show(ctx)
		if err != nil {
			return err
		}
	}
	s.Ready, _ = c.probe(ctx)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return json.NewEncoder(out).Encode(s)
}

type status struct {
	Unit            string `json:"unit"`
	Active          bool   `json:"active"`
	PID             int    `json:"pid"`
	Enabled         bool   `json:"enabled"`
	Ready           bool   `json:"ready"`
	missing, reload bool
}

func (c controller) show(ctx context.Context) (status, error) {
	s := status{Unit: unit}
	text, err := c.run(ctx, "systemctl", "--user", "show", unit, "--property=LoadState,ActiveState,MainPID,UnitFileState,NeedDaemonReload")
	var loadState string
	for line := range strings.Lines(text) {
		key, v, _ := strings.Cut(strings.TrimSpace(line), "=")
		switch key {
		case "LoadState":
			loadState = v
		case "ActiveState":
			s.Active = v == "active"
		case "MainPID":
			s.PID, _ = strconv.Atoi(v)
		case "UnitFileState":
			s.Enabled = v == "enabled" || v == "enabled-runtime"
		case "NeedDaemonReload":
			s.reload = v == "yes"
		}
	}
	// Some systemctl versions exit nonzero for a unit not yet installed.
	if loadState == "not-found" {
		s.missing = true
		return s, nil
	}
	// Older managers may omit empty properties. installFile still checks
	// the destination itself before looking for a binary or writing a file.
	s.missing = loadState == "" && !s.Active && !s.Enabled
	return s, err
}

func runTool(ctx context.Context, name string, args ...string) (string, error) {
	path := safePath("")
	bin, err := lookup(name, path)
	if err != nil {
		return "", fmt.Errorf("请安装 systemd 并检查 PATH 中的 %s: %w", name, err)
	}
	cmd := exec.CommandContext(ctx, bin, args...)
	// Keep user-bus discovery, without forwarding CLI credentials, editor
	// settings, pager commands or systemd connection overrides.
	cmd.Env = []string{"LC_ALL=C", "SYSTEMD_PAGER=", "PATH=" + path}
	for _, k := range []string{"HOME", "XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_RUNTIME_DIR", "DBUS_SESSION_BUS_ADDRESS"} {
		if v, ok := os.LookupEnv(k); ok {
			cmd.Env = append(cmd.Env, k+"="+v)
		}
	}
	cmd.WaitDelay = 200 * time.Millisecond
	var diag bytes.Buffer
	cmd.Stderr = &diag
	b, err := cmd.Output()
	if ctx.Err() != nil {
		return "", fmt.Errorf("%s --user: %w", name, ctx.Err())
	}
	if err != nil {
		return string(b), fmt.Errorf("%s %s: %w %s；请确认已安装 systemd 并在用户会话中运行，检查 systemctl --user status %s 和 %s",
			name, strings.Join(args, " "), err, strings.TrimSpace(diag.String()), unit, logHint)
	}
	return string(b), nil
}

// Lock the user unit directory, including the check/enable sequence. Separate
// opens contend across both goroutines and CLI processes. Close releases it.
func lockDir(ctx context.Context) (*os.File, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	base, err := os.UserConfigDir()
	if err != nil {
		return nil, err
	}
	if !validPath(base) {
		return nil, errors.New("systemd 用户配置目录必须为绝对路径")
	}
	dir := filepath.Join(base, "systemd", "user")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	f, err := os.Open(dir)
	if err != nil {
		return nil, err
	}
	for {
		if err = ctx.Err(); err != nil {
			break
		}
		err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return f, nil
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) && !errors.Is(err, syscall.EINTR) {
			break
		}
		select {
		case <-ctx.Done():
		case <-time.After(50 * time.Millisecond):
		}
	}
	f.Close()
	return nil, fmt.Errorf("锁定 %s: %w", dir, err)
}

func (c controller) install(ctx context.Context, now bool) error {
	dir, err := lockDir(ctx)
	if err != nil {
		return err
	}
	defer dir.Close()
	if now {
		// Another CLI may have finished startup while we waited for the lock.
		if ready, err := c.checkExisting(ctx); ready || err != nil {
			return err
		}
	}
	s, err := c.show(ctx)
	if err != nil {
		return err
	}
	if s.missing {
		if err := installFile(filepath.Join(dir.Name(), unit)); err != nil {
			return err
		}
	}
	if s.missing || s.reload {
		if _, err := c.run(ctx, "systemctl", "--user", "daemon-reload"); err != nil {
			return err
		}
		s, err = c.show(ctx)
		if err != nil {
			return err
		}
	}
	switch {
	case !s.Enabled && now && !s.Active:
		_, err = c.run(ctx, "systemctl", "--user", "enable", "--now", unit)
	case !s.Enabled:
		_, err = c.run(ctx, "systemctl", "--user", "enable", unit)
	case now && !s.Active:
		_, err = c.run(ctx, "systemctl", "--user", "start", unit)
	}
	if err != nil || !now {
		return err
	}
	return c.waitReady(ctx)
}

func (c controller) waitReady(ctx context.Context) error {
	for ctx.Err() == nil {
		ready, err := c.probe(ctx)
		if ctx.Err() != nil {
			break
		}
		if ready {
			return nil
		}
		if err != nil && !probeTimedOut(err) {
			return err
		}
		select {
		case <-ctx.Done():
		case <-time.After(150 * time.Millisecond):
		}
	}
	return fmt.Errorf("%s 未就绪，请检查 %s: %w", unit, logHint, ctx.Err())
}

// Publish a fully written file without ever replacing a user file or symlink,
// even if it was installed concurrently by something outside our lock.
func installFile(path string) error {
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		return err
	}
	self, _ := os.Executable()
	bin, err := findDaemon(self)
	if err != nil {
		return err
	}
	root := os.Getenv("XDG_DATA_HOME")
	if root == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return err
		}
		root = filepath.Join(home, ".local", "share")
	}
	body, err := unitFile(bin, filepath.Join(root, "baton"))
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".batond-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.WriteString(body)
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if err := os.Link(tmp.Name(), path); !errors.Is(err, os.ErrExist) {
		return err
	}
	return nil
}

func findDaemon(self string) (string, error) {
	if real, err := filepath.EvalSymlinks(self); err == nil && filepath.IsAbs(real) && !worldWritable(filepath.Dir(real)) {
		if bin, err := exec.LookPath(filepath.Join(filepath.Dir(real), "batond")); err == nil {
			return bin, nil
		}
	}
	if bin, err := lookup("batond", safePath("")); err == nil {
		return bin, nil
	}
	return "", errors.New("未找到可执行的 batond，请将它安装到 baton 同目录或 PATH 中的绝对目录")
}

// Search only absolute PATH entries. Never inspect a project via ".".
func lookup(name, path string) (string, error) {
	for _, dir := range filepath.SplitList(path) {
		if bin, err := exec.LookPath(filepath.Join(dir, name)); err == nil {
			return bin, nil
		}
	}
	return "", exec.ErrNotFound
}

func validPath(p string) bool {
	return filepath.IsAbs(p) && utf8.ValidString(p) && strings.IndexFunc(p, unicode.IsControl) < 0
}

func worldWritable(dir string) bool {
	info, err := os.Stat(dir)
	return err == nil && info.Mode().Perm()&0002 != 0
}

func safePath(first string) string {
	var dirs []string
	seen := make(map[string]bool)
	for _, p := range append([]string{first}, filepath.SplitList(os.Getenv("PATH"))...) {
		if !validPath(p) || strings.Contains(p+"/", "/../") {
			continue
		}
		p = filepath.Clean(p)
		if !seen[p] && !worldWritable(p) {
			seen[p] = true
			dirs = append(dirs, p)
		}
	}
	return strings.Join(dirs, ":")
}

func unitFile(bin, root string) (string, error) {
	if !validPath(bin) || !validPath(root) || strings.Contains(filepath.Dir(bin), ":") {
		return "", errors.New("batond 和数据目录需使用安全绝对路径，程序目录不能包含冒号")
	}
	// systemd expands % specifiers even inside quotes. Environment= has no
	// variable substitution. ExecStart's ':' prefix disables it for literal
	// dollar signs, including those in the executable name.
	escape := strings.NewReplacer(`\`, `\\`, `"`, `\"`, "%", "%%", "$", `\x24`)
	quote := func(s string) string { return `"` + escape.Replace(s) + `"` }
	env := quote("PATH=" + safePath(filepath.Dir(bin)))
	if strings.Contains(bin+root, "$") {
		bin = ":" + bin
	}
	return fmt.Sprintf(`[Unit]
Description=Baton local daemon

[Service]
Environment=%s
ExecStart=%s -addr %s -data %s -long-work -local-agent-data %s -session-timeout 20m
Restart=on-failure
RestartSec=3

[Install]
WantedBy=default.target
`, env, quote(bin), addr, quote(filepath.Join(root, "preview")), quote(filepath.Join(root, "projects"))), nil
}
