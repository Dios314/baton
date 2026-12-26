package agent

import (
	"fmt"
	"os"
	"path/filepath"

	"alwayson/internal/core"
)

// Only the child process uses cwd. The caller owns and removes root, which
// always holds the material snapshot, runtime configuration and receipts.
func executionDirs(prefix, workspace string) (root, cwd string, err error) {
	if workspace != "" {
		if !filepath.IsAbs(workspace) || filepath.Clean(workspace) != workspace {
			return "", "", fmt.Errorf("%w: workspace must be an absolute canonical path", core.ErrInvalid)
		}
		resolved, err := filepath.EvalSymlinks(workspace)
		if err != nil {
			return "", "", fmt.Errorf("%w: workspace unavailable", core.ErrUnavailable)
		}
		if resolved != workspace {
			return "", "", fmt.Errorf("%w: workspace must not contain symlinks", core.ErrInvalid)
		}
		info, err := os.Lstat(workspace)
		if err != nil || !info.IsDir() {
			return "", "", fmt.Errorf("%w: workspace must be an existing directory", core.ErrInvalid)
		}
	}
	// TMPDIR itself may be relative. Paths passed to the child must still
	// resolve to the same files after switching its working directory.
	tmp, err := filepath.Abs(os.TempDir())
	if err != nil {
		return "", "", err
	}
	root, err = os.MkdirTemp(tmp, prefix)
	if err != nil {
		return "", "", err
	}
	if workspace == "" {
		return root, root, nil
	}
	return root, workspace, nil
}
