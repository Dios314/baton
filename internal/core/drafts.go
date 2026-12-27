package core

import (
	"database/sql"
	"errors"
	"sort"
	"strings"
)

const maxChanges = 32

// Drafts are immutable object references. They do not advance the project,
// invalidate questions, satisfy acceptance or become visible in other turns.
type Recovery struct {
	RunID    string   `json:"run_id"`
	Restored []string `json:"restored,omitempty"`
	Skipped  []string `json:"skipped,omitempty"`
}

func draftPath(path string) bool {
	return ValidPath(path) && strings.Contains(path, "/")
}

func saveDrafts(tx *sql.Tx, run *Run, e *Entry, docs map[string]Document) error {
	for path, d := range docs {
		if !draftPath(path) || d.Source != run.ID || d.Deleted {
			return invalid("invalid draft")
		}
		d.Revision = run.Revision // base revision, not a committed change
		if err := put(tx, "draft", run.ID+"/"+path, d); err != nil {
			return err
		}
		run.Drafts = append(run.Drafts, path)
	}
	sort.Strings(run.Drafts)
	e.DraftRun = run.ID
	return nil
}

func (s *Store) Draft(runID, path string) (Document, string, error) {
	if !identifier.MatchString(runID) || !draftPath(path) {
		return Document{}, "", invalid("invalid draft path")
	}
	d, err := get[Document](s.db, "draft", runID+"/"+path)
	if err != nil {
		return d, "", err
	}
	if d.Source != runID || d.Path != path || d.Deleted || d.Bytes > MaxFile {
		return d, "", invalid("damaged draft")
	}
	text, err := s.read(d)
	return d, text, err
}

// Retry overlays validated changes in the new CLI's private workspace.
// Never replace a user edit or resurrect a deletion after the base revision.
func (t *Tools) restoreDrafts(in *Turn, id string) error {
	prev, err := t.s.Run(id)
	if err != nil {
		return err
	}
	if prev.ID != id || (prev.EventID != t.token.EventID && (prev.TaskID == "" || prev.TaskID != t.token.TaskID)) || prev.ProjectID != t.token.ProjectID ||
		prev.State != "failed" || !prev.External || prev.Revision > t.token.Revision ||
		len(prev.Drafts) == 0 || len(prev.Drafts) > maxChanges {
		return invalid("mismatched draft run")
	}
	recovery := &Recovery{RunID: id}
	files := make(map[string]Document, len(in.Files))
	for _, d := range in.Files {
		files[d.Path] = d
	}
	for _, path := range prev.Drafts {
		d, value, err := t.s.Draft(id, path)
		if err != nil {
			return err
		}
		if d.Revision != prev.Revision {
			return invalid("mismatched draft revision")
		}
		// Files() omits tombstones, so check the current row as well.
		current, err := get[Document](t.s.db, "doc", path)
		if err != nil && !errors.Is(err, ErrMissing) {
			return err
		}
		if current.Revision > prev.Revision {
			recovery.Skipped = append(recovery.Skipped, path)
			continue
		}
		recovery.Restored = append(recovery.Restored, path)
		files[path] = d
		// If no further edits are needed, the successful replacement run
		// must still install the recovered files and own their evidence.
		d.Source = t.token.ID
		t.docs[path] = d
		if old, ok := in.Context[path]; ok {
			if len(value) <= len(old) {
				in.Context[path] = value
			} else {
				delete(in.Context, path) // the complete file is available on disk
			}
		}
	}
	in.Files = in.Files[:0]
	for _, d := range files {
		in.Files = append(in.Files, d)
	}
	sort.Slice(in.Files, func(i, j int) bool { return in.Files[i].Path < in.Files[j].Path })
	t.token.RestoredFrom = id
	in.Recovery = recovery
	return nil
}
