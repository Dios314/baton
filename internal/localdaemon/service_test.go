package localdaemon

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func isolate(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "config"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(home, "data root"))
	t.Setenv("PATH", home)
	t.Setenv("BATON_SECRET_EXAMPLE", "do-not-copy")
	if err := os.WriteFile(filepath.Join(home, "batond"), nil, 0700); err != nil {
		t.Fatal(err)
	}
	return filepath.Join(home, "config", "systemd", "user", unit)
}

func TestProbeAndReuse(t *testing.T) {
	path := isolate(t)
	const good = `{"ok":true,"mode":"privileged","chat":true,"agent":"codex","extra":42}`
	var redirected atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/cli/api/health":
			io.WriteString(w, good)
		case "/redirect":
			http.Redirect(w, r, "/other", http.StatusFound)
		case "/other":
			redirected.Store(true)
			io.WriteString(w, good)
		case "/bad":
			w.WriteHeader(http.StatusServiceUnavailable)
			io.WriteString(w, good)
		case "/demo":
			io.WriteString(w, strings.Replace(good, "privileged", "demo", 1))
		case "/no-chat":
			io.WriteString(w, strings.Replace(good, `"chat":true`, `"chat":false`, 1))
		case "/no-agent":
			io.WriteString(w, strings.Replace(good, "codex", " ", 1))
		case "/no-ok":
			io.WriteString(w, strings.Replace(good, "true", "false", 1))
		case "/large":
			io.WriteString(w, good+strings.Repeat(" ", 65536))
		default:
			io.WriteString(w, good+"{}")
		}
	}))
	defer srv.Close()
	for _, suffix := range []string{"/cli/api/health", "/redirect", "/bad", "/demo", "/no-chat", "/no-agent", "/no-ok", "/large", "/junk"} {
		c := controller{probe: func(ctx context.Context) (bool, error) {
			return probe(ctx, srv.URL+suffix)
		}}
		err := c.ensure(t.Context())
		if suffix == "/cli/api/health" {
			if err != nil {
				t.Fatal(err)
			}
		} else if err == nil || !strings.Contains(err.Error(), "占用") {
			t.Errorf("%s: %v", suffix, err)
		}
	}
	if redirected.Load() {
		t.Fatal("followed redirect")
	}
	if _, err := os.Stat(filepath.Dir(path)); !os.IsNotExist(err) {
		t.Fatalf("unexpected install: %v", err)
	}
	srv.Close()
	if ready, err := probe(t.Context(), srv.URL); ready || err != nil {
		t.Fatalf("refused connection: %t %v", ready, err)
	}
}

// Simulate the manager in memory. No commands, signals or real units.
type manager struct {
	mu                      sync.Mutex
	calls                   []string
	loaded, enabled, active bool
}

func (m *manager) run(_ context.Context, name string, args ...string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	line := name + " " + strings.Join(args, " ")
	m.calls = append(m.calls, line)
	switch line {
	case "systemctl --user show batond.service --property=LoadState,ActiveState,MainPID,UnitFileState,NeedDaemonReload":
		if !m.loaded {
			return "LoadState=not-found\nActiveState=inactive\n", errors.New("not found")
		}
		active, enabled, pid := "inactive", "disabled", 0
		if m.active {
			active, pid = "active", 456
		}
		if m.enabled {
			enabled = "enabled"
		}
		return fmt.Sprintf("LoadState=loaded\nActiveState=%s\nMainPID=%d\nUnitFileState=%s\n", active, pid, enabled), nil
	case "systemctl --user daemon-reload":
		m.loaded = true
	case "systemctl --user enable batond.service":
		m.enabled = true
	case "systemctl --user enable --now batond.service":
		m.enabled, m.active = true, true
	case "systemctl --user start batond.service", "systemctl --user restart batond.service":
		m.active = true
	case "systemctl --user stop batond.service":
		m.active = false
	case "journalctl --user -u batond.service -n 80 --no-pager --output=json --output-fields=PRIORITY,MESSAGE":
		return "{\"MESSAGE\":\"daemon.stopped\"}\n", nil
	default:
		return "", fmt.Errorf("unexpected command: %s", line)
	}
	return "", nil
}

