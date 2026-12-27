package core

import (
	"database/sql"
	"maps"
	"slices"
	"strings"
)

// Reject unrelated callers before checking Bash or staging an object. The
// session can exit during either operation, so admission is checked again
// under sessionMu at commit.
func (s *Store) scriptPublisher(runID string) (*session, error) {
	s.sessionMu.Lock()
	defer s.sessionMu.Unlock()
	v, err := s.live(runID)
	if err != nil {
		return nil, err
	}
	t := v.turn
	if t.RunID != runID || t.Event.ID != v.tools.token.EventID || t.Script != nil || t.Work != nil {
		return nil, ErrConflict
	}
	if v.tools.token.TaskID == "" {
		if t.Task != nil || t.Event.ChatAgent == "" {
			return nil, ErrConflict
		}
	} else if !v.tools.taskClaimed || t.Task == nil || t.Task.ID != v.tools.token.TaskID ||
		t.Task.RunID != runID || t.Task.Status != "running" {
		return nil, ErrConflict
	}
	return v, nil
}

func (s *Store) putSessionScript(v *session, d Script, doc Document, in ScriptInput) error {
	s.sessionMu.Lock()
	defer s.sessionMu.Unlock()
	err := s.transaction(func(tx *sql.Tx) error {
		current, err := s.live(in.RunID)
		if err != nil {
			return err
		}
		if current != v {
			return ErrConflict
		}
		c, err := s.guard(tx, v.tools.token)
		if err != nil {
			return err
		}
		r, err := get[Run](tx, "run", in.RunID)
		if err != nil {
			return err
		}
		if r.ID != c.Owner || r.ProjectID != c.ID || r.ProjectID != v.tools.token.ProjectID ||
			r.Epoch != c.Epoch || r.Revision != c.Revision ||
			r.State != "running" || r.EventID != v.tools.token.EventID || r.Thread != v.tools.token.Thread ||
			r.TaskID != v.tools.token.TaskID || r.ScriptID != "" {
			return ErrFenced
		}
		if err = checkScriptOwner(tx, r); err != nil {
			return err
		}
		if err = s.installScript(tx, &c, d, doc, in); err != nil {
			return err
		}
		if c.Revision == r.Revision {
			return nil // exact replay
		}
		r.Revision = c.Revision
		// Replacing an attachment can invalidate the answer that started
		// this chat. Roll back if the session could no longer finish.
		if _, err = s.guard(tx, r); err != nil {
			return err
		}
		if v.active.Err() != nil {
			return ErrConflict
		}
		doc.Revision = c.Revision
		return put(tx, "run", r.ID, r)
	})
	if err == nil && doc.Revision != 0 {
		// Submit and provider exit both use the original Tools. Advance its
		// fence only after the database commit, before either can resume.
		v.tools.token.Revision = doc.Revision
		delete(v.tools.docs, doc.Path) // a restored draft must not undo publication
		v.recordScript(doc, *in.Content)
	}
	return err
}

func checkScriptOwner(tx *sql.Tx, r Run) error {
	e, err := get[Entry](tx, "event", r.EventID)
	if err != nil {
		return err
	}
	if e.ID != r.EventID || e.ProjectID != r.ProjectID || e.Thread != r.Thread || e.State != "claimed" ||
		e.LastRun != r.ID || e.TaskID != r.TaskID || e.ScriptID != "" || e.WorkID != "" {
		return ErrFenced
	}
	if r.TaskID == "" {
		if chatChoice(e) == "" {
			return ErrConflict
		}
		return nil
	}
	if e.Type != "task.pick" || e.Source != "runtime" {
		return ErrConflict
	}
	task, err := get[Task](tx, "task", r.TaskID)
	if err != nil {
		return err
	}
	if task.ID != r.TaskID || task.Status != "running" || task.RunID != r.ID ||
		task.LastEvent != e.ID || task.Thread != r.Thread {
		return ErrFenced
	}
	return nil
}

// The CLI collector and earlier Context responses retain the original
// snapshot. Copy on write so updating the live view cannot alter their base.
func (v *session) recordScript(doc Document, body string) {
	v.turn.Project.Revision = doc.Revision
	files := slices.Clone(v.turn.Files)
	i, found := slices.BinarySearchFunc(files, doc.Path, func(d Document, path string) int {
		return strings.Compare(d.Path, path)
	})
	if found {
		files[i] = doc
	} else {
		files = slices.Insert(files, i, doc)
	}
	v.turn.Files = files
	if old, ok := v.turn.Context[doc.Path]; ok {
		v.turn.Context = maps.Clone(v.turn.Context)
		if len(body) <= len(old) {
			v.turn.Context[doc.Path] = body
		} else {
			delete(v.turn.Context, doc.Path)
		}
	}
}
