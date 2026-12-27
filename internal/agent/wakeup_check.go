package agent

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"time"

	"alwayson/internal/core"
)

// RunWakeCheck deliberately has no workspace binding, session credentials,
// model fallback, or collection phase. Only bounded stdout leaves the copy.
func (h *Host) RunWakeCheck(ctx context.Context, script core.Script, files []core.Document, read func(core.Document) (string, error)) (string, error) {
	if !h.BashAvailable() {
		return "", core.ErrUnavailable
	}
	if script.Disabled || script.AutoRepair || script.Version < 1 || script.Timeout < 1 ||
		!core.ValidPath(script.Path) || !strings.HasPrefix(script.Path, "artifacts/") || !strings.HasSuffix(script.Path, ".sh") {
		return "", core.ErrInvalid
	}
	ctx, cancel := context.WithTimeout(ctx, time.Duration(min(30, script.Timeout))*time.Second)
	defer cancel()
	dir, err := os.MkdirTemp("", "baton-wake-check-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(dir)
	for _, name := range materialDirs {
		if err = os.Mkdir(filepath.Join(dir, name), 0700); err != nil {
			return "", err
		}
	}
	found := false
	for _, doc := range files {
		if err = ctx.Err(); err != nil {
			return "", err
		}
		if !core.ValidPath(doc.Path) || doc.Deleted {
			return "", core.ErrInvalid
		}
		body, err := read(doc)
		if err != nil {
			return "", err
		}
		if len(body) > core.MaxFile || hash(body) != doc.SHA {
			return "", core.ErrConflict
		}
		if doc.Path == script.Path {
			if doc.SHA != script.SHA {
				return "", core.ErrConflict
			}
			found = true
		}
		if err = os.WriteFile(filepath.Join(dir, doc.Path), []byte(body), 0600); err != nil {
			return "", err
		}
	}
	if !found {
		return "", core.ErrMissing
	}

	cmd := h.bashCommand(ctx, dir, "--", script.Path)
	cmd.Env = sessionVars(append(cmd.Env, "HOME="+dir, "TMPDIR="+dir, "PWD="+dir),
		"ROOT="+dir, "WORKSPACE="+dir, "SCRIPT_ID="+script.ID)
	cmd.Stdin = strings.NewReader("{}\n")
	out := &boundedBuffer{max: core.MaxWakeCheckOutput}
	cmd.Stdout = out
	err = runManaged(cmd)
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if err != nil {
		return "", err
	}
	if out.truncated {
		return "", core.ErrInvalidResult
	}
	return out.buf.String(), nil
}
