package core

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"sync"
	"time"

	"alwayson/internal/logbook"
)

const Lease = 2 * time.Minute

type Run struct {
	TaskReceipt   *Task           `json:"task_receipt,omitempty"`
	TaskID        string          `json:"task_id,omitempty"`
	Runtime       *RuntimeReceipt `json:"runtime,omitempty"`
	plan          *SessionPlan
	ActionHash    string `json:"action_hash,omitempty"`
	QuestionID    string `json:"question_id,omitempty"`
	ScriptID      string `json:"script_id,omitempty"`
	ScriptVersion int64  `json:"script_version,omitempty"`
	ScriptSHA     string `json:"script_sha256,omitempty"`
	Phase         string `json:"phase,omitempty"`
	ShellResult
	ID            string     `json:"run_id"`
	ProjectID     string     `json:"project_id"`
	Thread        string     `json:"thread_id"`
	EventID       string     `json:"event_id"`
	Model         string     `json:"model"`
	Effort        string     `json:"effort,omitempty"`
	Agent         string     `json:"agent,omitempty"`
	Session       string     `json:"session_id,omitempty"`
	UsageReported bool       `json:"usage_reported,omitempty"`
	Drafts        []string   `json:"drafts,omitempty"`
	RestoredFrom  string     `json:"restored_from,omitempty"`
	External      bool       `json:"external,omitempty"`
	Epoch         int64      `json:"epoch"`
	Revision      int64      `json:"revision"`
	At            time.Time  `json:"started_at"`
	End           *time.Time `json:"ended_at,omitempty"`
	State         string     `json:"state"`
	Outcome       string     `json:"outcome,omitempty"`
	Tokens        int        `json:"tokens,omitempty"`
	Error         string     `json:"error,omitempty"`
}
type Thread struct {
	ActiveChatRunID string      `json:"active_chat_run_id,omitempty"`
	ChatQueue       []Entry     `json:"chat_queue,omitempty"`
	ID              string      `json:"thread_id"`
	State           string      `json:"state"`
	Events          []Entry     `json:"events"`
	Questions       []Question  `json:"questions"`
	Timers          []Timer     `json:"timers"`
	Messages        []Message   `json:"messages"`
	Operations      []Operation `json:"operations"`
}
type Turn struct {
	Task       *Task             `json:"task,omitempty"`
	Images     []Image           `json:"images,omitempty"`
	Management *Management       `json:"management,omitempty"`
	Runtime    *RuntimeReceipt   `json:"runtime,omitempty"`
	Plan       *SessionPlan      `json:"-"`
	Workspace  string            `json:"-"`
	RunID      string            `json:"run_id,omitempty"`
	Script     *ScriptTurn       `json:"script,omitempty"`
	Recovery   *Recovery         `json:"recovery,omitempty"`
	Agent      string            `json:"agent,omitempty"`
	Work       *Work             `json:"work,omitempty"`
	Now        time.Time         `json:"now"`
	Project    Project           `json:"project"`
	Event      Event             `json:"event"`
	Thread     Thread            `json:"thread"`
	Files      []Document        `json:"files"`
	Context    map[string]string `json:"context"`
}
type Output struct {
	taskAction, taskResult string
	wait                   *TaskWait
	ShellResult
	Session       string
	Model         string
	UsageReported bool
	Point         *Checkpoint
	Outcome       string
	Message       string
	Request       *Ask
	Tokens        int
}
type Agent interface {
	Name() string
	Run(context.Context, Turn, *Tools) (Output, error)
}

func (r *Run) observe(out Output) {
	if out.ExitCode != nil || out.Stdout != "" || out.Stderr != "" {
		r.ShellResult = out.ShellResult
	}
	if out.Model != "" {
		r.Model = out.Model
	}
	if out.Session != "" {
		r.Session = out.Session
	}
	if out.UsageReported || out.Tokens > 0 {
		r.Tokens, r.UsageReported = out.Tokens, true
	}
}

// A host may offer several external runtimes. Only the host supplies
// executable paths. Project profiles select a provider, model and effort.
type AgentInfo struct {
	// Native hosts validate level semantics in their CLI, outside the store transaction.
	DynamicEffort bool   `json:"-"`
	Name          string `json:"name"`
	Available     bool   `json:"available"`
	Model         string `json:"model,omitempty"`
	Effort        string `json:"effort,omitempty"`
}
type AgentHost interface {
	Agent
	Agents() []AgentInfo
	Timeout() time.Duration
}

