package core

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

// ScriptHost is deliberately separate from Agent. Offline demo hosts must
// never interpret executable content, even when importing a project.
type ScriptHost interface {
	AgentHost
	BashAvailable() bool
	CheckBash(context.Context, string) error
}

type ScriptSpec struct {
	Path       string `json:"path,omitempty"`
	Goal       string `json:"goal,omitempty"`
	Timeout    int    `json:"timeout_seconds,omitempty"`
	AutoRepair bool   `json:"auto_repair,omitempty"`
	RetrySafe  bool   `json:"retry_safe,omitempty"`
}
type ScriptInput struct {
	ScriptSpec
	RunID    string  `json:"run_id,omitempty"`
	Content  *string `json:"content,omitempty"`
	Expected int64   `json:"expected_version,omitempty"`
}
type Script struct {
	ScriptSpec
	ID       string `json:"script_id"`
	Version  int64  `json:"version"`
	SHA      string `json:"sha256,omitempty"`
	Disabled bool   `json:"disabled,omitempty"`
}
type ScriptTurn struct {
	Script
	Phase   string   `json:"phase"`
	Failure *Run     `json:"failure,omitempty"`
	Answer  *Receipt `json:"answer,omitempty"`
}

type ShellResult struct {
	ExitCode  *int   `json:"exit_code,omitempty"`
	Stdout    string `json:"stdout,omitempty"`
	Stderr    string `json:"stderr,omitempty"`
	Truncated bool   `json:"truncated,omitempty"`
}

const (
	BuildScript   = "build"
	RepairScript  = "repair"
	ExecuteScript = "execute"
)

var ErrScriptExit = errors.New("bash exited unsuccessfully")

func (d Script) validSpec() bool {
	return identifier.MatchString(d.ID) && ValidPath(d.Path) && strings.HasPrefix(d.Path, "artifacts/") &&
		strings.HasSuffix(d.Path, ".sh") && d.Timeout >= 1 && d.Timeout <= 86400 && d.Version > 0 &&
		len(d.Goal) <= 16000
}
func (d Script) valid() bool {
	return d.validSpec() && (len(d.SHA) == 64 || d.SHA == "" && strings.TrimSpace(d.Goal) != "")
}
func (s *Store) Script(id string) (Script, error) { return get[Script](s.db, "script", id) }
func (s *Store) Scripts() ([]Script, error)       { return list[Script](s.db, "script", "ORDER BY id") }

func versionKey(d Script) string { return fmt.Sprintf("%s/%d", d.ID, d.Version) }
func publish(tx *sql.Tx, d Script, now time.Time) error {
	// Reconfiguring or disabling an entry supersedes open questions from its
	// previous developer. Never route that answer into a different definition.
	waiting, err := list[Entry](tx, "event", "AND data->>'script_id'=? AND data->>'state'='waiting_human'", d.ID)
	if err != nil {
		return err
	}
	for _, e := range waiting {
		q, err := get[Question](tx, "question", e.ScriptQuestion)
		if err != nil {
			return err
		}
		q.State, q.Reason = "superseded", "script definition changed"
		if err = saveQuestion(tx, q, now); err != nil {
			return err
		}
	}
	if err := put(tx, "script_version", versionKey(d), d); err != nil {
		return err
	}
	return put(tx, "script", d.ID, d)
}
func (s *Store) ScriptVersions(id string) ([]Script, error) {
	if _, err := s.Script(id); err != nil {
		return nil, err
	}
	return list[Script](s.db, "script_version", "AND data->>'script_id'=? ORDER BY seq DESC", id)
}
func (s *Store) ScriptSource(id string, version int64) (Script, string, error) {
	if !identifier.MatchString(id) || version <= 0 {
		return Script{}, "", ErrInvalid
	}
	d, err := get[Script](s.db, "script_version", versionKey(Script{ID: id, Version: version}))
	if err != nil || d.SHA == "" {
		return d, "", err
	}
	// Files are already kept immutably by version. Do not copy file bodies
	// into the script registry or read a newer, unapproved project file.
	docs, err := list[Document](s.db, "version", "AND data->>'path'=? AND data->>'sha256'=? LIMIT 1", d.Path, d.SHA)
	if err != nil {
		return d, "", err
	}
	if len(docs) == 0 {
		return d, "", ErrMissing
	}
	body, err := s.read(docs[0])
	return d, body, err
}
func activeScript(q reader, id string) (Script, error) {
	d, err := get[Script](q, "script", id)
	if err != nil {
		return d, err
	}
	if d.Disabled || !d.valid() || d.ID != id {
		return d, fmt.Errorf("%w: script unavailable", ErrConflict)
	}
	return d, nil
}

