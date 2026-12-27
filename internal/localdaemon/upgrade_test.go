package localdaemon

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

const (
	upgradeBusy = `{"draining":true,"active":2,"drained":false}`
	upgradeDone = `{"draining":true,"active":0,"drained":true}`
)

// Keep the running executable independent of the pathname being replaced.
// No system commands, /proc access, listeners or outbound connections.
type upgradeHost struct {
	t                                  *testing.T
	u                                  upgrader
	dir, from                          string
	cli, running                       os.FileInfo
	pid, restarts, posts, gets, probes int
	reply                              func(*http.Request) (int, string)
	restart                            func() error
	output                             bytes.Buffer
}

func newUpgradeHost(t *testing.T) *upgradeHost {
	t.Helper()
	h := &upgradeHost{t: t, dir: t.TempDir(), from: t.TempDir(), pid: os.Getpid() + 10}
	for dir, version := range map[string]string{h.dir: "old", h.from: "new"} {
		if err := os.Chmod(dir, 0700); err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{"baton", "batond", "baton-tui"} {
			if err := os.WriteFile(filepath.Join(dir, name), []byte(version+"-"+name), 0755); err != nil {
				t.Fatal(err)
			}
		}
	}
	h.cli = h.installed("baton")
	h.running = h.installed("batond")
	h.u = upgrader{
		controller: controller{
			run:   h.run,
			probe: func(context.Context) (bool, error) { h.probes++; return true, nil },
		},
		client: &http.Client{Transport: h, CheckRedirect: healthClient.CheckRedirect},
		exe: func(pid int) (os.FileInfo, error) {
			switch pid {
			case os.Getpid():
				return h.cli, nil
			case h.pid:
				return h.running, nil
			default:
				return nil, fmt.Errorf("unexpected pid %d", pid)
			}
		},
		rename: os.Rename,
	}
	h.restart = func() error {
		h.pid++
		h.running = h.installed("batond")
		return nil
	}
	return h
}

func (h *upgradeHost) installed(name string) os.FileInfo {
	h.t.Helper()
	info, err := os.Stat(filepath.Join(h.dir, name))
	if err != nil {
		h.t.Fatal(err)
	}
	return info
}

func (h *upgradeHost) checkFiles(dir, version string) {
	h.t.Helper()
	for _, name := range []string{"baton", "batond", "baton-tui"} {
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil || string(data) != version+"-"+name {
			h.t.Fatalf("%s/%s: %q %v", dir, name, data, err)
		}
	}
}

func (h *upgradeHost) run(_ context.Context, name string, args ...string) (string, error) {
	switch name + " " + strings.Join(args, " ") {
	case "systemctl --user show batond.service --property=LoadState,ActiveState,MainPID,UnitFileState,NeedDaemonReload":
		return fmt.Sprintf("LoadState=loaded\nActiveState=active\nMainPID=%d\n", h.pid), nil
	case "systemctl --user restart batond.service":
		h.restarts++
		h.checkFiles(h.dir, "new")
		return "", h.restart()
	default:
		h.t.Fatalf("unexpected command %s %v", name, args)
		return "", errors.New("unexpected command")
	}
}

func (h *upgradeHost) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.String() != "http://127.0.0.1:8787/cli/api/daemon/drain" {
		h.t.Fatalf("unexpected URL %s", r.URL)
	}
	switch r.Method {
	case http.MethodPost:
		h.posts++
	case http.MethodGet:
		h.gets++
	default:
		h.t.Fatalf("unexpected method %s", r.Method)
	}
	if h.posts != 1 || h.restarts != 0 {
		h.t.Fatalf("order: posts=%d restarts=%d", h.posts, h.restarts)
	}
	code, body := http.StatusOK, upgradeDone
	if h.reply != nil {
		code, body = h.reply(r)
	}
	return &http.Response{StatusCode: code, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}, nil
}