func (m *manager) probe(context.Context) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.active, nil
}

func (m *manager) changes() []string {
	var changes []string
	for _, call := range m.calls {
		if !strings.HasPrefix(call, "systemctl --user show ") {
			changes = append(changes, call)
		}
	}
	return changes
}

func TestEnsureColdStart(t *testing.T) {
	if budget != 2*time.Minute {
		t.Fatalf("startup budget: %v", budget)
	}
	for _, underLock := range []bool{false, true} {
		t.Run(fmt.Sprintf("underLock=%t", underLock), func(t *testing.T) {
			isolate(t)
			m := &manager{loaded: true, active: true}
			attempts := 0
			c := controller{run: m.run, probe: func(context.Context) (bool, error) {
				attempts++
				if underLock && attempts == 1 {
					// Another terminal starts the daemon before the locked probe.
					return false, nil
				}
				switch attempts {
				case 1, 2:
					return false, fmt.Errorf("awaiting headers: %w", os.ErrDeadlineExceeded)
				case 3:
					return false, fmt.Errorf("awaiting headers: %w", context.DeadlineExceeded)
				default:
					return true, nil
				}
			}}
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			if err := c.ensure(ctx); err != nil {
				t.Fatal(err)
			}
			if attempts != 4 || len(m.calls) != 1 || len(m.changes()) != 0 {
				t.Fatalf("probes=%d calls=%v", attempts, m.calls)
			}
		})
	}
}

func TestEnsureRejectsUnconfirmedListener(t *testing.T) {
	path := isolate(t)
	timeout := fmt.Errorf("awaiting headers: %w", context.DeadlineExceeded)
	mismatch := errors.New("incompatible health response")
	const active = "LoadState=loaded\nActiveState=active\nMainPID=456\n"
	for _, tc := range []struct {
		name, status      string
		showErr, probeErr error
	}{
		{"missing", "LoadState=not-found\n", nil, timeout},
		{"inactive", "LoadState=loaded\nActiveState=inactive\nMainPID=456\n", nil, timeout},
		{"no pid", "LoadState=loaded\nActiveState=active\nMainPID=0\n", nil, timeout},
		{"show failed", active, errors.New("manager unavailable"), timeout},
		{"wrong response", active, nil, mismatch},
	} {
		t.Run(tc.name, func(t *testing.T) {
			probes := 0
			c := controller{
				probe: func(context.Context) (bool, error) {
					probes++
					if probes > 1 {
						t.Fatal("retried unconfirmed listener")
					}
					return false, tc.probeErr
				},
				run: func(_ context.Context, name string, args ...string) (string, error) {
					if tc.probeErr == mismatch || name != "systemctl" || len(args) < 3 || !slices.Equal(args[:3], []string{"--user", "show", unit}) {
						t.Fatalf("unexpected command: %s %v", name, args)
					}
					return tc.status, tc.showErr
				},
			}
			if err := c.ensure(t.Context()); !errors.Is(err, tc.probeErr) {
				t.Fatalf("lost probe error: %v", err)
			}
		})
	}
	if _, err := os.Stat(filepath.Dir(path)); !os.IsNotExist(err) {
		t.Fatalf("unexpected install: %v", err)
	}
}

func TestColdStartHonorsCallerDeadline(t *testing.T) {
	isolate(t)
	m := &manager{loaded: true, active: true}
	c := controller{run: m.run, probe: func(context.Context) (bool, error) {
		return false, fmt.Errorf("awaiting headers: %w", os.ErrDeadlineExceeded)
	}}
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	err := c.ensure(ctx)
	if !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), logHint) || len(m.changes()) != 0 {
		t.Fatalf("deadline: %v calls=%v", err, m.calls)
	}
}