func (s *Store) SetAgent(name string) error {
	return s.transaction(func(tx *sql.Tx) error {
		c, err := control(tx)
		if err != nil {
			return err
		}
		if c.Status == "frozen" {
			return ErrPaused
		}
		if c.Agent == name {
			return nil
		}
		if c.Owner != "" {
			return ErrConflict
		}
		c.Agent = name
		return save(tx, c)
	})
}

func (s *Store) cancelRun(id string) {
	s.activeMu.Lock()
	defer s.activeMu.Unlock()
	if id != "" && id == s.activeID {
		s.stopRun()
	}
}

func (s *Store) Thread(id string) (t Thread, err error) {
	// A claim or completion must not move an event between these reads.
	err = s.transaction(func(tx *sql.Tx) error {
		c, err := control(tx)
		if err != nil {
			return err
		}
		run, err := activeChat(tx, c, id, s.clock())
		if err != nil {
			return err
		}
		t, err = readThread(tx, id, threadHistoryFilter)
		if err != nil {
			return err
		}
		t.ActiveChatRunID = run.ID
		t.ChatQueue, err = list[Entry](tx, "event", "AND data->>'thread_id'=? AND "+pendingChatFilter+" ORDER BY seq", id)
		// Expiry may precede the scheduler's recovery transaction.
		for i := range t.ChatQueue {
			if t.ChatQueue[i].SteerRun != run.ID {
				t.ChatQueue[i].SteerRun = ""
			}
		}
		return err
	})
	return
}

func readThread(q reader, id, events string) (t Thread, err error) {
	t.ID = id
	t.State = "ready"
	const filter = "AND data->>'thread_id'=? ORDER BY seq DESC"
	t.Events, err = list[Entry](q, "event", events+" "+filter+" LIMIT 30", id)
	if err != nil {
		return
	}
	t.Questions, err = list[Question](q, "question", filter, id)
	if err != nil {
		return
	}
	for _, q := range t.Questions {
		if q.State == "open" {
			t.State = "waiting_human"
			break
		}
	}
	t.Timers, err = list[Timer](q, "timer", filter, id)
	if err != nil {
		return
	}
	t.Operations, err = list[Operation](q, "operation", filter, id)
	if err != nil {
		return
	}
	t.Messages, err = list[Message](q, "message", filter+" LIMIT 30", id)
	return
}
func (s *Store) Runs() ([]Run, error)       { return list[Run](s.db, "run", "ORDER BY seq DESC LIMIT 100") }
func (s *Store) Run(id string) (Run, error) { return get[Run](s.db, "run", id) }
func (s *Store) hydrate(p Project, e Event) (Turn, error) {
	turn := Turn{Now: s.clock(), Project: p, Event: e, Context: map[string]string{}}
	var err error
	// Never hydrate a turn from the client queue. Even after claim, a later
	// input can arrive before we assemble this snapshot.
	turn.Thread, err = readThread(s.db, e.Thread, "AND data->>'state'='consumed'")
	if err != nil {
		return turn, err
	}
	turn.Files, err = s.Files()
	if err != nil {
		return turn, err
	}
	turn.Images, err = s.Images()
	if err != nil {
		return turn, err
	}
	paths := append([]string{}, p.ReadOrder...)
	if path, ok := e.Payload["source_ref"].(string); ok {
		paths = append(paths, path)
	}
	for _, q := range turn.Thread.Questions {
		if q.State == "open" || q.ID == e.Payload["question_id"] {
			paths = append(paths, q.Request.Resume.Work)
			paths = append(paths, q.Request.Attachments...)
		}
	}
	for _, d := range turn.Files {
		if strings.HasPrefix(d.Path, "memory/") || d.Path == "work/"+e.Thread+".json" {
			paths = append(paths, d.Path)
		}
	}
	remaining := 64000
	for _, path := range paths {
		if _, ok := turn.Context[path]; ok {
			continue
		}
		d, err := get[Document](s.db, "doc", path)
		if errors.Is(err, ErrMissing) || d.Deleted || d.Bytes > remaining {
			continue
		}
		if err != nil {
			return turn, err
		}
		v, err := s.read(d)
		if err != nil {
			return turn, err
		}
		turn.Context[path] = v
		remaining -= len(v)
	}
	return turn, nil
}