func (h *upgradeHost) upgrade(timeout time.Duration) error {
	return h.u.upgrade(h.t.Context(), filepath.Join(h.dir, "baton"), h.from, timeout, &h.output)
}

func TestUpgradeRequiresLocalOperator(t *testing.T) {
	for _, key := range []string{"BATON_RUN_ID", "AO_RUN_ID", "BATON_API", "AO_API"} {
		t.Run(key, func(t *testing.T) {
			for _, name := range []string{"BATON_RUN_ID", "AO_RUN_ID", "BATON_API", "AO_API"} {
				t.Setenv(name, "")
			}
			t.Setenv(key, "override")
			if err := Upgrade(t.Context(), "", time.Second, io.Discard); err == nil || !strings.Contains(err.Error(), "本机") {
				t.Fatalf("%s: %v", key, err)
			}
		})
	}
}

func TestUpgradeLocalRelease(t *testing.T) {
	h := newUpgradeHost(t)
	oldPID := h.pid
	oldDaemon := h.running
	h.reply = func(r *http.Request) (int, string) {
		if h.gets <= 2 {
			h.checkFiles(h.dir, "old")
		}
		if r.Method == http.MethodPost {
			// A second CLI cannot enter, and changes to the source after
			// staging must not change the files we install.
			if err := h.upgrade(time.Second); !errors.Is(err, syscall.EWOULDBLOCK) {
				t.Fatalf("concurrent upgrade: %v", err)
			}
			if err := os.WriteFile(filepath.Join(h.from, "batond"), []byte("changed"), 0755); err != nil {
				t.Fatal(err)
			}
		}
		if h.gets < 2 {
			return 200, upgradeBusy
		}
		return 200, upgradeDone
	}
	if err := h.upgrade(3 * time.Second); err != nil {
		t.Fatal(err)
	}
	if h.restarts != 1 || h.gets != 3 || h.probes != 2 || os.SameFile(oldDaemon, h.running) {
		t.Fatalf("restarts=%d gets=%d probes=%d", h.restarts, h.gets, h.probes)
	}
	var result struct {
		status
		OldPID int    `json:"old_pid"`
		Backup string `json:"backup"`
	}
	if err := json.Unmarshal(h.output.Bytes(), &result); err != nil || result.OldPID != oldPID || result.PID != h.pid || !result.Ready || !result.Active || filepath.Dir(result.Backup) != h.dir {
		t.Fatalf("output: %q %v", h.output.String(), err)
	}
	h.checkFiles(h.dir, "new")
	h.checkFiles(result.Backup, "old")
}

func TestUpgradeRejectsUnsafeInput(t *testing.T) {
	for _, tc := range []string{
		"relative", "traversal", "same", "symlink dir", "shared dir", "shared parent", "shared binary",
		"symlink", "hard link", "missing", "empty", "non-executable", "installed symlink",
		"wrong cli", "wrong daemon", "inactive", "no pid", "unhealthy", "bad timeout",
	} {
		t.Run(tc, func(t *testing.T) {
			h := newUpgradeHost(t)
			src := filepath.Join(h.from, "batond")
			dst := filepath.Join(h.dir, "batond")
			timeout := time.Second
			var err error
			switch tc {
			case "relative":
				h.from = "bin"
			case "traversal":
				h.from += "/../" + filepath.Base(h.from)
			case "same":
				h.from = h.dir
			case "symlink dir":
				link := filepath.Join(t.TempDir(), "release")
				err = os.Symlink(h.from, link)
				h.from = link
			case "shared dir":
				err = os.Chmod(h.from, 0777)
			case "shared parent":
				parent := t.TempDir()
				child := filepath.Join(parent, "bin")
				if err = os.Rename(h.from, child); err == nil {
					h.from = child
					err = os.Chmod(parent, 0777)
				}
			case "shared binary":
				err = os.Chmod(src, 0777)
			case "symlink", "hard link", "missing":
				if err = os.Remove(src); err == nil {
					if tc == "symlink" {
						err = os.Symlink(dst, src)
					}
					if tc == "hard link" {
						err = os.Link(dst, src)
					}
				}
			case "empty":
				err = os.Truncate(src, 0)
			case "non-executable":
				err = os.Chmod(src, 0600)
			case "installed symlink":
				if err = os.Rename(dst, dst+".real"); err == nil {
					err = os.Symlink(dst+".real", dst)
				}
			case "wrong cli":
				h.cli = h.running
			case "wrong daemon":
				h.running = h.cli
			case "no pid":
				h.pid = 0
			case "inactive":
				h.u.run = func(context.Context, string, ...string) (string, error) {
					return fmt.Sprintf("LoadState=loaded\nActiveState=inactive\nMainPID=%d\n", h.pid), nil
				}
			case "unhealthy":
				h.u.probe = func(context.Context) (bool, error) { return false, nil }
			case "bad timeout":
				timeout = 0
			}
			if err != nil {
				t.Fatal(err)
			}
			if err = h.upgrade(timeout); err == nil || h.posts != 0 || h.restarts != 0 {
				t.Fatalf("err=%v posts=%d restarts=%d", err, h.posts, h.restarts)
			}
			h.checkFiles(h.dir, "old")
		})
	}
}