// PutScript publishes an explicitly supplied file, adopts a project file, or
// records a goal for lazy development. Never perform a shell call under a DB lock.
func (s *Store) PutScript(ctx context.Context, h ScriptHost, id string, in ScriptInput) (Script, error) {
	d := Script{ScriptSpec: in.ScriptSpec, ID: id, Version: in.Expected + 1}
	if d.Path == "" {
		d.Path = "artifacts/" + id + ".sh"
	}
	if d.Timeout == 0 {
		d.Timeout = 1800
	}
	d.Goal = strings.TrimSpace(d.Goal)
	if !d.validSpec() {
		return Script{}, invalid("script id, artifacts/*.sh, goal or content, timeout_seconds 1-86400")
	}
	source := "user"
	var publisher *session
	if in.RunID != "" {
		if in.Content == nil || d.AutoRepair {
			return Script{}, invalid("session publication requires content and auto_repair disabled")
		}
		var err error
		publisher, err = s.scriptPublisher(in.RunID)
		if err != nil {
			return Script{}, err
		}
		source = in.RunID
	}
	var doc Document
	if in.Content != nil || d.Goal == "" {
		var body string
		var err error
		if in.Content != nil {
			body = *in.Content
			in.Content = &body // retain the exact bytes checked for the live session
		} else {
			doc, body, err = s.File(d.Path)
			if err != nil {
				return Script{}, err
			}
		}
		if len(body) > MaxFile || strings.TrimSpace(body) == "" || strings.IndexByte(body, 0) >= 0 {
			return Script{}, invalid("empty, binary or oversized script")
		}
		if err = h.CheckBash(ctx, body); err != nil {
			return Script{}, fmt.Errorf("%w: %v", ErrInvalid, err)
		}
		if in.Content != nil {
			doc, err = s.stage(d.Path, body, source)
			if err != nil {
				return Script{}, err
			}
		}
		d.SHA = doc.SHA
	}
	var err error
	if publisher != nil {
		err = s.putSessionScript(publisher, d, doc, in)
	} else {
		err = s.transaction(func(tx *sql.Tx) error {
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
			return s.installScript(tx, &c, d, doc, in)
		})
	}
	if err == nil {
		err = s.render()
	}
	return d, err
}

func (s *Store) installScript(tx *sql.Tx, c *Control, d Script, doc Document, in ScriptInput) error {
	prev, err := get[Script](tx, "script", d.ID)
	if err != nil && !errors.Is(err, ErrMissing) {
		return err
	}
	if in.RunID != "" && prev == d {
		// A retry must still point at the published bytes. A later edit to
		// the material cannot be silently promoted by a stale request.
		return checkScriptDocument(tx, d)
	}
	if prev.Version != in.Expected {
		return ErrConflict
	}
	var duplicate bool
	err = tx.QueryRow("SELECT EXISTS(SELECT 1 FROM records WHERE kind='script' AND id<>? AND data->>'path'=? AND data->>'disabled' IS NULL)", d.ID, d.Path).Scan(&duplicate)
	if err != nil {
		return err
	}
	if duplicate {
		return fmt.Errorf("%w: script path already registered", ErrConflict)
	}
	c.Revision++
	if in.Content != nil {
		if err = s.install(tx, doc, c.Revision); err != nil {
			return err
		}
		if err = invalidateQuestions(tx, s.clock()); err != nil {
			return err
		}
	} else if d.SHA != "" {
		if err = checkScriptDocument(tx, d); err != nil {
			return err
		}
	}
	if err = publish(tx, d, s.clock()); err != nil {
		return err
	}
	return save(tx, *c)
}

func checkScriptDocument(tx *sql.Tx, d Script) error {
	current, err := get[Document](tx, "doc", d.Path)
	if err != nil {
		return err
	}
	if current.Deleted || current.SHA != d.SHA {
		return ErrConflict
	}
	return nil
}

func (s *Store) DisableScript(id string, version int64) (Script, error) {
	var d Script
	err := s.transaction(func(tx *sql.Tx) error {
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
		d, err = get[Script](tx, "script", id)
		if err != nil {
			return err
		}
		if d.Disabled && d.Version == version+1 {
			return nil
		}
		if d.Version != version || d.Disabled {
			return ErrConflict
		}
		timers, err := list[Timer](tx, "timer", "AND data->>'script_id'=? AND data->>'state'='armed'", id)
		if err != nil {
			return err
		}
		for _, timer := range timers {
			if err = cancelTimer(tx, timer.ID, timer.Version); err != nil {
				return err
			}
		}
		d.Disabled = true
		d.Version++
		c.Revision++
		if err = publish(tx, d, s.clock()); err != nil {
			return err
		}
		return save(tx, c)
	})
	if err == nil {
		err = s.render()
	}
	return d, err
}