// Open holds an exclusive OS lock. A claimed run found here belongs to a
// stopped process, so recovery need not wait for its wall-clock deadline.
func Open(dir string) (*Store, error) {
	return openProject(dir, false)
}

func openProject(dir string, imported bool) (*Store, error) {
	s, err := openStore(dir)
	if err != nil {
		return nil, err
	}
	err = s.transaction(func(tx *sql.Tx) error {
		c, e := control(tx)
		if e != nil {
			return e
		}
		if c.Format != 1 || !identifier.MatchString(c.ID) {
			return invalid("project metadata")
		}
		if _, e = time.LoadLocation(c.Timezone); e != nil {
			return e
		}
		// Import has already recorded its own boundary and snapshots.
		if !imported {
			if e = seedEventLogs(tx); e != nil {
				return e
			}
			if e = logbook.Append(tx, logbook.Entry{Kind: "project", Action: "restart", Level: "info", Revision: c.Revision}); e != nil {
				return e
			}
		}
		if e = restoreWakeups(tx); e != nil {
			return e
		}
		if e = interrupt(tx, &c, s.clock()); e != nil {
			return e
		}
		if e = recoverRecords[Operation](tx, "operation", "started", "unknown"); e != nil {
			return e
		}
		return recoverMessages(tx)
	})
	if err == nil {
		err = s.render()
	}
	if err != nil {
		s.Close()
		return nil, err
	}
	return s, nil
}
func interrupt(tx *sql.Tx, c *Control, now time.Time) error {
	if c.Owner == "" {
		return nil
	}
	run, err := get[Run](tx, "run", c.Owner)
	if err != nil {
		return err
	}
	return interruptRun(tx, c, run, now, false)
}

func interruptRun(tx *sql.Tx, c *Control, run Run, now time.Time, stopChat bool) error {
	e, err := get[Entry](tx, "event", run.EventID)
	if err != nil {
		return err
	}
	run.State = "interrupted"
	run.End = &now
	e.State = "pending"
	e.Ready = 0
	if stopChat {
		// A deliberate replacement is terminal, even for an external run.
		run.Error = "chat reply stopped by user"
		e.State = "suppressed"
		err = put(tx, "event", e.ID, e)
	} else if e.TaskID != "" {
		run.Error = "task session interrupted"
		err = abandonTask(tx, e, run.Error, now, taskFailure{})
	} else if run.External {
		run.Error = "CLI interrupted; verify native side effects before retry"
		if run.Phase == ExecuteScript {
			run.Error = "Bash interrupted; verify side effects before retry"
		}
		err = quarantine(tx, e, run.Error)
	} else {
		err = put(tx, "event", e.ID, e)
	}
	if err != nil {
		return err
	}
	if err = settleChat(tx, run, e, false); err != nil {
		return err
	}
	if err = put(tx, "run", run.ID, run); err != nil {
		return err
	}
	c.Owner = ""
	c.Until = 0
	c.Epoch++
	return save(tx, *c)
}
func (s *Store) Control(action string) error {
	var stopped string
	err := s.transaction(func(tx *sql.Tx) error {
		c, err := control(tx)
		if err != nil {
			return err
		}
		switch action {
		case "activate":
			if c.Status != "frozen" {
				return ErrConflict
			}
			c.Status = "paused"
		case "resume", "pause":
			if c.Status == "frozen" {
				return ErrPaused
			}
		default:
			return invalid("control action")
		}
		if action == "pause" {
			stopped = c.Owner
			if err = interrupt(tx, &c, s.clock()); err != nil {
				return err
			}
			c.Status = "paused"
		} else {
			c.Status = "active"
			if err = dueWakeups(tx, s.clock(), true); err != nil {
				return err
			}
		}
		return save(tx, c)
	})
	if err == nil {
		s.cancelRun(stopped)
		s.signal()
	}
	return err
}
func (s *Store) guard(tx *sql.Tx, run Run) (Control, error) {
	c, err := control(tx)
	if err != nil {
		return c, err
	}
	if c.Status != "active" || c.Owner != run.ID || c.Epoch != run.Epoch || c.Until <= s.clock().UnixMilli() {
		return c, ErrFenced
	}
	if c.Revision != run.Revision {
		return c, ErrConflict
	}
	e, err := get[Entry](tx, "event", run.EventID)
	if err != nil {
		return c, err
	}
	ok, err := eligible(tx, e)
	if err != nil {
		return c, err
	}
	if !ok {
		return c, ErrConflict
	}
	return c, nil
}

