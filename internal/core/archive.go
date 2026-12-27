package core

import (
	"archive/zip"
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"alwayson/internal/logbook"
)

const MaxArchive = 64 << 20

type record struct {
	Kind string          `json:"kind"`
	ID   string          `json:"id"`
	Data json.RawMessage `json:"data"`
}
type snapshot struct {
	Format   int      `json:"format_version"`
	ID       string   `json:"project_id"`
	Revision int64    `json:"revision"`
	Records  []record `json:"records"`
}
type manifestFile struct {
	Path  string `json:"path"`
	Bytes int    `json:"bytes"`
	SHA   string `json:"sha256"`
}
type manifest struct {
	Format   int            `json:"format_version"`
	ID       string         `json:"project_id"`
	Revision int64          `json:"revision"`
	Files    []manifestFile `json:"files"`
}

// Export copies logical rows from a single consistent snapshot. Immutable
// objects can subsequently be streamed without holding a database lock.
func (s *Store) Export() ([]byte, error) {
	var snap snapshot
	var p Project
	size := 0
	err := s.transaction(func(tx *sql.Tx) error {
		c, err := control(tx)
		if err != nil {
			return err
		}
		if c.Owner != "" {
			return fmt.Errorf("%w: wait for active run", ErrConflict)
		}
		p = c.Project
		snap = snapshot{ID: p.ID, Revision: p.Revision, Format: 1}
		// Wakeup lookup rows are derived locally from the rules and receipts.
		rows, err := tx.Query(`SELECT kind,id,data FROM records
			WHERE kind NOT GLOB 'wakeup_*' OR kind='wakeup_receipt' ORDER BY seq`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var r record
			var raw []byte
			if err = rows.Scan(&r.Kind, &r.ID, &raw); err != nil {
				return err
			}
			size += len(raw)
			if size > MaxArchive {
				return invalid("snapshot exceeds limit")
			}
			r.Data = raw
			snap.Records = append(snap.Records, r)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	files := map[string][]byte{}
	files["state/snapshot.json"], err = json.Marshal(snap)
	if err != nil {
		return nil, err
	}
	files["project.json"], err = json.Marshal(p)
	if err != nil {
		return nil, err
	}
	size = len(files["state/snapshot.json"]) + len(files["project.json"])
	for _, r := range snap.Records {
		switch r.Kind {
		case "runtime":
			files[".baton/runtime.json"] = r.Data
			size += len(r.Data)
		case "operation", "message":
			var item struct {
				State string `json:"state"`
			}
			if err = json.Unmarshal(r.Data, &item); err != nil {
				return nil, err
			}
			if item.State == "started" || item.State == "sending" {
				return nil, fmt.Errorf("%w: in-flight operation", ErrConflict)
			}
		case "version", "doc", "draft":
			var d Document
			if err = json.Unmarshal(r.Data, &d); err != nil {
				return nil, err
			}
			if d.Deleted {
				continue
			}
			path := "state/objects/" + d.SHA
			if r.Kind == "doc" {
				path = d.Path
			}
			if _, exists := files[path]; exists {
				continue
			}
			content, err := s.read(d)
			if err != nil {
				return nil, err
			}
			size += len(content)
			if size > MaxArchive {
				return nil, invalid("archive exceeds limit")
			}
			files[path] = []byte(content)
		case "image":
			var img Image
			if err = json.Unmarshal(r.Data, &img); err != nil || r.ID != img.ID || validImageMeta(img) != nil {
				return nil, invalid("image record")
			}
			if _, exists := files[img.Path]; exists {
				return nil, invalid("duplicate image")
			}
			data, err := s.imageBytes(img)
			if err != nil {
				return nil, err
			}
			size += len(data)
			if size > MaxArchive {
				return nil, invalid("archive exceeds limit")
			}
			files[img.Path] = data
		}
	}
	m := manifest{Format: 1, ID: p.ID, Revision: p.Revision}
	names := make([]string, 0, len(files))
	for path := range files {
		names = append(names, path)
	}
	sort.Strings(names)
	for _, name := range names {
		b := files[name]
		m.Files = append(m.Files, manifestFile{name, len(b), digest(b)})
	}
	files["manifest.json"], err = json.Marshal(m)
	if err != nil {
		return nil, err
	}
	if size+len(files["manifest.json"]) > MaxArchive || len(names) > 9999 {
		return nil, invalid("archive exceeds limit")
	}
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	for _, name := range append(names, "manifest.json") {
		f, err := z.Create(name)
		if err != nil {
			return nil, err
		}
		if _, err = f.Write(files[name]); err != nil {
			return nil, err
		}
	}
	if err = z.Close(); err != nil {
		return nil, err
	}
	if buf.Len() > MaxArchive {
		return nil, invalid("archive exceeds limit")
	}
	return buf.Bytes(), nil
}

func unpack(b []byte) (map[string][]byte, snapshot, error) {
	var snap snapshot
	bad := invalid("damaged or unsupported archive")
	if len(b) > MaxArchive {
		return nil, snap, bad
	}
	z, e := zip.NewReader(bytes.NewReader(b), int64(len(b)))
	if e != nil || len(z.File) > 10000 {
		return nil, snap, bad
	}
	files := map[string][]byte{}
	left := int64(MaxArchive)
	for _, f := range z.File {
		path := f.Name
		if !fs.ValidPath(path) || strings.Contains(path, "\\") || !f.Mode().IsRegular() || f.UncompressedSize64 > uint64(left) {
			return nil, snap, bad
		}
		if _, exists := files[path]; exists {
			return nil, snap, bad
		}
		r, err := f.Open()
		if err != nil {
			return nil, snap, bad
		}
		data, err := io.ReadAll(io.LimitReader(r, left+1))
		r.Close()
		left -= int64(len(data))
		if err != nil || left < 0 {
			return nil, snap, bad
		}
		files[path] = data
	}
	var m manifest
	if json.Unmarshal(files["manifest.json"], &m) != nil || m.Format != 1 || !identifier.MatchString(m.ID) || len(m.Files) != len(files)-1 {
		return nil, snap, bad
	}
	seen := map[string]bool{"manifest.json": true}
	for _, f := range m.Files {
		data, ok := files[f.Path]
		if !ok || seen[f.Path] || len(data) != f.Bytes || digest(data) != f.SHA {
			return nil, snap, bad
		}
		seen[f.Path] = true
	}
	if json.Unmarshal(files["state/snapshot.json"], &snap) != nil || snap.Format != 1 || snap.ID != m.ID || snap.Revision != m.Revision {
		return nil, snap, bad
	}
	return files, snap, nil
}

// Import never opens a database supplied by a peer. Restore into a temporary
// directory, validate references, and publish only a complete frozen project.
func Import(root string, b []byte) (*Store, error) {
	files, snap, err := unpack(b)
	if err != nil {
		return nil, err
	}
	dest := filepath.Join(root, snap.ID)
	if _, err = os.Lstat(dest); err == nil {
		return nil, ErrConflict
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	dir, err := os.MkdirTemp(root, ".import-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	s, err := openStore(dir)
	if err != nil {
		return nil, err
	}
	imageFiles := map[string]bool{}
	err = s.transaction(func(tx *sql.Tx) error {
		_, hasRuntimeView := files[".baton/runtime.json"]
		events := make(map[string]Entry)
		rules := make(map[string]Wakeup)
		receipts := make(map[string]WakeupReceipt)
		var signalOrigins []string
		for _, r := range snap.Records {
			switch r.Kind {
			case "question", "timer", "meta", "message", "operation", "run", "work", "task":
			case "signal":
				var signal Signal
				if decodeRecord(r.Data, &signal) != nil || signal.ID != r.ID || !validSignalRecord(signal) {
					return invalid("signal record")
				}
				if signal.OriginEventID != "" {
					signalOrigins = append(signalOrigins, signal.OriginEventID)
				}
			case "event":
				var e Entry
				if decodeRecord(r.Data, &e) != nil || e.ID != r.ID || !identifier.MatchString(e.ID) || e.ProjectID != snap.ID {
					return invalid("event record")
				}
				events[r.ID] = e
			case "wakeup":
				var w Wakeup
				if decodeRecord(r.Data, &w) != nil || w.Key != r.ID || !identifier.MatchString(w.Key) {
					return invalid("wakeup record")
				}
				rules[r.ID] = w
			case "wakeup_receipt":
				var receipt WakeupReceipt
				if decodeRecord(r.Data, &receipt) != nil || receipt.ID != r.ID || !identifier.MatchString(receipt.ID) {
					return invalid("wakeup receipt record")
				}
				receipts[r.ID] = receipt
			case "runtime":
				hasRuntimeView = false
				var cfg RuntimeConfig
				if r.ID != "config" || decodeRuntimeValue(r.Data, &cfg) != nil || cfg.validate() != nil {
					return invalid("invalid runtime configuration")
				}
				// Encoding the snapshot may compact JSON or escape characters.
				var view RuntimeConfig
				if decodeRuntimeValue(files[".baton/runtime.json"], &view) != nil || fingerprint(cfg) != fingerprint(view) {
					return invalid("runtime view mismatch")
				}
			case "script", "script_version":
				var d Script
				if json.Unmarshal(r.Data, &d) != nil || !d.valid() || r.Kind == "script" && d.ID != r.ID || r.Kind == "script_version" && versionKey(d) != r.ID {
					return invalid("script record")
				}
			case "version", "doc", "draft":
				var d Document
				if json.Unmarshal(r.Data, &d) != nil || !ValidPath(d.Path) || d.Revision > snap.Revision || d.Revision < 1 || r.Kind == "doc" && r.ID != d.Path {
					return invalid("file record")
				}
				if r.Kind == "draft" && (!draftPath(d.Path) || d.Deleted || !identifier.MatchString(d.Source) || r.ID != d.Source+"/"+d.Path) {
					return invalid("draft record")
				}
				if !d.Deleted {
					data, ok := files["state/objects/"+d.SHA]
					if !ok || !utf8.Valid(data) || len(data) > MaxFile || digest(data) != d.SHA || len(data) != d.Bytes {
						return invalid("object mismatch")
					}
					if r.Kind == "doc" {
						if view, ok := files[d.Path]; !ok || !bytes.Equal(data, view) {
							return invalid("view mismatch")
						}
					}
					if err := atomicFile(s.object(d.SHA), data); err != nil {
						return err
					}
				}
			case "image":
				var img Image
				if json.Unmarshal(r.Data, &img) != nil || r.ID != img.ID || validImageMeta(img) != nil {
					return invalid("image record")
				}
				data, ok := files[img.Path]
				if !ok || len(data) != img.Bytes || len(data) > MaxImageBytes || digest(data) != img.ID {
					return invalid("image mismatch")
				}
				checked, e := inspectImage(img.Name, data)
				if e != nil || checked != img {
					return invalid("image mismatch")
				}
				if e = atomicFile(s.object(img.ID), data); e != nil {
					return e
				}
				imageFiles[img.Path] = true
			default:
				return invalid("unknown record kind")
			}
			if _, e := tx.Exec("INSERT INTO records(kind,id,data) VALUES(?,?,?)", r.Kind, r.ID, string(r.Data)); e != nil {
				return invalid("duplicate or invalid record")
			}
		}
		if hasRuntimeView {
			return invalid("unexpected runtime view")
		}
		for path := range files {
			if strings.HasPrefix(path, "images/") && !imageFiles[path] {
				return invalid("unexpected image file")
			}
		}
		if err := validateTasks(tx); err != nil {
			return invalid("task graph")
		}
		if err := validateTaskLinks(tx); err != nil {
			return invalid("task links")
		}
		for _, ev := range events {
			if ev.TaskID != "" {
				if ev.Type != "task.pick" || ev.Source != "runtime" || (ev.State != "consumed" && ev.State != "suppressed") {
					return invalid("task event")
				}
				if _, err := get[Task](tx, "task", ev.TaskID); err != nil {
					return invalid("missing task")
				}
			} else if ev.Type == "task.pick" {
				return invalid("unbound task event")
			}
			if len(ev.Images) == 0 {
				continue
			}
			if ev.Source != "chat" || ev.Type != "user.message" {
				return invalid("event image")
			}
			if err := checkEventImages(tx, ev.Images); err != nil {
				return invalid("event image mismatch")
			}
		}
		c, err := control(tx)
		if err != nil {
			return invalid("missing control record")
		}
		scripts, err := list[Script](tx, "script", "")
		if err != nil {
			return err
		}
		for _, d := range scripts {
			v, err := get[Script](tx, "script_version", versionKey(d))
			if errors.Is(err, ErrMissing) {
				if err = put(tx, "script_version", versionKey(d), d); err != nil {
					return err
				}
			} else if err != nil || v != d {
				return invalid("script version mismatch")
			}
		}
		for _, origin := range signalOrigins {
			if _, ok := events[origin]; !ok {
				return invalid("missing signal origin")
			}
		}
		if err = validateWakeupArchive(tx, snap.ID, events, rules, receipts); err != nil {
			return err
		}
		var dangling bool
		if err = tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM records s WHERE s.kind='script_version'
			AND s.data->>'sha256' IS NOT NULL AND NOT EXISTS (SELECT 1 FROM records v WHERE v.kind='version'
			AND v.data->>'path'=s.data->>'path' AND v.data->>'sha256'=s.data->>'sha256'))`).Scan(&dangling); err != nil || dangling {
			return invalid("missing script material")
		}
		var p Project
		if json.Unmarshal(files["project.json"], &p) != nil || fingerprint(c.Project) != fingerprint(p) || c.Format != 1 || c.ID != snap.ID || c.Revision != snap.Revision || c.Owner != "" || c.Mode != "privileged" {
			return invalid("project mismatch")
		}
		if _, err = time.LoadLocation(c.Timezone); err != nil {
			return invalid("timezone")
		}
		for _, name := range c.ReadOrder {
			d, e := get[Document](tx, "doc", name)
			if e != nil || d.Deleted {
				return invalid("missing required file")
			}
		}
		qs, err := list[Question](tx, "question", "AND data->>'state'='open'")
		if err != nil {
			return invalid("question")
		}
		for _, q := range qs {
			ok, e := q.validRefs(tx)
			if e != nil || !ok || q.Request.Validate() != nil {
				return invalid("question references")
			}
		}
		c.Status = "frozen"
		c.Epoch++
		c.Until = 0
		if err = save(tx, c); err != nil {
			return err
		}
		if err = logbook.Append(tx, logbook.Entry{Kind: "project", Action: "import", Level: "info", State: c.Status, Revision: c.Revision}); err != nil {
			return err
		}
		return seedEventLogs(tx)
	})
	closeErr := s.Close()
	if err != nil {
		return nil, err
	}
	if closeErr != nil {
		return nil, closeErr
	}
	if err = os.Rename(dir, dest); err != nil {
		return nil, err
	}
	return openProject(dest, true)
}
