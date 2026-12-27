package core

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

const MaxFile = 2 << 20

type Document struct {
	Path     string `json:"path"`
	SHA      string `json:"sha256"`
	Bytes    int    `json:"bytes"`
	Source   string `json:"source"`
	Revision int64  `json:"revision"`
	Deleted  bool   `json:"deleted,omitempty"`
}

func ValidPath(path string) bool {
	if path == "AGENTS.md" || path == "goal.md" {
		return true
	}
	group, name, ok := strings.Cut(path, "/")
	if !ok || !fs.ValidPath(path) || strings.ContainsAny(path, "\\\x00") || !identifier.MatchString(name) {
		return false
	}
	switch group {
	case "memory", "work", "inputs", "artifacts":
		return true
	}
	return false
}

func (s *Store) object(hash string) string { return filepath.Join(s.dir, ".runtime", "objects", hash) }
func atomicFile(path string, b []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".staged-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(b); err == nil {
		err = f.Sync()
	}
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		return err
	}
	if err = os.Rename(f.Name(), path); err != nil {
		return err
	}
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}

func (s *Store) stage(path, content, source string) (Document, error) {
	if !ValidPath(path) || len(content) > MaxFile || !utf8.ValidString(content) {
		return Document{}, invalid("file name or size: %q", path)
	}
	b := []byte(content)
	doc := Document{Path: path, SHA: digest(b), Bytes: len(b), Source: source}
	return doc, atomicFile(s.object(doc.SHA), b)
}
func (s *Store) install(tx *sql.Tx, d Document, rev int64) error {
	d.Revision = rev
	if err := put(tx, "version", fmt.Sprintf("%d/%s", rev, d.Path), d); err != nil {
		return err
	}
	return put(tx, "doc", d.Path, d)
}
func (s *Store) read(d Document) (string, error) {
	if d.Deleted {
		return "", ErrMissing
	}
	if len(d.SHA) != 64 || !identifier.MatchString(d.SHA) {
		return "", invalid("object id")
	}
	data, err := os.ReadFile(s.object(d.SHA))
	if err != nil {
		return "", err
	}
	if len(data) != d.Bytes || digest(data) != d.SHA {
		return "", invalid("damaged object for %s", d.Path)
	}
	return string(data), nil
}
func (s *Store) Files() ([]Document, error) {
	return list[Document](s.db, "doc", "AND (data->>'deleted') IS NOT 1 ORDER BY id")
}
func (s *Store) File(path string) (Document, string, error) {
	d, err := get[Document](s.db, "doc", path)
	if err != nil {
		return d, "", err
	}
	content, err := s.read(d)
	return d, content, err
}

func (s *Store) Edit(path string, text *string, expected int64) error {
	return s.edit(path, text, expected, false)
}

// EditIfIdle is for uploads that must not invalidate a running agent's revision.
// A claim can start without changing the revision, so check ownership in the same transaction.
func (s *Store) EditIfIdle(path string, text *string, expected int64) error {
	return s.edit(path, text, expected, true)
}

func (s *Store) edit(path string, text *string, expected int64, idle bool) error {
	if !ValidPath(path) {
		return invalid("path")
	}
	doc := Document{Path: path, Deleted: true, Source: "user"}
	if text != nil {
		var err error
		doc, err = s.stage(path, *text, "user")
		if err != nil {
			return err
		}
	} else if !strings.HasPrefix(path, "memory/") || path == "memory/index.md" {
		return invalid("only additional memories can be deleted")
	}
	err := s.transaction(func(tx *sql.Tx) error {
		c, err := control(tx)
		if err != nil {
			return err
		}
		if c.Status == "frozen" {
			return ErrPaused
		}
		if c.Revision != expected || (idle && c.Owner != "") {
			return ErrConflict
		}
		if doc.Deleted {
			d, e := get[Document](tx, "doc", path)
			if e != nil {
				return e
			}
			if d.Deleted {
				return ErrMissing
			}
		}
		c.Revision++
		if err = s.install(tx, doc, c.Revision); err != nil {
			return err
		}
		if err = invalidateQuestions(tx, s.clock()); err != nil {
			return err
		}
		return save(tx, c)
	})
	if err != nil {
		return err
	}
	return s.render()
}

// Materialized files are a view. A user edit must be submitted via Edit, never
// overwritten silently by a later run. The view can be rebuilt after a crash.
func (s *Store) render() error {
	s.renderMu.Lock()
	defer s.renderMu.Unlock()
	if err := s.renderProject(); err != nil {
		return err
	}
	if err := s.renderRuntime(); err != nil {
		return err
	}
	docs, err := list[Document](s.db, "doc", "")
	if err != nil {
		return err
	}
	for _, d := range docs {
		if !ValidPath(d.Path) {
			return invalid("document path")
		}
		path := filepath.Join(s.dir, d.Path)
		if dir := filepath.Dir(path); dir != s.dir {
			if fi, e := os.Lstat(dir); e == nil && !fi.IsDir() {
				return invalid("unsafe view directory")
			}
		}
		old, err := os.ReadFile(path)
		if err == nil {
			if digest(old) == d.SHA {
				continue
			}
			var count int
			if err = s.db.QueryRow("SELECT count(*) FROM records WHERE kind='version' AND data->>'path'=? AND data->>'sha256'=?", d.Path, digest(old)).Scan(&count); err != nil {
				return err
			}
			if count == 0 {
				return fmt.Errorf("%w: untracked changes in %s", ErrConflict, d.Path)
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if d.Deleted {
			if err == nil {
				if e := os.Remove(path); e != nil {
					return e
				}
			}
			continue
		}
		content, e := s.read(d)
		if e != nil {
			return e
		}
		if e = atomicFile(path, []byte(content)); e != nil {
			return e
		}
	}
	return nil
}

// Cold startup reconstructs both views for every project. Avoid fsync and
// rename for identical private regular files. Always repair stale, missing,
// non-private or symlinked metadata with the normal atomic replacement.
func writeMetadata(path string, data []byte) error {
	if fi, err := os.Lstat(path); err == nil && fi.Mode() == 0600 && fi.Size() == int64(len(data)) {
		if existing, err := os.ReadFile(path); err == nil && bytes.Equal(existing, data) {
			return nil
		}
	}
	return atomicFile(path, data)
}

func (s *Store) renderProject() error {
	info, err := s.Info()
	if err != nil {
		return err
	}
	b, err := json.MarshalIndent(info.Project, "", "  ")
	if err != nil {
		return err
	}
	return writeMetadata(filepath.Join(s.dir, "project.json"), b)
}
func (s *Store) renderRuntime() error {
	cfg, err := get[RuntimeConfig](s.db, "runtime", "config")
	if errors.Is(err, ErrMissing) {
		return nil
	}
	if err != nil {
		return err
	}
	dir := filepath.Join(s.dir, ".baton")
	if fi, e := os.Lstat(dir); e == nil && !fi.IsDir() {
		return invalid("unsafe runtime directory")
	}
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	return writeMetadata(filepath.Join(dir, "runtime.json"), data)
}
