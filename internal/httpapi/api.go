package httpapi

import (
	"alwayson/internal/core"
	"alwayson/skills"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
)

type handler func(*http.Request, *core.Store) (any, error)

func decode[T any](r *http.Request) (T, error) {
	var v T
	d := json.NewDecoder(r.Body)
	d.UseNumber()
	d.DisallowUnknownFields()
	if err := d.Decode(&v); err != nil {
		return v, fmt.Errorf("%w: %s", core.ErrInvalid, err)
	}
	if d.Decode(new(any)) != io.EOF {
		return v, core.ErrInvalid
	}
	return v, nil
}
func write(w http.ResponseWriter, v any, err error) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	if err != nil {
		status := 500
		switch {
		case errors.Is(err, core.ErrUnknown):
			// A connector may include private response details in its error.
			status, err = http.StatusConflict, core.ErrUnknown
		case errors.Is(err, core.ErrMissing):
			status = 404
		case errors.Is(err, core.ErrUnavailable):
			status = 503
		case errors.Is(err, core.ErrPaused), errors.Is(err, core.ErrConflict), errors.Is(err, core.ErrFenced):
			status = 409
		case errors.Is(err, core.ErrInvalid):
			status = 400
		}
		w.WriteHeader(status)
		v = map[string]string{"error": err.Error()}
	}
	if rec, ok := w.(*logResponse); ok && err == nil {
		rec.linkResult(v)
	}
	if v == nil {
		v = map[string]bool{"ok": true}
	}
	json.NewEncoder(w).Encode(v)
}

func signalRoutes(route func(string, string, handler)) {
	route("GET", "signals", func(_ *http.Request, p *core.Store) (any, error) {
		signals, err := p.Signals()
		if signals == nil {
			signals = []core.Signal{}
		}
		return signals, err
	})
	emit := func(r *http.Request, p *core.Store) (any, error) {
		in, err := decodeSignal(r)
		if err != nil {
			return nil, err
		}
		// Only the store's registered rules can select a target. Never
		// promote fields from the untrusted payload to an event or action.
		if run := r.URL.Query().Get("run_id"); run != "" {
			if r.PathValue("source") != "" {
				return nil, core.ErrInvalid
			}
			return p.EmitSessionSignal(in, run)
		}
		return p.EmitSignal(in)
	}
	route("POST", "signals", emit)
	route("POST", "webhooks/{source}", emit)
}

