package core

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unicode"
	"unicode/utf8"

	"alwayson/internal/logbook"
)

// Keep this singleton outside records: it belongs to this local store, never
// to a project snapshot. A filesystem copy also has a different store inode.
const workspaceSchema = `CREATE TABLE IF NOT EXISTS local_workspace (
	id INTEGER PRIMARY KEY CHECK (id = 1),
	store_dev INTEGER NOT NULL, store_ino INTEGER NOT NULL,
	path TEXT NOT NULL CHECK (path <> ''),
	dev INTEGER NOT NULL, ino INTEGER NOT NULL
)`

type workspaceID struct{ dev, ino int64 }

type workspaceBinding struct {
	path string
	id   workspaceID
}

func directoryID(info os.FileInfo) workspaceID {
	stat := info.Sys().(*syscall.Stat_t)
	return workspaceID{int64(stat.Dev), int64(stat.Ino)}
}

// Older and unbound projects need no migration or write on first use.
func (s *Store) readWorkspace(q reader) (workspaceBinding, error) {
	var exists bool
	err := q.QueryRow(`SELECT EXISTS(SELECT 1 FROM sqlite_schema WHERE name='local_workspace' AND type='table')`).Scan(&exists)
	if err != nil || !exists {
		return workspaceBinding{}, err
	}
	var store workspaceID
	var w workspaceBinding
	err = q.QueryRow(`SELECT store_dev,store_ino,path,dev,ino FROM local_workspace WHERE id=1`).
		Scan(&store.dev, &store.ino, &w.path, &w.id.dev, &w.id.ino)
	if errors.Is(err, sql.ErrNoRows) {
		return workspaceBinding{}, nil
	}
	if err != nil {
		return workspaceBinding{}, err
	}
	info, err := os.Stat(s.dir)
	if err != nil || directoryID(info) != store {
		return workspaceBinding{}, err
	}
	return w, nil
}

// Workspace returns the recorded path even if the target has disappeared.
func (s *Store) Workspace() (string, error) {
	w, err := s.readWorkspace(s.db)
	return w.path, err
}

func validWorkspacePath(path string) bool {
	return filepath.IsAbs(path) && utf8.ValidString(path) && strings.IndexFunc(path, unicode.IsControl) < 0
}

func (s *Store) resolveWorkspace(path string) (workspaceBinding, error) {
	if !validWorkspacePath(path) {
		return workspaceBinding{}, invalid("workspace requires an absolute directory path without control characters")
	}
	path, err := filepath.EvalSymlinks(path)
	if err != nil || !validWorkspacePath(path) || path == filepath.Dir(path) {
		return workspaceBinding{}, invalid("invalid workspace directory")
	}
	managed, err := filepath.EvalSymlinks(s.dir)
	if err != nil {
		return workspaceBinding{}, invalid("cannot resolve project storage")
	}
	if path == managed || strings.HasPrefix(path, managed+string(filepath.Separator)) {
		return workspaceBinding{}, invalid("workspace overlaps project storage")
	}
	info, err := os.Lstat(path)
	if err != nil || !info.IsDir() {
		return workspaceBinding{}, invalid("workspace directory unavailable")
	}
	return workspaceBinding{path, directoryID(info)}, nil
}

// BindWorkspace changes only local state. An empty path forgets the binding
// without accessing the target. Never refresh a replaced inode implicitly.
func (s *Store) BindWorkspace(path string) error {
	return s.transaction(func(tx *sql.Tx) error {
		c, err := control(tx)
		if err != nil {
			return err
		}
		if c.Status == "frozen" {
			return ErrPaused
		}
		if c.Owner != "" {
			return ErrConflict
		}
		var pending bool
		if err = tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM records WHERE kind='event' AND data->>'state'='pending')`).Scan(&pending); err != nil {
			return err
		}
		if pending {
			return ErrConflict
		}
		current, err := s.readWorkspace(tx)
		if err != nil {
			return err
		}
		if path == "" {
			if current.path == "" {
				return nil
			}
			if _, err = tx.Exec("DELETE FROM local_workspace WHERE id=1"); err != nil {
				return err
			}
			return logbook.Append(tx, logbook.Entry{Kind: "workspace", Action: "unbind", Level: "info"})
		}
		next, err := s.resolveWorkspace(path)
		if err != nil {
			return err
		}
		if current == next {
			return nil
		}
		if current.path != "" {
			return ErrConflict
		}
		info, err := os.Stat(s.dir)
		if err != nil {
			return err
		}
		store := directoryID(info)
		if _, err = tx.Exec(workspaceSchema); err != nil {
			return err
		}
		if _, err = tx.Exec(`INSERT OR REPLACE INTO local_workspace(id,store_dev,store_ino,path,dev,ino)
			VALUES(1,?,?,?,?,?)`, store.dev, store.ino, next.path, next.id.dev, next.id.ino); err != nil {
			return err
		}
		return logbook.Append(tx, logbook.Entry{Kind: "workspace", Action: "bind", Level: "info"})
	})
}

func (s *Store) workspaceForRun(run Run) (string, error) {
	var w workspaceBinding
	err := s.transaction(func(tx *sql.Tx) error {
		// A pause may have fenced this claim while the turn was hydrated.
		if _, err := s.guard(tx, run); err != nil {
			return err
		}
		var err error
		w, err = s.readWorkspace(tx)
		return err
	})
	if err != nil || w.path == "" {
		return "", err
	}
	// Compare the canonical path as well as the inode to catch symlink
	// substitutions, including a link back to the original directory.
	now, err := s.resolveWorkspace(w.path)
	if err != nil || now != w {
		// Run and event errors are exported. Do not include the host path.
		return "", fmt.Errorf("%w: bound workspace missing or changed", ErrUnavailable)
	}
	return w.path, nil
}
