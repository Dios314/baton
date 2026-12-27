package core

import (
	"encoding/json"
	"slices"
	"strings"
	"time"
)

// ProjectOverview is a bounded view of the durable queues. Ready is a
// subset of Todo. As in Status, a reserved pick already counts as running.
type ProjectOverview struct {
	ProjectID          string                `json:"project_id"`
	Title              string                `json:"title"`
	Status             string                `json:"status"`
	Goal               string                `json:"goal"`
	Revision           int64                 `json:"revision"`
	ActiveProfile      string                `json:"active_profile"`
	Agent              string                `json:"agent"`
	EnvKeys            []string              `json:"env_keys"`
	Tasks              OverviewTasks         `json:"tasks"`
	OpenQuestions      int                   `json:"open_questions"`
	ArmedWakeups       int                   `json:"armed_wakeups"`
	ArmedTimers        int                   `json:"armed_timers"`
	PendingReceipts    int                   `json:"pending_receipts"`
	FailedEvents       int                   `json:"failed_events"`
	NextAt             *time.Time            `json:"next_at,omitempty"`
	NextKind           string                `json:"next_kind,omitempty"`
	NextID             string                `json:"next_id,omitempty"`
	Usage              OverviewUsage         `json:"usage"`
	RecentFiles        []OverviewFile        `json:"recent_files"`
	Recent             []OverviewTask        `json:"recent"`
	Ready              []OverviewTask        `json:"ready"`
	Blocked            []OverviewTask        `json:"blocked"`
	Waiting            []OverviewTask        `json:"waiting"`
	Questions          []OverviewQuestion    `json:"questions"`
	FailedEventIDs     []string              `json:"failed_event_ids"`
	LatestVerification *OverviewVerification `json:"latest_verification,omitempty"`
}

type OverviewTasks struct {
	Total     int `json:"total"`
	Done      int `json:"done"`
	Ready     int `json:"ready"`
	Running   int `json:"running"`
	Blocked   int `json:"blocked"`
	Waiting   int `json:"waiting"`
	Todo      int `json:"todo"`
	Cancelled int `json:"cancelled"`
}

type OverviewUsage struct {
	Runs         int   `json:"runs"`
	ReportedRuns int   `json:"reported_runs"`
	Tokens       int64 `json:"tokens"`
}

type OverviewTask struct {
	FailureKind       string `json:"failure_kind,omitempty"`
	TransientFailures int    `json:"transient_failures,omitempty"`
	Verify            string `json:"verify,omitempty"`
	VerifyAttempts    int    `json:"verify_attempts,omitempty"`
	VerifyEventID     string `json:"verify_event_id,omitempty"`
	VerifyReceiptID   string `json:"verify_receipt_id,omitempty"`
	TaskBrief
	UpdatedAt  time.Time `json:"updated_at"`
	WaitKind   string    `json:"wait_kind,omitempty"`
	QuestionID string    `json:"question_id,omitempty"`
	WakeupID   string    `json:"wakeup_id,omitempty"`
	BlockedBy  string    `json:"blocked_by,omitempty"`
	ReadyMS    int64     `json:"ready_ms,omitempty"`
}

type OverviewFile struct {
	Path     string `json:"path"`
	Revision int64  `json:"revision"`
	Deleted  bool   `json:"deleted,omitempty"`
}

type OverviewQuestion struct {
	ID     string `json:"question_id"`
	Thread string `json:"thread_id"`
	TaskID string `json:"task_id,omitempty"`
	Title  string `json:"title"`
}

// Only completed script executions supply evidence. Never copy ShellResult,
// the run's error, or the event payload into the overview.
type OverviewVerification struct {
	TaskID        string     `json:"task_id"`
	RunID         string     `json:"run_id"`
	EventID       string     `json:"event_id"`
	ScriptID      string     `json:"script_id"`
	ScriptVersion int64      `json:"script_version"`
	State         string     `json:"state"`
	ExitCode      *int       `json:"exit_code,omitempty"`
	EndedAt       *time.Time `json:"ended_at,omitempty"`
}