// Handler serves only the API. The former static directory argument is ignored for compatibility.
func (s *Service) Handler(_ string) http.Handler {
	api := http.NewServeMux()
	s.logRoutes(api)
	shell, capable := s.agent.(core.ScriptHost)
	bash := capable && shell.BashAvailable()
	host, agentHost := s.agent.(core.AgentHost)
	discover, canDiscover := s.agent.(discoveryHost)
	api.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) {
		local := LocalRequest(r)
		write(w, map[string]any{
			"ok": true, "model": s.agent.Name(), "agent": s.agent.Name(), "agents": s.agents(),
			"mode": "privileged", "long_work": s.longWork, "tasks": agentHost && s.longWork,
			"wakeups": agentHost, "wakeup_subscriptions": agentHost, "signals": agentHost,
			"project_overview": agentHost, "task_verification": agentHost && s.longWork && bash, "daemon_drain": agentHost,
			"wake_checks": agentHost && bash, "bash": bash, "chat": agentHost,
			"workspaces": agentHost, "discovery": canDiscover, "execution_settings": agentHost,
			"environment_editor": agentHost && local,
			"logs":               local,
			"system_logs":        local && s.systemLogs() != nil,
			"chat_sessions":      agentHost, "images": agentHost,
		}, nil)
	})
	api.HandleFunc("GET /agents", func(w http.ResponseWriter, r *http.Request) { write(w, s.agents(), nil) })
	if canDiscover {
		discoveryRoutes(api, discover)
	}
	api.HandleFunc("GET /skill", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = io.WriteString(w, skills.AlwaysOn)
	})
	api.HandleFunc("GET /projects", func(w http.ResponseWriter, r *http.Request) { v, e := s.projects(); write(w, v, e) })
	api.HandleFunc("POST /projects", func(w http.ResponseWriter, r *http.Request) {
		v, e := decode[Create](r)
		if e != nil {
			write(w, nil, e)
			return
		}
		c, e := s.create(v, nil)
		write(w, c, e)
	})
	api.HandleFunc("POST /imports", func(w http.ResponseWriter, r *http.Request) {
		data, e := io.ReadAll(r.Body)
		if e != nil || len(data) == 0 {
			write(w, nil, core.ErrInvalid)
			return
		}
		c, e := s.create(Create{}, data)
		write(w, c, e)
	})
	api.HandleFunc("POST /projects/{id}/export", func(w http.ResponseWriter, r *http.Request) {
		p, e := s.get(r.PathValue("id"))
		if e != nil {
			write(w, nil, e)
			return
		}
		b, e := p.Export()
		if e != nil {
			write(w, nil, e)
			return
		}
		w.Header().Set("Content-Type", "application/zip")
		w.Header().Set("Content-Disposition", "attachment; filename="+r.PathValue("id")+".zip")
		w.Header().Set("Cache-Control", "no-store")
		w.Write(b)
	})
	route := func(method, path string, h handler) {
		api.HandleFunc(method+" /projects/{id}/"+path, func(w http.ResponseWriter, r *http.Request) {
			p, e := s.get(r.PathValue("id"))
			if e != nil {
				write(w, nil, e)
				return
			}
			result, e := h(r, p)
			write(w, result, e)
		})
	}
	if agentHost {
		s.drainRoutes(api)
		route("GET", "overview", func(_ *http.Request, p *core.Store) (any, error) { return p.Overview() })
		wakeupRoutes(route, bash)
		signalRoutes(route)
		if s.longWork {
			taskRoutes(route)
			route("POST", "tasks/{task}/wait", taskWaitHandler(bash))
		}
		s.workspaceRoutes(api)
		s.imageRoutes(api)
		s.chatSessionRoutes(api)
		route("GET", "runtime/{kind}", func(r *http.Request, p *core.Store) (any, error) {
			return p.RuntimeView(r.PathValue("kind"), r.URL.Query().Get("profile"), s.agent.Name(), s.agents())
		})
		route("POST", "runtime/env/reveal", revealEnvironment)
		route("POST", "runtime", func(r *http.Request, p *core.Store) (any, error) {
			in, err := decodeRuntimeChange(r)
			if err != nil {
				return nil, core.ErrInvalid
			}
			switch in.Op {
			case "env.replace":
				if err := checkEnvironmentEditor(r); err != nil {
					return nil, err
				}
			case "profile.tune":
				var x core.Execution
				if json.Unmarshal(in.Value, &x) != nil {
					return nil, core.ErrInvalid
				}
				if err = s.checkAgent(x.Provider); err != nil {
					return nil, err
				}
			}
			rev, err := p.ChangeRuntime(in)
			return map[string]any{"revision": rev, "ok": err == nil}, err
		})
		route("POST", "chat", func(r *http.Request, p *core.Store) (any, error) {
			in, err := decode[core.ChatInput](r)
			if err != nil {
				return nil, err
			}
			if in.Key == "" {
				in.Key = r.Header.Get("Idempotency-Key")
			}
			return p.ChatWithDefault(in, host.Agents(), s.agent.Name())
		})
		route("POST", "chat/pull", func(r *http.Request, p *core.Store) (any, error) {
			in, err := decode[struct {
				RunID string `json:"run_id"`
			}](r)
			if err != nil {
				return nil, err
			}
			return p.PullChat(in.RunID)
		})
		route("POST", "chat/queue", func(r *http.Request, p *core.Store) (any, error) {
			in, err := decode[core.ChatQueueInput](r)
			if err != nil {
				return nil, err
			}
			return p.UpdateChatQueue(in)
		})
	}
	route("GET", "status", func(_ *http.Request, p *core.Store) (any, error) { return p.Status() })
	route("GET", "context", func(r *http.Request, p *core.Store) (any, error) {
		return p.Context(r.URL.Query().Get("thread"), r.URL.Query().Get("run_id"))
	})
	route("GET", "questions/{qid}", func(r *http.Request, p *core.Store) (any, error) {
		return p.Question(r.PathValue("qid"))
	})
	route("POST", "questions", func(r *http.Request, p *core.Store) (any, error) {
		in, err := decode[core.QuestionInput](r)
		if err != nil {
			return nil, err
		}
		if in.Key == "" {
			in.Key = r.Header.Get("Idempotency-Key")
		}
		return p.PostQuestion(in)
	})
	route("POST", "runs/{run}/actions", func(r *http.Request, p *core.Store) (any, error) {
		a, err := decode[core.RunAction](r)
		if err != nil {
			return nil, err
		}
		return p.Submit(r.PathValue("run"), a)
	})
	route("POST", "runs/{run}/operations", func(r *http.Request, p *core.Store) (any, error) {
		in, err := decode[struct {
			Key  string         `json:"key"`
			Args map[string]any `json:"args"`
		}](r)
		if err != nil {
			return nil, err
		}
		receipt, err := p.Invoke(r.PathValue("run"), in.Key, in.Args)
		return map[string]string{"receipt": receipt}, err
	})
	if bash {
		route("GET", "scripts/{name}/versions", func(r *http.Request, p *core.Store) (any, error) { return p.ScriptVersions(r.PathValue("name")) })
		route("GET", "scripts/{name}/versions/{version}", func(r *http.Request, p *core.Store) (any, error) {
			version, err := strconv.ParseInt(r.PathValue("version"), 10, 64)
			if err != nil {
				return nil, core.ErrInvalid
			}
			d, body, err := p.ScriptSource(r.PathValue("name"), version)
			if err != nil {
				return nil, err
			}
			return map[string]any{"script": d, "content": body}, nil
		})
		route("GET", "scripts", func(_ *http.Request, p *core.Store) (any, error) { return p.Scripts() })
		route("GET", "scripts/{name}", func(r *http.Request, p *core.Store) (any, error) { return p.Script(r.PathValue("name")) })
		route("PUT", "scripts/{name}", func(r *http.Request, p *core.Store) (any, error) {
			in, err := decode[core.ScriptInput](r)
			if err != nil {
				return nil, err
			}
			return p.PutScript(r.Context(), shell, r.PathValue("name"), in)
		})
		route("DELETE", "scripts/{name}", func(r *http.Request, p *core.Store) (any, error) {
			v, err := strconv.ParseInt(r.URL.Query().Get("version"), 10, 64)
			if err != nil || v <= 0 {
				return nil, core.ErrInvalid
			}
			return p.DisableScript(r.PathValue("name"), v)
		})
	}
	route("PUT", "agent", func(r *http.Request, p *core.Store) (any, error) {
		v, err := decode[struct {
			Agent string `json:"agent"`
		}](r)
		if err != nil {
			return nil, err
		}
		if err = s.checkAgent(v.Agent); err != nil {
			return nil, err
		}
		if err = p.SetAgent(v.Agent); err != nil {
			return nil, err
		}
		return p.Status()
	})
	route("GET", "work", func(_ *http.Request, p *core.Store) (any, error) { return p.Works() })
	route("POST", "work", func(r *http.Request, p *core.Store) (any, error) {
		v, e := decode[core.WorkSpec](r)
		if e != nil {
			return nil, e
		}
		if !agentHost {
			return p.StartWork(v)
		}
		return p.StartWorkWithExecution(v, s.agent.Name(), host.Agents())
	})
	if agentHost {
		route("PUT", "work/{key}/execution", func(r *http.Request, p *core.Store) (any, error) {
			change, err := decode[core.WorkExecutionChange](r)
			if err != nil {
				return nil, err
			}
			return p.SetWorkExecution(r.PathValue("key"), change, s.agent.Name(), host.Agents())
		})
	}
	route("DELETE", "work/{key}", func(r *http.Request, p *core.Store) (any, error) { return nil, p.CancelWork(r.PathValue("key")) })
	route("GET", "events", func(_ *http.Request, p *core.Store) (any, error) { return p.Events() })
	route("GET", "events/{event}", func(r *http.Request, p *core.Store) (any, error) { return p.Event(r.PathValue("event")) })
	route("POST", "events", func(r *http.Request, p *core.Store) (any, error) {
		ev, e := decode[core.Event](r)
		if e != nil {
			return nil, e
		}
		if ev.Source == "" {
			ev.Source = "local-ui"
		}
		if ev.ScriptID != "" && !bash {
			return nil, core.ErrUnavailable
		}
		if ev.Key == "" {
			ev.Key = r.Header.Get("Idempotency-Key")
		}
		if ev.Type == "" {
			ev.Type = "user.message"
		}
		return p.Enqueue(ev)
	})
	route("POST", "events/{event}/retry", func(r *http.Request, p *core.Store) (any, error) { return nil, p.Retry(r.PathValue("event")) })
	route("GET", "threads/{thread}", func(r *http.Request, p *core.Store) (any, error) { return p.Thread(r.PathValue("thread")) })
	route("GET", "runs", func(_ *http.Request, p *core.Store) (any, error) { return p.Runs() })
	route("GET", "runs/{run}", func(r *http.Request, p *core.Store) (any, error) { return p.Run(r.PathValue("run")) })
	route("GET", "runs/{run}/draft", func(r *http.Request, p *core.Store) (any, error) {
		d, text, err := p.Draft(r.PathValue("run"), r.URL.Query().Get("path"))
		if err != nil {
			return nil, err
		}
		return map[string]any{"file": d, "content": text}, nil
	})
	route("GET", "outbox", func(_ *http.Request, p *core.Store) (any, error) { return p.Messages() })
	route("GET", "operations", func(_ *http.Request, p *core.Store) (any, error) { return p.Operations() })
	route("POST", "operations/{op}/reconcile", func(r *http.Request, p *core.Store) (any, error) {
		v, e := decode[struct {
			Receipt string `json:"receipt"`
		}](r)
		if e != nil {
			return nil, e
		}
		return nil, p.Reconcile(r.PathValue("op"), v.Receipt)
	})
	route("GET", "questions", func(r *http.Request, p *core.Store) (any, error) {
		qs, err := p.Questions()
		if state := r.URL.Query().Get("state"); state != "" {
			filtered := qs[:0]
			for _, q := range qs {
				if q.State == state {
					filtered = append(filtered, q)
				}
			}
			qs = filtered
		}
		return qs, err
	})
	route("POST", "questions/{qid}/answer", func(r *http.Request, p *core.Store) (any, error) {
		v, e := decode[core.Answer](r)
		if e != nil {
			return nil, e
		}
		return p.Answer(r.PathValue("qid"), v)
	})
	route("POST", "questions/{qid}/dismiss", func(r *http.Request, p *core.Store) (any, error) {
		var reason string
		if r.ContentLength != 0 {
			v, e := decode[struct {
				Reason string `json:"reason"`
			}](r)
			if e != nil {
				return nil, e
			}
			reason = v.Reason
		}
		return nil, p.Dismiss(r.PathValue("qid"), reason)
	})
	route("GET", "timers", func(_ *http.Request, p *core.Store) (any, error) { return p.Timers() })
	timer := func(r *http.Request, p *core.Store) (any, error) {
		v, e := decode[struct {
			core.Schedule
			Thread string `json:"thread_id"`
		}](r)
		if e != nil {
			return nil, e
		}
		if id := r.PathValue("timer"); id != "" {
			if v.Version < 1 || v.Key != "" && v.Key != id {
				return nil, core.ErrInvalid
			}
			v.Key = id
		}
		if v.ScriptID != "" && !bash {
			return nil, core.ErrUnavailable
		}
		return p.SetTimer(v.Thread, v.Schedule)
	}
	route("POST", "timers", timer)
	route("PATCH", "timers/{timer}", timer)
	route("DELETE", "timers/{timer}", func(r *http.Request, p *core.Store) (any, error) {
		v, e := strconv.ParseInt(r.URL.Query().Get("version"), 10, 64)
		if e != nil {
			return nil, core.ErrInvalid
		}
		return nil, p.Cancel(r.PathValue("timer"), v)
	})
	route("GET", "files", func(_ *http.Request, p *core.Store) (any, error) { return p.Files() })
	path := func(r *http.Request) string {
		if k := r.PathValue("key"); k != "" {
			return "memory/" + k
		}
		return r.URL.Query().Get("path")
	}
	read := func(r *http.Request, p *core.Store) (any, error) {
		d, b, e := p.File(path(r))
		if e != nil {
			return nil, e
		}
		return map[string]any{"file": d, "content": b}, nil
	}
	edit := func(r *http.Request, p *core.Store) (any, error) {
		v, e := decode[struct {
			Text     *string `json:"content"`
			Expected int64   `json:"expected_revision"`
		}](r)
		if e != nil {
			return nil, e
		}
		if v.Text == nil || v.Expected < 1 {
			return nil, core.ErrInvalid
		}
		if r.Method == http.MethodPut && r.URL.Query().Get("if_idle") == "1" {
			return nil, p.EditIfIdle(path(r), v.Text, v.Expected)
		}
		return nil, p.Edit(path(r), v.Text, v.Expected)
	}
	route("GET", "file", read)
	route("PUT", "file", edit)
	route("GET", "memories/{key}", read)
	route("PATCH", "memories/{key}", edit)
	route("DELETE", "memories/{key}", func(r *http.Request, p *core.Store) (any, error) {
		rev, e := strconv.ParseInt(r.URL.Query().Get("expected_revision"), 10, 64)
		if e != nil {
			return nil, core.ErrInvalid
		}
		return nil, p.Edit(path(r), nil, rev)
	})
	for _, action := range []string{"pause", "resume", "activate"} {
		route("POST", action, func(r *http.Request, p *core.Store) (any, error) {
			if action == "activate" {
				v, e := decode[struct {
					Stopped bool `json:"source_stopped"`
				}](r)
				if e != nil || !v.Stopped {
					return nil, fmt.Errorf("%w: confirm source_stopped", core.ErrInvalid)
				}
			}
			return nil, p.Control(action)
		})
	}
	mux := http.NewServeMux()
	mux.Handle("/api/", http.StripPrefix("/api", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// StripPrefix copies the request. Only this copy gets the API pattern and wildcards.
		if rec, ok := w.(*logResponse); ok {
			defer rec.linkRoute(r)
		}
		api.ServeHTTP(w, r)
	})))
	protected := http.NewCrossOriginProtection().Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		limit := int64(4 << 20)
		if r.Method == "POST" && strings.HasSuffix(r.URL.Path, "/images") {
			limit = core.MaxImageBytes
		}
		if strings.HasSuffix(r.URL.Path, "/imports") {
			limit = core.MaxArchive
		}
		r.Body = http.MaxBytesReader(w, r.Body, limit)
		mux.ServeHTTP(w, r)
	}))
	return s.LogRequests(protected)
}