// Advance both schedules in one transaction. This never acquires a model lease.
func advanceClock(tx *sql.Tx, c Control, now time.Time) error {
	if err := dueWakeups(tx, now, false); err != nil {
		return err
	}
	if err := fire(tx, c, now); err != nil {
		return err
	}
	return maintainQuestions(tx, now)
}

func (s *Store) claimFor(provider string, lease time.Duration, choices []AgentInfo) (p Project, entry Entry, run Run, err error) {
	err = s.transaction(func(tx *sql.Tx) error {
		c, err := control(tx)
		if err != nil || c.Status != "active" {
			return err
		}
		now := s.clock()
		if c.Owner != "" {
			if c.Until > now.UnixMilli() {
				return nil
			}
			if err = interrupt(tx, &c, now); err != nil {
				return err
			}
		}
		if err = advanceClock(tx, c, now); err != nil {
			return err
		}
		// While development is waiting for a human, keep other invocations of
		// that same script queued without spawning duplicate developer sessions.
		entries, err := list[Entry](tx, "event", `AND data->>'state'='pending' AND data->>'ready_ms'<=?
			AND (? OR data->>'work_id' IS NULL)
			AND (data->>'script_id' IS NULL OR data->>'script_id' NOT IN (
				SELECT data->>'script_id' FROM records WHERE kind='event'
				AND data->>'state'='waiting_human' AND data->>'script_id' IS NOT NULL))
			ORDER BY (data->>'type'='work.continue'), seq LIMIT 64`, now.UnixMilli(), s.workEnabled.Load())
		if err != nil {
			return err
		}
		if len(entries) == 0 && s.workEnabled.Load() && choices != nil {
			e, err := nextTaskEvent(tx, c, now)
			if err != nil {
				return err
			}
			if e.ID != "" {
				entries = append(entries, e)
			}
		}
		for _, e := range entries {
			if delayed, err := deferWakeDelivery(tx, e, now); err != nil {
				return err
			} else if delayed {
				continue
			}
			ok, err := eligible(tx, e)
			if err != nil {
				return err
			}
			if !ok {
				if e.WorkID != "" && e.Type == "question.answered" {
					w, err := get[Work](tx, "work", e.WorkID)
					if err != nil {
						return err
					}
					if w.State == "ready" && w.Question == e.Payload["question_id"] {
						w.State = "blocked"
						w.Progress = "答复所依赖的材料已更新"
						if err = put(tx, "work", w.ID, w); err != nil {
							return err
						}
					}
				}
				e.State = "suppressed"
				if err = put(tx, "event", e.ID, e); err != nil {
					return err
				}
				continue
			}
			if e.Attempts > 0 {
				if err = checkOperations(tx, e.ID); err != nil {
					if !errors.Is(err, ErrConflict) {
						return err
					}
					if err = quarantine(tx, e, err.Error()); err != nil {
						return err
					}
					continue
				}
			}
			if c.Agent != "" {
				provider = c.Agent
			}
			next := Run{TaskID: e.TaskID, ProjectID: c.ID, Thread: e.Thread, EventID: e.ID, Agent: provider, Model: provider, Revision: c.Revision, At: now, State: "running"}
			if e.ScriptID != "" {
				if err = planScript(tx, e, &next); err != nil {
					if err = quarantine(tx, e, err.Error()); err != nil {
						return err
					}
					continue
				}
			}
			if err = next.selectRuntime(tx, choices, e); err != nil {
				if errors.Is(err, ErrUnavailable) || errors.Is(err, ErrInvalid) || errors.Is(err, ErrMissing) {
					if e.TaskID != "" {
						return abandonTask(tx, e, err.Error(), now, taskFailure{kind: FailureConfig})
					}

					if err = quarantine(tx, e, err.Error()); err != nil {
						return err
					}
					continue
				}
				return err
			}
			c.Epoch++
			c.Owner = ID("run")
			c.Until = now.Add(lease).UnixMilli()
			e.State = "claimed"
			e.SteerRun = "" // Standalone claims can never be same-run deliveries.
			e.LastRun = c.Owner
			e.Attempts++
			p = c.Project
			entry = e
			run = next
			run.ID, run.Epoch = c.Owner, c.Epoch
			if err = put(tx, "run", run.ID, run); err != nil {
				return err
			}
			if err = put(tx, "event", e.ID, e); err != nil {
				return err
			}
			return save(tx, c)
		}
		return nil
	})
	return
}