const overviewLimit = 8

// A single statement pins the project, document hash, queues and usage to
// one SQLite snapshot. Project only the fields needed for each queue. The
// dependency lookup mirrors readyTaskSQL and returns the first unmet ID,
// including a missing prerequisite. Keep the priority/seq order for ties.
const overviewSQL = `
WITH config AS (
 SELECT data->>'active' AS profile, data->'env' AS base,
  json_extract(data,'$.profiles."' || (data->>'active') || '"') AS selected
 FROM records WHERE kind='runtime' AND id='config'
), active AS (
 SELECT r.data->>'task_id' AS task_id FROM records c
 JOIN records r ON r.kind='run' AND r.id=c.data->>'owner'
 WHERE c.kind='meta' AND c.id='project'
), task_facts AS (
 SELECT json_object(
   'task_id',id,'title',data->>'title','priority',data->>'priority','version',data->>'version',
   'status',CASE WHEN id IS (SELECT task_id FROM active) AND data->>'status'='todo'
                 THEN 'running' ELSE data->>'status' END,
   'updated_at',data->>'updated_at','ready_ms',data->>'ready_ms',
   'failure_kind',data->>'failure_kind','transient_failures',data->>'transient_failures',
   'verify',data->>'verify','verify_attempts',data->>'verify_attempts',
   'verify_event_id',data->>'verify_event_id','verify_receipt_id',data->>'verify_receipt_id',
   'wait_kind',data->>'wait_kind','wakeup_id',data->>'wakeup_id','question_id',data->>'question_id',
   'blocked_by',CASE WHEN data->>'status'='todo' THEN (
     SELECT dep.value FROM json_each(t.data,'$.depends_on') dep
     LEFT JOIN records p ON p.kind='task' AND p.id=dep.value
     WHERE p.data->>'status' IS NOT 'done' LIMIT 1) END
 ) AS fact
 FROM records t WHERE kind='task' ORDER BY data->>'priority' DESC,seq
), usage AS (
 SELECT data->>'tokens' AS tokens, data->>'usage_reported'=1 OR data->>'tokens'>0 AS reported
 FROM records WHERE kind='run'
), evidence AS (
 SELECT json_object('task_id',e.data->>'$.payload.verify_task_id','run_id',r.id,
  'event_id',e.id,'script_id',r.data->>'script_id','script_version',r.data->>'script_version',
  'state',r.data->>'state','exit_code',r.data->>'exit_code','ended_at',r.data->>'ended_at') AS fact
 FROM records r JOIN records e ON e.kind='event' AND e.id=r.data->>'event_id'
 WHERE r.kind='run' AND r.data->>'phase'='execute' AND r.data->>'agent'='bash'
 AND e.data->>'source'='runtime' AND e.data->>'type'='script.run'
 AND e.data->>'$.payload.verify_task_id' IS NOT NULL
 AND r.data->>'script_id'=e.data->>'script_id' AND e.data->>'last_run_id'=r.id
 AND r.data->>'state' IN ('completed','failed','interrupted')
 ORDER BY r.seq DESC LIMIT 1
), pending AS (
 SELECT id,coalesce(data->>'ready_ms',0) AS due FROM records
 WHERE kind='event' AND data->>'state'='pending' AND (?1 OR data->>'work_id' IS NULL)
 AND (data->>'script_id' IS NULL OR data->>'script_id' NOT IN (
  SELECT data->>'script_id' FROM records WHERE kind='event'
  AND data->>'state'='waiting_human' AND data->>'script_id' IS NOT NULL))
 ORDER BY due,seq LIMIT 1
)
SELECT kind,data FROM records WHERE (kind='meta' AND id='project') OR (kind='doc' AND id='goal.md')
UNION ALL SELECT 'runtime',json_object('profile',profile,'agent',selected->>'provider',
 'env_keys',(SELECT json_group_array(name) FROM (
  SELECT key AS name FROM json_each(base)
  UNION SELECT key AS name FROM json_each(selected,'$.env') ORDER BY name
 ))) FROM config
UNION ALL SELECT 'version',data FROM (
 SELECT data FROM records WHERE kind='version' ORDER BY seq DESC LIMIT ?2)
UNION ALL SELECT 'event',json_object('id',id,'due_ms',due) FROM pending
UNION ALL SELECT 'task',fact FROM task_facts
UNION ALL SELECT 'usage',json_object('runs',count(*),'reported_runs',count(*) FILTER (WHERE reported),
 'tokens',coalesce(sum(tokens) FILTER (WHERE reported),0)) FROM usage
UNION ALL SELECT 'verification',fact FROM evidence
UNION ALL SELECT 'failed',count(*) FROM records WHERE kind='event' AND data->>'state'='failed'
UNION ALL SELECT 'failed_ids',json_group_array(id) FROM (
 SELECT id FROM records WHERE kind='event' AND data->>'state'='failed' ORDER BY seq DESC LIMIT ?2)
UNION ALL SELECT 'receipts',count(*) FROM records WHERE kind='wakeup_receipt' AND data->>'state'='pending'
UNION ALL SELECT 'open',count(*) FROM records WHERE kind='question' AND data->>'state'='open'
UNION ALL SELECT 'question',json_object('question_id',id,'thread_id',data->>'thread_id',
 'task_id',data->>'task_id','title',substr(data->>'$.request.questions[0].title',1,272))
 FROM (SELECT id,data FROM records WHERE kind='question' AND data->>'state'='open'
       ORDER BY seq LIMIT ?2)
UNION ALL SELECT kind,json_object('id',id,'due_ms',data->>'due_ms',
 'check_due_ms',data->>'check_due_ms','deadline',data->>'deadline')
 FROM records WHERE kind IN ('wakeup','timer') AND data->>'state'='armed'`