func TestUpgradeStopsWithoutRestart(t *testing.T) {
	for _, tc := range []string{
		"unsupported", "missing active", "contradiction", "resumed", "timeout",
		"changed pid", "resumed after swap", "changed after swap", "rename failure",
	} {
		t.Run(tc, func(t *testing.T) {
			h := newUpgradeHost(t)
			timeout := 2 * time.Second
			if tc == "timeout" {
				timeout = 300 * time.Millisecond
			}
			h.reply = func(r *http.Request) (int, string) {
				if tc == "unsupported" {
					return 404, ""
				}
				if r.Method == http.MethodPost {
					return 200, upgradeDone
				}
				switch tc {
				case "missing active":
					return 200, `{"draining":true,"drained":true}`
				case "contradiction":
					return 200, `{"draining":true,"active":3,"drained":true}`
				case "resumed", "resumed after swap":
					if tc == "resumed" || h.gets == 2 {
						return 200, `{"draining":false,"active":0,"drained":false}`
					}
				case "timeout":
					return 200, upgradeBusy
				case "changed pid", "changed after swap":
					if tc == "changed pid" || h.gets == 2 {
						h.pid++
					}
				}
				return 200, upgradeDone
			}
			if tc == "rename failure" {
				h.u.rename = func(from, to string) error {
					if filepath.Base(from) == "new-batond" {
						return errors.New("rename failed")
					}
					return os.Rename(from, to)
				}
			}
			err := h.upgrade(timeout)
			if err == nil || !strings.Contains(err.Error(), "baton daemon resume") || h.posts != 1 || h.restarts != 0 {
				t.Fatalf("err=%v posts=%d restarts=%d", err, h.posts, h.restarts)
			}
			if tc == "timeout" && !errors.Is(err, context.DeadlineExceeded) {
				t.Fatal(err)
			}
			if !os.SameFile(h.cli, h.installed("baton")) || !os.SameFile(h.running, h.installed("batond")) {
				t.Fatal("old installation changed")
			}
			h.checkFiles(h.dir, "old")
			entries, err := os.ReadDir(h.dir)
			if err != nil || len(entries) != 3 {
				t.Fatalf("leftover staging: %v %v", entries, err)
			}
		})
	}
}

