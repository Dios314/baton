package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func writeProbeProgram(t *testing.T, name, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte("#!/bin/sh\nset -eu\n"+body+"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	return path
}

func processAlive(pid int) bool {
	if err := syscall.Kill(pid, 0); err != nil {
		return !errors.Is(err, syscall.ESRCH)
	}
	data, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return !errors.Is(err, os.ErrNotExist)
	}
	if i := strings.LastIndex(string(data), ") "); i >= 0 && i+2 < len(data) {
		return data[i+2] != 'Z'
	}
	return true
}

func waitProcessGone(t *testing.T, pid int) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for processAlive(pid) {
		if time.Now().After(deadline) {
			t.Fatalf("process %d still alive", pid)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func readPID(t *testing.T, path string) int {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil || pid <= 0 {
		t.Fatalf("bad pid %q: %v", data, err)
	}
	return pid
}

func TestProbeCommandSuccess(t *testing.T) {
	path := writeProbeProgram(t, "fake-command", `
test -z "${BATON_SECRET-}${ALWAYSON_KEY-}${AO_TOKEN-}"
test -z "$(ls -A)"
test "$1" = "one"
test "$2" = "two words"
test "$(cat)" = "hello-stdin"
echo "raw-stderr-secret" >&2
printf 'ok:%s:%s' "$1" "$2"`)
	t.Setenv("BATON_SECRET", "private-baton")
	t.Setenv("ALWAYSON_KEY", "private-alwayson")
	t.Setenv("AO_TOKEN", "private-ao")
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	out, err := probeCommand(ctx, path, "hello-stdin", "one", "two words")
	if err != nil {
		t.Fatal(err)
	}
	if string(out) != "ok:one:two words" {
		t.Fatalf("unexpected stdout %q", out)
	}
}

func TestProbeCommandNonZeroAndLimit(t *testing.T) {
	t.Run("nonzero", func(t *testing.T) {
		path := writeProbeProgram(t, "fake-fail", `
echo "raw-stdout-secret"
echo "raw-stderr-secret" >&2
exit 7`)
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		out, err := probeCommand(ctx, path, "input")
		if err == nil {
			t.Fatal("expected error")
		}
		if len(out) != 0 {
			t.Fatalf("expected no stdout on failure, got %q", out)
		}
		for _, secret := range []string{"raw-stdout-secret", "raw-stderr-secret"} {
			if strings.Contains(err.Error(), secret) {
				t.Fatalf("error leaked process output: %v", err)
			}
		}
	})
	t.Run("output limit", func(t *testing.T) {
		path := writeProbeProgram(t, "fake-limit", `head -c 4194305 /dev/zero`)
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		out, err := probeCommand(ctx, path, "")
		if !errors.Is(err, errProbeOutputLimit) {
			t.Fatalf("expected output limit error, got %v", err)
		}
		if len(out) != 0 {
			t.Fatalf("expected no stdout on limit, got %d bytes", len(out))
		}
	})
	t.Run("missing binary", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "missing-secret-name")
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		_, err := probeCommand(ctx, path, "")
		if err == nil || strings.Contains(err.Error(), path) {
			t.Fatalf("unexpected error %v", err)
		}
	})
}

func TestProbeCommandTimeoutReclaimsGroup(t *testing.T) {
	path := writeProbeProgram(t, "fake-timeout", `
printf '%s' "$$" > "$1"
printf '%s' "$(pwd)" > "$2"
sleep 30 &
printf '%s' "$!" > "$3"
wait`)
	state := t.TempDir()
	pidFile := filepath.Join(state, "pid")
	dirFile := filepath.Join(state, "dir")
	childFile := filepath.Join(state, "child")
	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	out, err := probeCommand(ctx, path, "", pidFile, dirFile, childFile)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected deadline exceeded, got %v", err)
	}
	if len(out) != 0 {
		t.Fatalf("expected no stdout on timeout, got %q", out)
	}
	pid := readPID(t, pidFile)
	child := readPID(t, childFile)
	workdirBytes, err := os.ReadFile(dirFile)
	if err != nil {
		t.Fatal(err)
	}
	workdir := strings.TrimSpace(string(workdirBytes))
	if workdir == "" {
		t.Fatal("missing temp dir")
	}
	waitProcessGone(t, pid)
	waitProcessGone(t, child)
	if _, err := os.Stat(workdir); !os.IsNotExist(err) {
		t.Fatalf("temp dir not cleaned: %v", err)
	}
}