func overviewText(text string, limit int) string {
	text = secretRef.ReplaceAllString(strings.TrimSpace(text), "[已隐藏]")
	for i := range text {
		if limit == 0 {
			text = text[:i] + "…"
			break
		}
		limit--
	}
	return text
}

// Overview reads the immutable goal object after releasing the sole database
// connection. It never advances the scheduler or resolves host secrets.
func (s *Store) Overview() (ProjectOverview, error) {
	o := ProjectOverview{
		RecentFiles: []OverviewFile{}, Recent: []OverviewTask{}, Ready: []OverviewTask{}, Blocked: []OverviewTask{},
		Waiting: []OverviewTask{}, Questions: []OverviewQuestion{}, FailedEventIDs: []string{},
	}
	var c Control
	var cfg struct {
		Profile string   `json:"profile"`
		Agent   string   `json:"agent"`
		EnvKeys []string `json:"env_keys"`
	}
	cfg.EnvKeys = []string{}
	var goal Document
	rows, err := s.db.Query(overviewSQL, s.workEnabled.Load(), overviewLimit)
	if err != nil {
		return ProjectOverview{}, err
	}
	defer rows.Close()
	now := s.clock()
	for rows.Next() {
		var kind string
		var data []byte
		if err := rows.Scan(&kind, &data); err != nil {
			return ProjectOverview{}, err
		}
		switch kind {
		case "meta":
			err = json.Unmarshal(data, &c)
		case "doc":
			err = json.Unmarshal(data, &goal)
		case "runtime":
			err = json.Unmarshal(data, &cfg)
		case "version":
			var f OverviewFile
			err = json.Unmarshal(data, &f)
			o.RecentFiles = append(o.RecentFiles, f)
		case "task":
			var task OverviewTask
			if err = json.Unmarshal(data, &task); err == nil {
				o.addTask(task, now)
			}
		case "usage":
			err = json.Unmarshal(data, &o.Usage)
		case "verification":
			err = json.Unmarshal(data, &o.LatestVerification)
		case "receipts":
			err = json.Unmarshal(data, &o.PendingReceipts)
		case "failed":
			err = json.Unmarshal(data, &o.FailedEvents)
		case "failed_ids":
			err = json.Unmarshal(data, &o.FailedEventIDs)
		case "open":
			err = json.Unmarshal(data, &o.OpenQuestions)
		case "question":
			var q OverviewQuestion
			err = json.Unmarshal(data, &q)
			q.Title = overviewText(q.Title, 160)
			o.Questions = append(o.Questions, q)
		case "timer", "wakeup", "event":
			var item struct {
				ID         string     `json:"id"`
				DueMS      int64      `json:"due_ms"`
				CheckDueMS int64      `json:"check_due_ms"`
				Deadline   *time.Time `json:"deadline"`
			}
			if err = json.Unmarshal(data, &item); err != nil {
				return ProjectOverview{}, err
			}
			switch kind {
			case "timer":
				o.ArmedTimers++
			case "wakeup":
				o.ArmedWakeups++
				if item.Deadline != nil {
					kind = "deadline"
					item.DueMS = item.Deadline.UnixMilli()
				}
				if item.CheckDueMS > 0 && item.CheckDueMS < item.DueMS {
					kind, item.DueMS = "check", item.CheckDueMS
				}
			}
			o.consider(kind, item.ID, item.DueMS, now)
		}
		if err != nil {
			return ProjectOverview{}, err
		}
	}
	if err := rows.Err(); err != nil {
		return ProjectOverview{}, err
	}
	if c.ID == "" || goal.Path == "" {
		return ProjectOverview{}, ErrMissing
	}
	text, err := s.read(goal)
	if err != nil {
		return ProjectOverview{}, err
	}
	o.ProjectID, o.Title, o.Status, o.Revision = c.ID, overviewText(c.Title, 256), c.Status, c.Revision
	o.Goal = overviewText(text, 512)
	o.ActiveProfile, o.Agent = cfg.Profile, c.Agent
	if cfg.Agent != "" {
		o.Agent = cfg.Agent
	}
	o.EnvKeys = slices.DeleteFunc(cfg.EnvKeys, func(k string) bool {
		return !envKey.MatchString(k) || reservedEnv(k)
	})
	return o, nil
}