// A single durable event drives the whole sequence. Changes to an ordinary
// project file never silently promote a new executable.
func planScript(tx *sql.Tx, e Entry, run *Run) error {
	d, err := activeScript(tx, e.ScriptID)
	if err != nil {
		return err
	}
	if expected, ok := e.Payload["wait_script_sha256"]; ok && e.Type == "script.run" && e.Source == "runtime" && (expected != d.SHA || fmt.Sprint(e.Payload["wait_script_version"]) != fmt.Sprint(d.Version) || d.AutoRepair || d.SHA == "") {
		return invalid("waiting script was replaced")
	}
	if d.SHA != "" {
		if err := checkScriptDocument(tx, d); errors.Is(err, ErrConflict) {
			return fmt.Errorf("%w: script changed, publish it before running", ErrConflict)
		} else if err != nil {
			return err
		}
	}
	run.ScriptID, run.ScriptVersion, run.ScriptSHA = d.ID, d.Version, d.SHA
	switch {
	case e.RepairRun != "":
		prior, err := get[Run](tx, "run", e.RepairRun)
		if err != nil {
			return err
		}
		if prior.EventID != e.ID || prior.ScriptID != d.ID || prior.ScriptVersion != d.Version || prior.ScriptSHA != d.SHA || prior.Phase != ExecuteScript || prior.State != "failed" {
			return ErrConflict
		}
		run.Phase = RepairScript
	case d.SHA == "":
		run.Phase = BuildScript
	default:
		run.Phase = ExecuteScript
		run.Agent, run.Model, run.Effort = "bash", "bash", ""
		run.UsageReported = true
	}
	return nil
}

func (s *Store) scriptTurn(e Entry, r Run) (*ScriptTurn, error) {
	d, err := activeScript(s.db, e.ScriptID)
	if err != nil {
		return nil, err
	}
	if r.ScriptVersion != d.Version {
		return nil, ErrConflict
	}
	turn := &ScriptTurn{Script: d, Phase: r.Phase}
	if e.RepairRun != "" {
		prior, err := s.Run(e.RepairRun)
		if err != nil {
			return nil, err
		}
		turn.Failure = &prior
	}
	if e.ScriptQuestion != "" {
		q, err := get[Question](s.db, "question", e.ScriptQuestion)
		if err != nil {
			return nil, err
		}
		if q.ScriptEvent != e.ID || q.State != "answered" {
			return nil, ErrConflict
		}
		turn.Answer = q.Reply
	}
	return turn, nil
}

func finishScript(tx *sql.Tx, run *Run, docs map[string]Document, e *Entry, q Question, now time.Time) error {
	d, err := activeScript(tx, e.ScriptID)
	if err != nil {
		return err
	}
	if d.Version != run.ScriptVersion {
		return ErrConflict
	}
	if run.Phase == ExecuteScript {
		if _, ok := docs[d.Path]; ok {
			return invalid("scripts cannot replace themselves")
		}
		return nil
	}
	if q.ID != "" {
		for path := range docs {
			if path != q.Request.Resume.Work {
				return invalid("script questions may only save the resume document")
			}
		}
		if q.State != "open" || q.WorkID != "" || q.ScriptEvent != "" {
			return ErrConflict
		}
		q.ScriptEvent = e.ID
		q.ScriptVersion = d.Version
		e.ScriptQuestion = q.ID
		e.State = "waiting_human"
		return saveQuestion(tx, q, now)
	}
	doc, ok := docs[d.Path]
	if !ok || doc.SHA == d.SHA {
		return invalid("agent must change the requested script")
	}
	d.Version++
	d.SHA = doc.SHA
	run.ScriptSHA, run.ScriptVersion = d.SHA, d.Version
	if err = publish(tx, d, now); err != nil {
		return err
	}
	e.ScriptQuestion = ""
	e.State = "pending"
	e.Ready = 0
	if run.Phase == RepairScript {
		e.Repaired = true
		e.RepairRun = ""
		if !d.RetrySafe {
			e.State = "failed"
			e.Error = "script repaired; verify effects before manually retrying"
		}
	}
	return nil
}

// Only a known non-zero exit can hand off to repair. Timeout, interruption
// and ambiguous post-execution errors require a deliberate human retry.
func scheduleRepair(tx *sql.Tx, e Entry, run Run, now time.Time) (bool, error) {
	if isVerificationEvent(e) || run.Phase != ExecuteScript || e.Repaired || run.ExitCode == nil || *run.ExitCode <= 0 {
		return false, nil
	}
	d, err := activeScript(tx, e.ScriptID)
	if err != nil || !d.AutoRepair || d.Version != run.ScriptVersion {
		return false, err
	}
	e.RepairRun = run.ID
	e.State = "pending"
	e.Ready = now.UnixMilli()
	return true, put(tx, "event", e.ID, e)
}