func TestWaitReadyStopsOnCancelOrMismatch(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	c := controller{probe: func(context.Context) (bool, error) {
		if ctx.Err() != nil {
			t.Fatal("probed after cancellation")
		}
		cancel()
		return false, os.ErrDeadlineExceeded
	}}
	for range 2 {
		if err := c.waitReady(ctx); !errors.Is(err, context.Canceled) {
			t.Fatalf("cancel: %v", err)
		}
	}
	m := &manager{loaded: true, active: true}
	mismatch := errors.New("wrong service")
	c.run = m.run
	c.probe = func(context.Context) (bool, error) {
		if len(m.calls) == 0 {
			return false, context.DeadlineExceeded
		}
		return false, mismatch
	}
	if err := c.ensure(t.Context()); !errors.Is(err, mismatch) || len(m.changes()) != 0 {
		t.Fatalf("mismatch: %v calls=%v", err, m.calls)
	}
}

func TestConcurrentEnsure(t *testing.T) {
	path := isolate(t)
	m := new(manager)
	var attempts atomic.Int32
	c := controller{run: m.run, probe: func(ctx context.Context) (bool, error) {
		active, err := m.probe(ctx)
		if active && attempts.Add(1) <= 3 {
			return false, fmt.Errorf("awaiting headers: %w", os.ErrDeadlineExceeded)
		}
		return active, err
	}}
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			if err := c.ensure(ctx); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if got := m.changes(); !slices.Equal(got, []string{"systemctl --user daemon-reload", "systemctl --user enable --now batond.service"}) {
		t.Fatalf("changes: %v", got)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`ExecStart="` + filepath.Join(os.Getenv("HOME"), "batond") + `" -addr 127.0.0.1:8787`,
		`-data "` + filepath.Join(os.Getenv("XDG_DATA_HOME"), "baton", "preview") + `" -long-work`,
		`-local-agent-data "` + filepath.Join(os.Getenv("XDG_DATA_HOME"), "baton", "projects") + `"`,
		"Restart=on-failure", "WantedBy=default.target",
	} {
		if !strings.Contains(string(b), want) {
			t.Errorf("missing %q in %s", want, b)
		}
	}
	if strings.Contains(string(b), "-session-timeout") {
		t.Error("generated unit must inherit the daemon's session timeout")
	}
	if strings.Contains(string(b), "do-not-copy") {
		t.Fatal("credential persisted")
	}
}