func TestUpgradeCanceledDuringSwap(t *testing.T) {
	h := newUpgradeHost(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	h.u.rename = func(from, to string) error {
		if err := os.Rename(from, to); err != nil {
			return err
		}
		cancel()
		return nil
	}
	err := h.u.upgrade(ctx, filepath.Join(h.dir, "baton"), h.from, time.Second, io.Discard)
	if !errors.Is(err, context.Canceled) || h.restarts != 0 || !strings.Contains(err.Error(), "baton daemon resume") {
		t.Fatalf("cancellation: %v restarts=%d", err, h.restarts)
	}
	h.checkFiles(h.dir, "old")
}

func TestUpgradePreservesExternalChangeDuringRestore(t *testing.T) {
	h := newUpgradeHost(t)
	h.u.rename = func(from, to string) error {
		if filepath.Base(from) == "new-batond" {
			// Simulate a separate installer replacing the TUI while we switch.
			path := filepath.Join(h.dir, "baton-tui")
			if err := os.WriteFile(path+".other", []byte("other"), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.Rename(path+".other", path); err != nil {
				t.Fatal(err)
			}
			return errors.New("rename failed")
		}
		return os.Rename(from, to)
	}
	err := h.upgrade(2 * time.Second)
	backups, e := filepath.Glob(filepath.Join(h.dir, ".baton-backup-*"))
	if err == nil || h.restarts != 0 || e != nil || len(backups) != 1 || !strings.Contains(err.Error(), backups[0]) {
		t.Fatalf("restore: %v backups=%v %v", err, backups, e)
	}
	if !os.SameFile(h.cli, h.installed("baton")) || !os.SameFile(h.running, h.installed("batond")) {
		t.Fatal("failed to restore unaffected files")
	}
	for dir, want := range map[string]string{h.dir: "other", backups[0]: "old-baton-tui"} {
		if data, err := os.ReadFile(filepath.Join(dir, "baton-tui")); err != nil || string(data) != want {
			t.Fatalf("TUI in %s: %q %v", dir, data, err)
		}
	}
}

func TestUpgradeUnconfirmedRestart(t *testing.T) {
	for _, tc := range []string{"rejected", "no effect", "lost reply", "same pid", "wrong exe", "bad health"} {
		t.Run(tc, func(t *testing.T) {
			h := newUpgradeHost(t)
			start := h.restart
			if tc == "bad health" {
				h.u.probe = func(context.Context) (bool, error) {
					if h.restarts > 0 {
						return false, errors.New("bad health")
					}
					return true, nil
				}
			}
			h.restart = func() error {
				if tc == "rejected" {
					return errors.New("restart rejected")
				}
				if tc == "no effect" {
					return nil
				}
				old := h.running
				if err := start(); err != nil {
					return err
				}
				switch tc {
				case "lost reply":
					return errors.New("lost reply")
				case "same pid":
					h.pid--
				case "wrong exe":
					h.running = old
				}
				return nil
			}
			err := h.upgrade(2 * time.Second)
			if err == nil || h.restarts != 1 || h.output.Len() != 0 {
				t.Fatalf("err=%v restarts=%d output=%q", err, h.restarts, h.output.String())
			}
			if tc == "rejected" || tc == "no effect" {
				h.checkFiles(h.dir, "old")
				return
			}
			h.checkFiles(h.dir, "new")
			backups, e := filepath.Glob(filepath.Join(h.dir, ".baton-backup-*"))
			if e != nil || len(backups) != 1 || !strings.Contains(err.Error(), backups[0]) {
				t.Fatalf("backup: %v %v %v", backups, e, err)
			}
			h.checkFiles(backups[0], "old")
		})
	}
}

func TestUpgradeOperatorGroup(t *testing.T) {
	dir := t.TempDir()
	checkMode := func(mode os.FileMode, want bool) {
		t.Helper()
		if err := os.Chmod(dir, mode); err != nil {
			t.Fatal(err)
		}
		info, err := os.Stat(dir)
		if err != nil {
			t.Fatal(err)
		}
		if sharedUpgradePath(info) != want {
			t.Fatalf("mode %o", mode)
		}
	}
	checkMode(0755, false)
	checkMode(0775, false)
	checkMode(0777, true)
}
