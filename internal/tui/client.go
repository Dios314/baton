// Package tui provides a terminal client. The server remains the only owner of
// the project directory, event processing and idempotency ledger.
package tui

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"alwayson/internal/core"
)

type client struct {
	base string
	http *http.Client
}

// Callers handling sensitive data can use the status without echoing the body.
type responseError struct {
	status  int
	message string
}

func (e responseError) Error() string { return e.message }

func (c client) do(ctx context.Context, method, path string, body, target any) error {
	var data []byte
	var err error
	if body != nil {
		data, err = json.Marshal(body)
		if err != nil {
			return err
		}
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+"/api"+path, bytes.NewReader(data))
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	dec := json.NewDecoder(io.LimitReader(res.Body, 16<<20))
	if res.StatusCode != http.StatusOK {
		var e struct{ Error string }
		if dec.Decode(&e) != nil || e.Error == "" {
			e.Error = res.Status
		}
		return responseError{res.StatusCode, e.Error}
	}
	if target == nil {
		_, err = io.Copy(io.Discard, res.Body)
		return err
	}
	return dec.Decode(target)
}

type page int

const (
	chat page = iota
	questions
	timers
	files
	runs
	work
	projects
	threads
	chatView
	dashboard
	sessionList
	tasks
	readyTasks
	outbox
)

// chatThread remains the default thread for clients without session support.
const chatThread = "chat"

type location struct {
	project, thread string
	page            page
}

func (l location) path(tail string) string {
	return "/projects/" + url.PathEscape(l.project) + "/" + tail
}

type document struct {
	File    core.Document
	Content string
}
type snapshot struct {
	workspaces          bool
	workspace           string
	discovery           bool
	tunable             bool
	environment         envCapability
	settings            executionSettings
	sessions            []core.ChatSession
	hasSessions         bool
	status              core.Status
	projects            []core.Status
	model               string
	agents              []core.AgentInfo
	longWork            bool
	chat                bool
	images              bool
	goal                string
	thread              core.Thread
	names               []string
	questions           []core.Question
	timers              []core.Timer
	hasWakeups          bool
	hasSubscriptions    bool
	wakeups             []core.Wakeup
	docs                []core.Document
	messagesOut         []core.Message
	runs                []core.Run
	works               []core.Work
	hasOverview         bool
	hasLogs             bool
	hasSystemLogs       bool
	hasTasks            bool
	hasTaskVerification bool
	tasks               []core.Task
}