func (o *ProjectOverview) consider(kind, id string, ms int64, now time.Time) {
	at := time.UnixMilli(ms).UTC()
	if at.Before(now) {
		at = now
	}
	if o.NextAt == nil || at.Before(*o.NextAt) {
		o.NextAt, o.NextKind, o.NextID = &at, kind, id
	}
}

func (o *ProjectOverview) addTask(t OverviewTask, now time.Time) {
	t.Title = overviewText(t.Title, 160)
	if t.Status == "waiting" && t.WaitKind == "" && t.QuestionID != "" && t.WakeupID == "" {
		t.WaitKind = "question"
	}
	// Upserts retain seq, so the most recently edited tasks need not be the
	// most recently created ones. Keep only the newest few while scanning.
	candidate := t
	for i := range o.Recent {
		if candidate.UpdatedAt.After(o.Recent[i].UpdatedAt) {
			candidate, o.Recent[i] = o.Recent[i], candidate
		}
	}
	if len(o.Recent) < overviewLimit {
		o.Recent = append(o.Recent, candidate)
	}
	o.Tasks.Total++
	switch t.Status {
	case "done":
		o.Tasks.Done++
	case "cancelled":
		o.Tasks.Cancelled++
	case "running":
		o.Tasks.Running++
	case "blocked":
		o.Tasks.Blocked++
		if len(o.Blocked) < overviewLimit {
			o.Blocked = append(o.Blocked, t)
		}
	case "waiting":
		o.Tasks.Waiting++
		if len(o.Waiting) < overviewLimit {
			o.Waiting = append(o.Waiting, t)
		}
	case "todo":
		o.Tasks.Todo++
		if t.BlockedBy == "" {
			o.consider("task", t.ID, t.ReadyMS, now)
			if t.ReadyMS <= now.UnixMilli() {
				o.Tasks.Ready++
				if len(o.Ready) < overviewLimit {
					o.Ready = append(o.Ready, t)
				}
				return
			}
		}
		if len(o.Waiting) < overviewLimit {
			o.Waiting = append(o.Waiting, t)
		}
	}
}