func TestCommands(t *testing.T) {
	path := isolate(t)
	m := new(manager)
	c := controller{probe: m.probe, run: m.run}
	check := func(action string, active, enabled bool, pid int) {
		t.Helper()
		var out bytes.Buffer
		if err := c.command(t.Context(), action, &out); err != nil {
			t.Fatal(err)
		}
		var got status
		if err := json.Unmarshal(out.Bytes(), &got); err != nil || got != (status{Unit: unit, Active: active, Enabled: enabled, Ready: active, PID: pid}) {
			t.Fatalf("%s: %s %v", action, out.String(), err)
		}
	}
	check("status", false, false, 0)
	if _, err := os.Stat(filepath.Dir(path)); !os.IsNotExist(err) {
		t.Fatalf("status created directory: %v", err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	const custom = "user-owned"
	if err := os.WriteFile(path, []byte(custom), 0600); err != nil {
		t.Fatal(err)
	}
	check("install", false, true, 0)
	check("install", false, true, 0)
	if data, err := os.ReadFile(path); err != nil || string(data) != custom {
		t.Fatalf("overwrote existing service: %s %v", data, err)
	}
	if err := c.ensure(t.Context()); err != nil {
		t.Fatal(err)
	}
	check("restart", true, true, 456)
	check("stop", false, true, 0)
	check("start", true, true, 456)
	var logs bytes.Buffer
	if err := c.command(t.Context(), "logs", &logs); err != nil || logs.String() != "{\"MESSAGE\":\"daemon.stopped\"}\n" {
		t.Fatalf("logs %q %v", logs.String(), err)
	}
	if err := c.command(t.Context(), "--all", io.Discard); err == nil {
		t.Fatal("unknown action accepted")
	}
	want := []string{
		"systemctl --user daemon-reload",
		"systemctl --user enable batond.service",
		"systemctl --user start batond.service",
		"systemctl --user restart batond.service",
		"systemctl --user stop batond.service",
		"systemctl --user start batond.service",
		"journalctl --user -u batond.service -n 80 --no-pager --output=json --output-fields=PRIORITY,MESSAGE",
	}
	if got := m.changes(); !slices.Equal(got, want) {
		t.Fatalf("changes: %v", got)
	}
}

func TestQuotingAndSafety(t *testing.T) {
	isolate(t)
	t.Setenv("PATH", ".::relative:/bin:/opt/a b:/evil\nExecStart=/other:/bin:/x/../y")
	body, err := unitFile(`/opt/bin %i$HOME"\/batond`, `/my data/%u/${HOME}"\`)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{
		`Environment="PATH=/opt/bin %%i\x24HOME\"\\:/bin:/opt/a b"`,
		`ExecStart=":/opt/bin %%i\x24HOME\"\\/batond"`,
		`"/my data/%%u/\x24{HOME}\"\\/projects"`,
	} {
		if !strings.Contains(body, s) {
			t.Errorf("missing %s in %s", s, body)
		}
	}
	for _, bad := range []string{"relative", "/tmp/\n[Service]", "/a\rb", "/a\x00b"} {
		if _, err := unitFile("/usr/bin/batond", bad); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}

func TestSiblingAndHomeFallback(t *testing.T) {
	path := isolate(t)
	bin := t.TempDir()
	for _, file := range []string{"baton", "batond"} {
		if err := os.WriteFile(filepath.Join(bin, file), nil, 0700); err != nil {
			t.Fatal(err)
		}
	}
	link := filepath.Join(t.TempDir(), "baton")
	if err := os.Symlink(filepath.Join(bin, "baton"), link); err != nil {
		t.Fatal(err)
	}
	if got, err := findDaemon(link); err != nil || got != filepath.Join(bin, "batond") {
		t.Fatalf("sibling: %q %v", got, err)
	}
	t.Setenv("XDG_DATA_HOME", "")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := installFile(path); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(path); err != nil || !strings.Contains(string(b), filepath.Join(os.Getenv("HOME"), ".local/share/baton/projects")) {
		t.Fatalf("fallback: %s %v", b, err)
	}
}

func TestMissingSystemdAndLockDeadline(t *testing.T) {
	isolate(t)
	if _, err := runTool(t.Context(), "systemctl", "--user", "show", unit); err == nil || !strings.Contains(err.Error(), "systemd") {
		t.Fatalf("missing systemd: %v", err)
	}
	f, err := lockDir(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	if _, err := lockDir(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("lock: %v", err)
	}
}

func TestUserLinkAndExternalUnit(t *testing.T) {
	path := isolate(t)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(t.TempDir(), "user.service")
	if err := os.Symlink(target, path); err != nil {
		t.Fatal(err)
	}
	if err := installFile(path); err != nil {
		t.Fatal(err)
	}
	if got, err := os.Readlink(path); err != nil || got != target {
		t.Fatalf("replaced symlink: %q %v", got, err)
	}
	m := &manager{loaded: true, enabled: true, active: true}
	c := controller{run: m.run, probe: func(context.Context) (bool, error) {
		return false, errors.New("wrong service")
	}}
	var out bytes.Buffer
	if err := c.command(t.Context(), "status", &out); err != nil {
		t.Fatal(err)
	}
	if len(m.changes()) != 0 || strings.TrimSpace(out.String()) != `{"unit":"batond.service","active":true,"pid":456,"enabled":true,"ready":false}` {
		t.Fatalf("status: %s %v", out.String(), m.changes())
	}
}

func TestRejectSharedPath(t *testing.T) {
	isolate(t)
	unsafe := t.TempDir()
	if err := os.Chmod(unsafe, 0777); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", unsafe+":.:relative:/bin")
	if got := safePath(""); got != "/bin" {
		t.Fatalf("unsafe PATH: %s", got)
	}
}