func (s *Store) finish(t *Tools, e Entry, out Output) error {
	run := t.token
	switch out.Outcome {
	case "silent":
		if out.Message != "" || out.Request != nil {
			return invalid("silent output")
		}
	case "send":
		if strings.TrimSpace(out.Message) == "" || out.Request != nil {
			return invalid("send output")
		}
	case "ask":
		if out.Request == nil || out.Message != "" {
			return invalid("ask output")
		}
		if err := t.checkpoint(*out.Request); err != nil {
			return err
		}
	default:
		return invalid("invalid outcome")
	}
	return s.transaction(func(tx *sql.Tx) error {
		c, err := s.guard(tx, run)
		if err != nil {
			return err
		}
		now := s.clock()
		c.Revision++
		for _, doc := range t.docs {
			if err = s.install(tx, doc, c.Revision); err != nil {
				return err
			}
		}
		if len(t.docs) > 0 {
			if err = invalidateQuestions(tx, now); err != nil {
				return err
			}
		}
		for key, v := range t.cancels {
			timer, err := get[Timer](tx, "timer", key)
			if err != nil {
				return err
			}
			if timer.Thread != e.Thread {
				return ErrConflict
			}
			if err = cancelTimer(tx, key, v); err != nil {
				return err
			}
		}
		for _, sch := range t.schedules {
			// A reply may have arrived during inference, before the timer existed.
			if sch.CancelOn != "" {
				var satisfied bool
				err = tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM records WHERE kind='event' AND data->>'thread_id'=? AND data->>'type'=? AND seq>(SELECT seq FROM records WHERE kind='event' AND id=?))`, e.Thread, sch.CancelOn, e.ID).Scan(&satisfied)
				if err != nil {
					return err
				}
				if satisfied {
					continue
				}
			}
			if _, err = setTimer(tx, e.Thread, sch, now); err != nil {
				return err
			}
		}
		var question Question
		switch out.Outcome {
		case "ask":
			// Same-run replays are served by Submit. A different run must
			// never adopt another event's card or wait on a closed question.
			prior, err := priorQuestion(tx, e.Thread, *out.Request)
			if err != nil {
				return err
			}
			if prior.ID != "" {
				return ErrConflict
			}
			chatAgent := ""
			if chatChoice(e) != "" {
				chatAgent = run.Agent
			}
			if question, err = createQuestion(tx, e.Thread, *out.Request, now, chatAgent); err != nil {
				return err
			}
			if chatAgent != "" && e.Execution != (Execution{}) {
				question.Execution = e.Execution
				if err = saveQuestion(tx, question, now); err != nil {
					return err
				}
			}
			run.QuestionID = question.ID
		case "send":
			if err = saveReply(tx, e, run.Agent, out.Message, now); err != nil {
				return err
			}
		}
		if e.WorkID != "" {
			if err = s.advance(tx, e, out, question, run.ID, now); err != nil {
				return err
			}
		} else if out.Point != nil {
			return invalid("unexpected checkpoint")
		}
		if e.TaskID != "" {
			if err = settleTask(tx, &run, e, out, question, now); err != nil {
				return err
			}
		}
		e.State = "consumed"
		e.Error = ""
		e.DraftRun = ""
		if err = settleChat(tx, run, e, true); err != nil {
			return err
		}
		if e.ScriptID != "" {
			if err = finishScript(tx, &run, t.docs, &e, question, now); err != nil {
				return err
			}
		}
		run.State = "completed"
		run.Outcome = out.Outcome
		if run.Phase == RepairScript && e.State == "failed" {
			run.Outcome = "repaired_waiting_retry"
		}
		run.End = &now
		c.Owner = ""
		c.Until = 0
		if err = put(tx, "event", e.ID, e); err != nil {
			return err
		}
		if err = put(tx, "run", run.ID, run); err != nil {
			return err
		}
		return save(tx, c)
	})
}
func (s *Store) fail(ctx context.Context, agent Agent, t *Tools, e Entry, cause error) error {
	run := t.token
	failure := s.taskFailure(ctx, agent, run, cause)
	fenced := false
	err := s.transaction(func(tx *sql.Tx) error {
		c, err := control(tx)
		if err != nil {
			return err
		}
		if c.Owner != run.ID || c.Epoch != run.Epoch {
			// Pause may have fenced this run just before the CLI pipes
			// drained. Limit the late receipt to that interrupted run.
			fenced = true
			if !run.External || (run.Session == "" && !run.UsageReported) {
				return nil
			}
			previous, err := get[Run](tx, "run", run.ID)
			if err != nil || previous.State != "interrupted" || previous.Epoch != run.Epoch {
				return err
			}
			previous.observe(Output{Model: run.Model, Session: run.Session, Tokens: run.Tokens, UsageReported: run.UsageReported, ShellResult: run.ShellResult})
			return put(tx, "run", run.ID, previous)
		}
		now := s.clock()
		run.State = "failed"
		run.End = &now
		run.Error = failure.message(cause.Error())
		e.State = "pending"
		e.Error = run.Error
		e.Ready = now.Add(backoff(e.Attempts)).UnixMilli()
		c.Owner = ""
		c.Until = 0
		repairing := false
		if errors.Is(cause, ErrScriptExit) && c.Revision == run.Revision {
			repairing, err = scheduleRepair(tx, e, run, now)
			if err != nil {
				return err
			}
		}
		if e.TaskID != "" {
			if run.External && len(t.docs) > 0 {
				if err := saveDrafts(tx, &run, &e, t.docs); err != nil {
					return err
				}
			}
			err = abandonTask(tx, e, run.Error, now, failure)
		} else if !repairing && (run.External || errors.Is(cause, ErrUnavailable) || e.Attempts >= 3 || errors.Is(cause, ErrUnknown) || e.ScriptID != "") {
			if run.External && errors.Is(cause, ErrInvalidResult) && len(t.docs) > 0 {
				if err := saveDrafts(tx, &run, &e, t.docs); err != nil {
					return err
				}
			}
			err = quarantine(tx, e, run.Error)
		} else if !repairing {
			err = put(tx, "event", e.ID, e)
		}
		if err != nil {
			return err
		}
		if err = settleChat(tx, run, e, false); err != nil {
			return err
		}
		if err = putRecord(tx, "run", run.ID, run, logFailureReason(cause)); err != nil {
			return err
		}
		return save(tx, c)
	})
	if fenced {
		return errors.Join(ErrFenced, err)
	}
	return err
}

func (s *Store) Step(ctx context.Context, agent Agent, conn Connector) (bool, error) {
	// A terminal CLI callback may release the lease before the process exits.
	// Count the entire step, including wake checks and late accounting.
	if !s.gate.enter() {
		return false, nil
	}
	defer s.gate.leave()
	limit := Lease - 5*time.Second
	host, external := agent.(AgentHost)
	var choices []AgentInfo
	if external {
		limit = host.Timeout()
		choices = host.Agents()
	}
	// Rotate at session boundaries. Neither a busy inbox nor an endless
	// stream of due checks may monopolize a project. This is a scheduling
	// hint only. Due times, ownership and evidence remain transactional.
	workFirst := s.preferWork.Swap(false)
	if !workFirst {
		if worked, err := s.scheduleProbe(ctx, agent); worked || err != nil {
			return worked, err
		}
	}
	p, e, run, err := s.claimFor(agent.Name(), limit+5*time.Second, choices)
	if err != nil {
		return false, err
	}
	if run.ID == "" {
		if workFirst {
			return s.scheduleProbe(ctx, agent)
		}
		return false, nil
	}
	turn, err := s.hydrate(p, e.Event)
	turn.Agent = run.Agent
	turn.Runtime, turn.Plan = run.Runtime, run.plan
	turn.RunID = run.ID
	if err == nil && chatChoice(e) != "" && run.plan != nil {
		turn.Management, err = s.management(run.plan.projectAgent)
	}
	if !external && run.Agent != agent.Name() {
		err = ErrUnavailable
	}
	if err == nil && e.ScriptID != "" {
		if sh, ok := agent.(ScriptHost); !ok || !sh.BashAvailable() {
			err = ErrUnavailable
		} else {
			turn.Script, err = s.scriptTurn(e, run)
			if err == nil && run.Phase == ExecuteScript {
				limit = min(limit, time.Duration(turn.Script.Timeout)*time.Second)
			}
		}
	}
	if err == nil && e.TaskID != "" {
		var task Task
		task, err = s.Task(e.TaskID)
		turn.Task = &task
	}
	if err == nil && e.WorkID != "" {
		var w Work
		w, err = get[Work](s.db, "work", e.WorkID)
		turn.Work = &w
	}
	var out Output
	t := &Tools{s: s, token: run, connector: conn, docs: map[string]Document{}, cancels: map[string]int64{}}
	if err == nil && e.DraftRun != "" {
		if !external {
			err = ErrUnavailable
		} else {
			err = t.restoreDrafts(&turn, e.DraftRun)
		}
	}
	if err == nil {
		step, cancel := context.WithTimeout(ctx, limit)
		s.activeMu.Lock()
		s.activeID, s.stopRun = run.ID, cancel
		s.activeMu.Unlock()
		defer func() {
			cancel()
			s.activeMu.Lock()
			if s.activeID == run.ID {
				s.activeID, s.stopRun = "", nil
			}
			s.activeMu.Unlock()
		}()
		turn.Workspace, err = s.workspaceForRun(run)
		if err == nil {
			out, err = agent.Run(step, turn, t)
		}
		if t.submitted {
			// A terminal Baton command has already committed this event. A late
			// provider reply (even an error) can only add accounting metadata.
			return true, s.observeSubmitted(run.ID, out)
		}
		// A rejected proposal can still have consumed tokens.
		t.token.observe(out)
		if err == nil {
			err = step.Err()
		}
	}
	if e.TaskID != "" && !t.taskClaimed {
		// An unclaimed delivery may not publish recovered drafts or changes.
		t.docs = nil
	}
	if err == nil {
		err = s.finish(t, e, out)
	}
	if err != nil {
		if commitErr := s.fail(ctx, agent, t, e, err); commitErr != nil {
			return true, errors.Join(err, commitErr)
		}
		return true, &settledFailure{err}
	}
	if len(t.docs) > 0 {
		err = s.render()
	} else {
		s.renderMu.Lock()
		err = s.renderProject()
		s.renderMu.Unlock()
	}
	return true, err
}

// A failed run that committed already has an error entry with its event and
// run IDs. Keep the error for callers and scheduling, without also recording
// an unrelated worker failure.
type settledFailure struct{ error }

func (e *settledFailure) Unwrap() error { return e.error }

// Drain one durable queue on each wake. A wake is only a hint: the periodic
// scan also covers a lost signal, a past-due backoff and a process restart.
func (s *Store) drain(ctx context.Context, name string, wake <-chan struct{}, next func() (bool, error)) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-wake:
		}
		for ctx.Err() == nil {
			worked, err := next()
			if err != nil {
				if _, recorded := err.(*settledFailure); !recorded && ctx.Err() == nil {
					s.logBackgroundError(name, err)
				}
				break
			}
			if !worked {
				break
			}
		}
	}
}

func (s *Store) Serve(ctx context.Context, agent Agent, conn Connector, sink Sink) {
	delivery := make(chan struct{}, 1)
	notify := func() {
		select {
		case delivery <- struct{}{}:
		default:
		}
	}
	var wg sync.WaitGroup
	wg.Go(func() {
		s.drain(ctx, "delivery", delivery, func() (bool, error) {
			if !s.gate.enter() {
				return false, nil
			}
			defer s.gate.leave()
			return s.Deliver(ctx, sink)
		})
	})
	wg.Go(func() {
		s.drain(ctx, "worker", s.wake, func() (bool, error) {
			worked, err := s.Step(ctx, agent, conn)
			// Deliver committed changes without waiting on the next model call.
			notify()
			return worked, err
		})
	})
	defer wg.Wait()
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	s.signal()
	notify()
	for {
		select {
		case <-ctx.Done():
			return
		case <-s.gate.resumeSignal():
			s.signal()
			notify()
		case <-ticker.C:
			if !s.gate.enter() {
				continue
			}
			// claim advances the clock on idle scans. While a run owns the
			// lease, the clock must still progress independently of inference.
			err := s.transaction(func(tx *sql.Tx) error {
				c, err := control(tx)
				if err != nil || c.Status != "active" || c.Owner == "" {
					return err
				}
				return advanceClock(tx, c, s.clock())
			})
			s.gate.leave()
			if err != nil {
				s.logBackgroundError("scheduler", err)
			}
			s.signal()
			notify()
		}
	}
}