// Fetch only the active screen. A failed read never replaces a good screen
// with half of a snapshot. An explicitly selected project must not silently
// fall back to a different one after a server restart.
func (c client) read(loc location) (snapshot, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var s snapshot
	var health struct {
		Workspaces          bool
		Discovery           bool
		ExecutionSettings   bool `json:"execution_settings"`
		EnvironmentEditor   bool `json:"environment_editor"`
		ChatSessions        bool `json:"chat_sessions"`
		Model               string
		Agents              []core.AgentInfo
		LongWork            *bool `json:"long_work"`
		Tasks               bool  `json:"tasks"`
		ProjectOverview     bool  `json:"project_overview"`
		Logs                bool  `json:"logs"`
		SystemLogs          bool  `json:"system_logs"`
		TaskVerification    bool  `json:"task_verification"`
		Wakeups             bool  `json:"wakeups"`
		WakeupSubscriptions bool  `json:"wakeup_subscriptions"`
		Images              bool
		Chat                bool `json:"chat"`
	}
	if err := c.do(ctx, "GET", "/health", nil, &health); err != nil {
		return s, err
	}
	s.discovery = health.Discovery
	s.model = health.Model
	s.agents = health.Agents
	s.chat = health.Chat
	s.hasSessions = health.ChatSessions
	s.tunable = health.ExecutionSettings
	if c.localServer() {
		s.hasLogs, s.hasSystemLogs = health.Logs, health.SystemLogs
		switch {
		case health.EnvironmentEditor:
			s.environment = envEditor
		case health.ExecutionSettings:
			s.environment = envLegacy
		}
	}
	s.images = health.Images
	s.hasTasks = health.Tasks
	s.hasOverview = health.ProjectOverview
	s.hasTaskVerification = health.Tasks && health.TaskVerification
	s.hasSubscriptions = health.WakeupSubscriptions
	s.hasWakeups = health.Wakeups || s.hasSubscriptions
	// Older servers expose the capability only by accepting or rejecting POST /work.
	s.longWork = health.LongWork == nil || *health.LongWork
	if err := c.do(ctx, "GET", "/projects", nil, &s.projects); err != nil {
		return s, err
	}
	s.workspaces = health.Workspaces && c.localServer()
	if s.workspaces && loc.project == "" && len(s.projects) > 0 && (loc.page == dashboard || loc.page == sessionList) {
		id, err := c.here(ctx)
		if err != nil {
			return s, err
		}
		loc.project = id
	}
	if s.hasSessions && (loc.page == dashboard || loc.page == sessionList) {
		if err := c.do(ctx, "GET", "/chat/sessions", nil, &s.sessions); err != nil {
			return s, err
		}
		if loc.project == "" && len(s.sessions) > 0 {
			loc.project = s.sessions[0].ProjectID
		}
	}
	for _, p := range s.projects {
		if loc.project == "" || loc.project == p.ID {
			s.status = p
			if p.Agent != "" {
				s.model = p.Agent
			}
			if p.ProfileAgent != "" {
				s.model = p.ProfileAgent
			}
			break
		}
	}
	if loc.page == projects || len(s.projects) == 0 {
		return s, nil
	}
	if s.status.ID == "" {
		return s, fmt.Errorf("所选项目不存在，请按 p 重新选择")
	}
	loc.project = s.status.ID
	get := func(path string, v any) error { return c.do(ctx, "GET", loc.path(path), nil, v) }
	if s.workspaces && loc.page == dashboard {
		var binding struct{ Path string }
		if err := get("workspace", &binding); err != nil {
			return s, err
		}
		s.workspace = binding.Path
	}
	if s.tunable && loc.page != sessionList {
		if err := get("runtime/executions", &s.settings); err != nil {
			return s, err
		}
		if s.settings.Agent.Name != "" {
			s.model = s.settings.Agent.Name
		}
	}
	var err error
	switch loc.page {
	case chat, chatView:
		if loc.page == chatView {
			if !s.chat {
				return s, nil
			}
			if loc.thread == "" {
				loc.thread = chatThread
			}
		}
		if err = get("threads/"+url.PathEscape(loc.thread), &s.thread); err != nil {
			return s, err
		}
		var goal document
		if err = get("file?path=goal.md", &goal); err != nil {
			return s, err
		}
		s.goal = goal.Content
		if err = get("files", &s.docs); err != nil {
			return s, err
		}
		if loc.page == chatView && s.longWork {
			var works []core.Work
			if err = get("work", &works); err != nil {
				return s, err
			}
			for _, w := range works {
				if w.Thread == loc.thread {
					s.works = append(s.works, w)
					if len(s.works) == 3 {
						break
					}
				}
			}
		}
	case threads:
		if s.hasSessions {
			if err = get("chat/sessions", &s.sessions); err != nil {
				return s, err
			}
		}
		var entries []core.Entry
		if err = get("events", &entries); err != nil {
			return s, err
		}
		if err = get("questions", &s.questions); err != nil {
			return s, err
		}
		if err = get("timers", &s.timers); err != nil {
			return s, err
		}
		seen := map[string]bool{}
		add := func(t string) {
			if !seen[t] {
				s.names = append(s.names, t)
				seen[t] = true
			}
		}
		add("main")
		add(loc.thread)
		for _, entry := range s.sessions {
			add(entry.Thread)
		}
		for _, q := range s.questions {
			add(q.Thread)
		}
		for _, e := range entries {
			add(e.Thread)
		}
		for _, t := range s.timers {
			add(t.Thread)
		}
	case questions:
		err = get("questions", &s.questions)
		sort.SliceStable(s.questions, func(i, j int) bool { return s.questions[i].State == "open" && s.questions[j].State != "open" })
	case timers:
		err = get("timers", &s.timers)
		if err == nil && s.hasWakeups {
			err = get("wakeups", &s.wakeups)
			sort.SliceStable(s.wakeups, func(i, j int) bool {
				a, b := s.wakeups[i], s.wakeups[j]
				if (a.State == "armed") != (b.State == "armed") {
					return a.State == "armed"
				}
				if (a.State == "paused") != (b.State == "paused") {
					return a.State == "paused"
				}
				return a.DueMS < b.DueMS
			})
		}
		sort.SliceStable(s.timers, func(i, j int) bool {
			a, b := s.timers[i], s.timers[j]
			if (a.State == "armed") != (b.State == "armed") {
				return a.State == "armed"
			}
			return a.Due.Before(b.Due)
		})
	case files:
		err = get("files", &s.docs)
	case outbox:
		err = get("outbox", &s.messagesOut)
	case runs:
		err = get("runs", &s.runs)
	case work:
		err = get("work", &s.works)
	case tasks, readyTasks:
		if s.hasTasks {
			path := "tasks"
			if loc.page == readyTasks {
				path += "?ready=true"
			}
			err = get(path, &s.tasks)
		}
	}
	sort.SliceStable(s.docs, func(i, j int) bool {
		a, b := s.docs[i], s.docs[j]
		if strings.HasPrefix(a.Path, "artifacts/") != strings.HasPrefix(b.Path, "artifacts/") {
			return strings.HasPrefix(a.Path, "artifacts/")
		}
		return a.Revision > b.Revision
	})
	return s, err
}
