package agent

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
)

const (
	probeOutputLimit    = 4 << 20
	probeMaxNotifyCount = 1024
)

var (
	errProbeFailed        = errors.New("probe failed")
	errProbeOutputLimit   = errors.New("probe output limit exceeded")
	errProbeProtocol      = errors.New("probe protocol error")
	errProbeNotifications = errors.New("probe notification limit exceeded")
)

// probeCommand runs the trusted binary using the given argv with optional stdin, in a clean temp dir with bounded stdout, no stderr, timeout and environment sanitization. Returns stdout only for exit code 0.
func probeCommand(ctx context.Context, path string, input string, args ...string) ([]byte, error) {
	dir, err := os.MkdirTemp("", "baton-probe-")
	if err != nil {
		return nil, errProbeFailed
	}
	defer os.RemoveAll(dir)
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Dir = dir
	cmd.Env = childEnv(dir)
	if input != "" {
		cmd.Stdin = strings.NewReader(input)
	}
	stdout := &boundedBuffer{max: probeOutputLimit}
	cmd.Stdout = stdout
	cmd.Stderr = io.Discard
	// agy prints its help to stderr even on success. Only extract flag
	// descriptions here. Never mix diagnostics into model or quota responses.
	if len(args) == 1 && args[0] == "--help" {
		cmd.Stderr = stdout
	}
	supervise(cmd)
	err = cmd.Run()
	if cmd.Process != nil {
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		return nil, ctxErr
	}
	if err != nil {
		return nil, errProbeFailed
	}
	if stdout.truncated {
		return nil, errProbeOutputLimit
	}
	return bytes.Clone(stdout.buf.Bytes()), nil
}

// probeRPC starts the given process, wraps one object per line as JSON-RPC, matches IDs, ignores notifications. dir is an empty temp dir used as cwd. rpc.call returns result only; rpc.notify sends a notification. Returning from callback closes session.
type probeRPCClient struct {
	mu     sync.Mutex
	ctx    context.Context
	stdin  io.WriteCloser
	lines  *bufio.Reader
	nextID int64
}

type probeRPCEnvelope struct {
	JSONRPC string `json:"jsonrpc"`
	ID      *int64 `json:"id,omitempty"`
	Method  string `json:"method"`
	Params  any    `json:"params"`
}

type probeRPCMessage struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Result  json.RawMessage `json:"result"`
	Error   json.RawMessage `json:"error"`
}

type probeLimitReader struct {
	r         io.Reader
	remaining int64
}

func (l *probeLimitReader) Read(p []byte) (int, error) {
	if l.remaining <= 0 {
		var probe [1]byte
		n, err := l.r.Read(probe[:])
		if n > 0 {
			return 0, errProbeOutputLimit
		}
		if err == nil {
			return 0, errProbeOutputLimit
		}
		return 0, err
	}
	if int64(len(p)) > l.remaining {
		p = p[:l.remaining]
	}
	n, err := l.r.Read(p)
	l.remaining -= int64(n)
	return n, err
}

func probeRPC(ctx context.Context, path string, args []string, do func(rpc *probeRPCClient, dir string) error) error {
	if do == nil {
		return errProbeFailed
	}
	dir, err := os.MkdirTemp("", "baton-probe-")
	if err != nil {
		return errProbeFailed
	}
	defer os.RemoveAll(dir)
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Dir = dir
	cmd.Env = childEnv(dir)
	cmd.Stderr = io.Discard
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return errProbeFailed
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return errProbeFailed
	}
	supervise(cmd)
	if err := cmd.Start(); err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		return errProbeFailed
	}
	defer func() {
		if cmd.Process != nil {
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		}
		_ = stdin.Close()
		_ = stdout.Close()
		_ = cmd.Wait()
	}()
	rpc := &probeRPCClient{
		ctx:   ctx,
		stdin: stdin,
		lines: bufio.NewReaderSize(&probeLimitReader{r: stdout, remaining: probeOutputLimit}, 64<<10),
	}
	return do(rpc, dir)
}

func (rpc *probeRPCClient) safeError(err error) error {
	if err == nil {
		return nil
	}
	if ctxErr := rpc.ctx.Err(); ctxErr != nil {
		return ctxErr
	}
	if errors.Is(err, errProbeOutputLimit) || errors.Is(err, errProbeProtocol) || errors.Is(err, errProbeNotifications) {
		return err
	}
	return errProbeFailed
}

func (rpc *probeRPCClient) writeLine(line []byte) error {
	if err := rpc.ctx.Err(); err != nil {
		return err
	}
	data := append(line, '\n')
	n, err := rpc.stdin.Write(data)
	if err != nil || n != len(data) {
		return rpc.safeError(errProbeFailed)
	}
	return nil
}

func (rpc *probeRPCClient) readLine() ([]byte, error) {
	if err := rpc.ctx.Err(); err != nil {
		return nil, err
	}
	line, err := rpc.lines.ReadBytes('\n')
	if err != nil {
		return nil, rpc.safeError(err)
	}
	return line, nil
}

func (rpc *probeRPCClient) call(method string, params any) (json.RawMessage, error) {
	rpc.mu.Lock()
	defer rpc.mu.Unlock()
	if err := rpc.ctx.Err(); err != nil {
		return nil, err
	}
	rpc.nextID++
	id := rpc.nextID
	line, err := json.Marshal(probeRPCEnvelope{JSONRPC: "2.0", ID: &id, Method: method, Params: params})
	if err != nil {
		return nil, errProbeFailed
	}
	if err := rpc.writeLine(line); err != nil {
		return nil, err
	}
	notifications := 0
	for {
		raw, err := rpc.readLine()
		if err != nil {
			return nil, err
		}
		trimmed := bytes.TrimSpace(raw)
		if len(trimmed) == 0 {
			continue
		}
		if trimmed[0] != '{' {
			return nil, errProbeProtocol
		}
		var msg probeRPCMessage
		if err := json.Unmarshal(trimmed, &msg); err != nil {
			return nil, errProbeProtocol
		}
		// Codex omits the JSON-RPC version on stdio.
		if msg.JSONRPC != "" && msg.JSONRPC != "2.0" {
			return nil, errProbeProtocol
		}
		if len(msg.ID) == 0 {
			notifications++
			if notifications > probeMaxNotifyCount {
				return nil, errProbeNotifications
			}
			continue
		}
		var gotID int64
		if err := json.Unmarshal(msg.ID, &gotID); err != nil || gotID != id {
			return nil, errProbeProtocol
		}
		if len(msg.Error) > 0 && !bytes.Equal(bytes.TrimSpace(msg.Error), []byte("null")) {
			var rpcErr struct {
				Code int `json:"code"`
			}
			if err := json.Unmarshal(msg.Error, &rpcErr); err != nil {
				return nil, errProbeProtocol
			}
			return nil, errProbeFailed
		}
		if len(msg.Result) == 0 {
			return nil, errProbeProtocol
		}
		return json.RawMessage(bytes.Clone(msg.Result)), nil
	}
}

func (rpc *probeRPCClient) notify(method string, params any) error {
	rpc.mu.Lock()
	defer rpc.mu.Unlock()
	if err := rpc.ctx.Err(); err != nil {
		return err
	}
	line, err := json.Marshal(probeRPCEnvelope{JSONRPC: "2.0", Method: method, Params: params})
	if err != nil {
		return errProbeFailed
	}
	if err := rpc.writeLine(line); err != nil {
		return err
	}
	return nil
}