func TestProbeRPCSession(t *testing.T) {
	path := writeProbeProgram(t, "fake-rpc", `
while IFS= read -r line; do
  case "$line" in
    *'"method":"notify"'*)
      printf '{"jsonrpc":"2.0","method":"event","params":{"n":1}}\n'
      ;;
    *'"method":"ping"'*)
      id=$(printf '%s\n' "$line" | sed -n 's/.*"id":\([0-9][0-9]*\).*/\1/p')
      printf '{"jsonrpc":"2.0","method":"ignored"}\n'
      printf '{"jsonrpc":"2.0","id":%s,"result":{"pong":true,"dir":"%s"}}\n' "$id" "$(pwd)"
      ;;
    *'"method":"fail"'*)
      id=$(printf '%s\n' "$line" | sed -n 's/.*"id":\([0-9][0-9]*\).*/\1/p')
      printf '{"jsonrpc":"2.0","id":%s,"error":{"code":-32001,"message":"server-secret-detail"}}\n' "$id"
      ;;
    *'"method":"garbage"'*)
      printf 'not-json-at-all\n'
      ;;
    *'"method":"bye"'*)
      exit 4
      ;;
  esac
done`)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	var workdir string
	err := probeRPC(ctx, path, nil, func(rpc *probeRPCClient, dir string) error {
		workdir = dir
		info, err := os.Stat(dir)
		if err != nil || !info.IsDir() {
			return fmt.Errorf("bad temp dir: %v", err)
		}
		entries, err := os.ReadDir(dir)
		if err != nil || len(entries) != 0 {
			return fmt.Errorf("temp dir not empty: %v", err)
		}
		if err := rpc.notify("notify", map[string]any{"n": 1}); err != nil {
			return err
		}
		for i := 0; i < 2; i++ {
			res, err := rpc.call("ping", map[string]any{"n": i})
			if err != nil {
				return err
			}
			var payload struct {
				Pong bool   `json:"pong"`
				Dir  string `json:"dir"`
			}
			if err := json.Unmarshal(res, &payload); err != nil || !payload.Pong || payload.Dir != dir {
				return fmt.Errorf("unexpected ping result %s: %v", res, err)
			}
		}
		if _, err := rpc.call("fail", nil); err == nil || strings.Contains(err.Error(), "server-secret-detail") {
			return fmt.Errorf("expected safe rpc error, got %v", err)
		}
		if _, err := rpc.call("garbage", nil); !errors.Is(err, errProbeProtocol) || strings.Contains(err.Error(), "not-json-at-all") {
			return fmt.Errorf("expected safe protocol error, got %v", err)
		}
		if _, err := rpc.call("bye", nil); err == nil || strings.Contains(err.Error(), "not-json-at-all") {
			return fmt.Errorf("expected safe exit error, got %v", err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if workdir == "" {
		t.Fatal("callback did not run")
	}
	if _, err := os.Stat(workdir); !os.IsNotExist(err) {
		t.Fatalf("temp dir not cleaned: %v", err)
	}
}

func TestProbeRPCCallbackErrorAndLimits(t *testing.T) {
	t.Run("callback error", func(t *testing.T) {
		path := writeProbeProgram(t, "fake-rpc-idle", `while IFS= read -r line; do :; done`)
		sentinel := errors.New("stop-callback")
		var workdir string
		err := probeRPC(t.Context(), path, nil, func(rpc *probeRPCClient, dir string) error {
			workdir = dir
			return sentinel
		})
		if !errors.Is(err, sentinel) {
			t.Fatalf("expected callback error, got %v", err)
		}
		if _, err := os.Stat(workdir); !os.IsNotExist(err) {
			t.Fatalf("temp dir not cleaned: %v", err)
		}
	})
	t.Run("notification flood", func(t *testing.T) {
		path := writeProbeProgram(t, "fake-rpc-flood", `
while IFS= read -r line; do
  id=$(printf '%s\n' "$line" | sed -n 's/.*"id":\([0-9][0-9]*\).*/\1/p')
  i=0
  while [ "$i" -lt 1100 ]; do
    printf '{"jsonrpc":"2.0","method":"noise"}\n'
    i=$((i + 1))
  done
  printf '{"jsonrpc":"2.0","id":%s,"result":true}\n' "$id"
done`)
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		err := probeRPC(ctx, path, nil, func(rpc *probeRPCClient, dir string) error {
			_, err := rpc.call("flood", nil)
			if !errors.Is(err, errProbeNotifications) || strings.Contains(err.Error(), "noise") {
				return fmt.Errorf("expected safe notification error, got %v", err)
			}
			return err
		})
		if !errors.Is(err, errProbeNotifications) {
			t.Fatalf("expected notification limit, got %v", err)
		}
	})
	t.Run("output limit", func(t *testing.T) {
		path := writeProbeProgram(t, "fake-rpc-limit", `
while IFS= read -r line; do
  head -c 4194305 /dev/zero
  printf '\n'
done`)
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		err := probeRPC(ctx, path, nil, func(rpc *probeRPCClient, dir string) error {
			_, err := rpc.call("big", nil)
			if !errors.Is(err, errProbeOutputLimit) {
				return fmt.Errorf("expected safe output limit, got %v", err)
			}
			return err
		})
		if !errors.Is(err, errProbeOutputLimit) {
			t.Fatalf("expected output limit, got %v", err)
		}
	})
}

func TestProbeRPCTimeoutReclaimsGroup(t *testing.T) {
	path := writeProbeProgram(t, "fake-rpc-hang", `
printf '%s' "$$" > "$1"
printf '%s' "$(pwd)" > "$2"
sleep 30 &
printf '%s' "$!" > "$3"
while IFS= read -r line; do
  sleep 30
done`)
	state := t.TempDir()
	pidFile := filepath.Join(state, "pid")
	dirFile := filepath.Join(state, "dir")
	childFile := filepath.Join(state, "child")
	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	err := probeRPC(ctx, path, []string{pidFile, dirFile, childFile}, func(rpc *probeRPCClient, dir string) error {
		_, err := rpc.call("hang", nil)
		return err
	})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected deadline exceeded, got %v", err)
	}
	pid := readPID(t, pidFile)
	child := readPID(t, childFile)
	workdirBytes, err := os.ReadFile(dirFile)
	if err != nil {
		t.Fatal(err)
	}
	workdir := strings.TrimSpace(string(workdirBytes))
	if workdir == "" {
		t.Fatal("missing temp dir")
	}
	waitProcessGone(t, pid)
	waitProcessGone(t, child)
	if _, err := os.Stat(workdir); !os.IsNotExist(err) {
		t.Fatalf("temp dir not cleaned: %v", err)
	}
}
