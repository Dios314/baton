package httpapi

import (
	"database/sql"
	"errors"
	"log"
	"net/http"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"alwayson/internal/core"
	"alwayson/internal/logbook"
)

func (s *Service) pruneLogsLoop() {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-ticker.C:
			s.pruneLogs()
		}
	}
}

func (s *Service) pruneLogs() {
	// Refresh the snapshot each tick. Close waits for this worker before
	// closing any database, so no service lock is needed during I/O.
	s.mu.RLock()
	db := s.logDB
	stores := make([]*core.Store, 0, len(s.stores))
	for _, p := range s.stores {
		stores = append(stores, p)
	}
	s.mu.RUnlock()

	failed := db != nil && logbook.Prune(s.ctx, db) != nil
	for _, p := range stores {
		if s.ctx.Err() != nil {
			return
		}
		if p.PruneLogs(s.ctx) != nil {
			failed = true
		}
	}
	if failed && s.ctx.Err() == nil {
		log.Print("Baton: log pruning failed")
	}
}

// EnableSystemLogs opts a daemon into a timeline independent of all its projects.
// Logging is best effort, including at startup.
func (s *Service) EnableSystemLogs() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.logDB != nil || s.ctx.Err() != nil {
		return
	}
	db, err := logbook.Open(filepath.Join(s.root, ".runtime"))
	if err != nil || db == nil {
		log.Print("Baton: system logs unavailable")
		return
	}
	s.logDB = db
	s.writeLog(db, logbook.Entry{Level: "info", Kind: "daemon", Action: "start"})
}

func (s *Service) systemLogs() *sql.DB {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.logDB
}

func (s *Service) closeSystemLogs() {
	s.mu.Lock()
	db := s.logDB
	s.logDB = nil
	s.mu.Unlock()
	if db != nil {
		s.writeLog(db, logbook.Entry{Level: "info", Kind: "daemon", Action: "stop"})
		if db.Close() != nil {
			log.Print("Baton: system log close failed")
		}
	}
}

func (s *Service) writeLog(db *sql.DB, entry logbook.Entry) {
	entry.At = time.Now().UTC()
	if err := logbook.WriteSystem(db, entry); err != nil {
		s.logWarning.Do(func() { log.Print("Baton: system log write failed") })
	}
}

func (s *Service) logRoutes(api *http.ServeMux) {
	read := func(w http.ResponseWriter, r *http.Request) {
		if !LocalRequest(r) {
			http.NotFound(w, r)
			return
		}
		values, err := url.ParseQuery(r.URL.RawQuery)
		if err != nil {
			write(w, nil, core.ErrInvalid)
			return
		}
		q, err := logbook.Parse(values)
		if err != nil {
			write(w, nil, core.ErrInvalid)
			return
		}
		var page logbook.Page
		if id := r.PathValue("id"); id != "" {
			p, e := s.get(id)
			if e != nil {
				write(w, nil, e)
				return
			}
			page, err = p.Logs(r.Context(), q)
		} else if db := s.systemLogs(); db != nil {
			page, err = logbook.Read(r.Context(), db, q)
		} else {
			err = core.ErrUnavailable
		}
		switch {
		case errors.Is(err, logbook.ErrInvalid), errors.Is(err, core.ErrInvalid):
			err = core.ErrInvalid
		case errors.Is(err, core.ErrMissing):
			err = core.ErrMissing
		case err != nil:
			err = core.ErrUnavailable
		}
		write(w, page, err)
	}
	api.HandleFunc("GET /logs", read)
	api.HandleFunc("GET /projects/{id}/logs", read)
}

type logResponse struct {
	http.ResponseWriter
	service *Service
	entry   logbook.Entry
}

func (w *logResponse) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w *logResponse) WriteHeader(status int) {
	if w.entry.Status == 0 && status >= 200 {
		w.entry.Status = status
	}
	w.ResponseWriter.WriteHeader(status)
}

func (w *logResponse) Write(b []byte) (int, error) {
	if w.entry.Status == 0 {
		w.entry.Status = http.StatusOK
	}
	return w.ResponseWriter.Write(b)
}

// LogRequests also covers requests rejected by the daemon's outer mux.
// Nested mounts share one request ID and write only to the selected service.
func (s *Service) LogRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if rec, ok := w.(*logResponse); ok {
			rec.service = s
			next.ServeHTTP(w, r)
			return
		}
		start := time.Now()
		rec := &logResponse{ResponseWriter: w, service: s, entry: logbook.Entry{
			Kind: "http", Action: "request", RequestID: core.ID("req"), Route: "unmatched",
		}}
		e := &rec.entry
		switch r.Method {
		case "GET", "HEAD", "POST", "PUT", "DELETE", "PATCH", "OPTIONS", "CONNECT", "TRACE":
			e.Method = r.Method
		default:
			e.Method = "OTHER"
		}
		w.Header().Set("X-Request-ID", e.RequestID)
		// A panic may contain a raw request, a local path or a credential.
		// Record the failure and abort the response without echoing its value
		// to the HTTP server's default stack logger.
		defer func() {
			if failure := recover(); failure != nil {
				if db := rec.service.systemLogs(); db != nil {
					e.DurationMS = time.Since(start).Milliseconds()
					e.Level, e.Reason = "error", "panic"
					if failure == http.ErrAbortHandler {
						e.Reason = "cancelled"
					}
					rec.service.writeLog(db, *e)
				}
				panic(http.ErrAbortHandler)
			}
		}()
		next.ServeHTTP(rec, r)
		if e.Status == 0 {
			e.Status = http.StatusOK
		}
		if e.Status >= 200 && e.Status < 300 && (e.Route == "/api/logs" || e.Route == "/api/projects/{id}/logs") {
			return
		}
		if db := rec.service.systemLogs(); db != nil {
			e.DurationMS = time.Since(start).Milliseconds()
			e.Level, e.Reason = httpOutcome(e.Status)
			rec.service.writeLog(db, *e)
		}
	})
}

func httpOutcome(status int) (string, string) {
	switch status {
	case 400:
		return "warn", "invalid"
	case 403:
		return "warn", "forbidden"
	case 404:
		return "warn", "not_found"
	case 405:
		return "warn", "method_not_allowed"
	case 409:
		return "warn", "conflict"
	case 503:
		return "error", "unavailable"
	}
	if status >= 500 {
		return "error", "internal"
	}
	if status >= 400 {
		return "warn", "client_error"
	}
	return "info", ""
}

var logIdentifier = regexp.MustCompile(`^[a-zA-Z0-9_-][a-zA-Z0-9._-]{0,63}$`)

func logID(id string) string {
	if logIdentifier.MatchString(id) {
		return id
	}
	return ""
}

func (w *logResponse) linkRoute(r *http.Request) {
	// Only method-qualified mux registrations are templates. Redirects may
	// otherwise supply a computed path and misses have no pattern.
	method, path, ok := strings.Cut(r.Pattern, " ")
	if !ok || !strings.HasPrefix(path, "/") || method != r.Method && !(method == "GET" && r.Method == "HEAD") {
		return
	}
	e := &w.entry
	e.Route = "/api" + path
	if id := r.PathValue("id"); id != "" {
		if _, err := w.service.get(id); err == nil {
			e.ProjectID = logID(id)
		}
	}
	// Only use object wildcards after successful lookups. Some keys name
	// files or webhook sources and must never be copied into the timeline.
	if e.Status < 200 || e.Status >= 300 {
		return
	}
	switch path {
	case "/projects/{id}/events/{event}/retry":
		e.EventID = logID(r.PathValue("event"))
	case "/projects/{id}/runs/{run}/draft", "/projects/{id}/runs/{run}/operations":
		e.RunID = logID(r.PathValue("run"))
	case "/projects/{id}/questions/{qid}/dismiss":
		e.QuestionID = logID(r.PathValue("qid"))
	case "/projects/{id}/timers/{timer}":
		e.TimerID = logID(r.PathValue("timer"))
	case "/projects/{id}/work/{key}":
		e.WorkID = logID(r.PathValue("key"))
	case "/projects/{id}/scripts/{name}/versions", "/projects/{id}/scripts/{name}/versions/{version}":
		e.ScriptID = logID(r.PathValue("name"))
	case "/projects/{id}/operations/{op}/reconcile":
		e.ObjectID = logID(r.PathValue("op"))
	}
}

// Link only identifiers from successful typed results. Never inspect request
// or response bytes, arbitrary maps, error strings, or provider session IDs.
func (w *logResponse) linkResult(result any) {
	e := &w.entry
	switch v := result.(type) {
	case core.Control:
		e.ProjectID = logID(v.ID)
	case workspaceBinding:
		e.ProjectID = logID(v.ID)
	case core.Entry:
		e.EventID, e.ThreadID, e.RunID = logID(v.ID), logID(v.Thread), logID(v.LastRun)
		e.TaskID, e.WorkID, e.ScriptID = logID(v.TaskID), logID(v.WorkID), logID(v.ScriptID)
	case core.Run:
		e.RunID, e.EventID, e.ThreadID = logID(v.ID), logID(v.EventID), logID(v.Thread)
		e.TaskID, e.ScriptID, e.QuestionID = logID(v.TaskID), logID(v.ScriptID), logID(v.QuestionID)
	case core.Task:
		e.TaskID, e.ThreadID, e.RunID = logID(v.ID), logID(v.Thread), logID(v.RunID)
		e.EventID, e.QuestionID, e.WakeupID = logID(v.LastEvent), logID(v.QuestionID), logID(v.WakeupID)
	case core.Question:
		e.QuestionID, e.ThreadID = logID(v.ID), logID(v.Thread)
		e.TaskID, e.WorkID = logID(v.TaskID), logID(v.WorkID)
	case core.Receipt:
		e.QuestionID, e.ReceiptID = logID(v.QuestionID), logID(v.ID)
	case core.Work:
		e.WorkID, e.ThreadID = logID(v.ID), logID(v.Thread)
	case core.Timer:
		e.TimerID, e.ThreadID, e.ScriptID = logID(v.ID), logID(v.Thread), logID(v.ScriptID)
	case core.Script:
		e.ScriptID = logID(v.ID)
	case core.Wakeup:
		e.WakeupID, e.ReceiptID, e.ThreadID = logID(v.Key), logID(v.ReceiptID), logID(v.Thread)
		e.TaskID, e.ScriptID = logID(v.Target.TaskID), logID(v.Target.ScriptID)
		e.RunID, e.EventID = logID(v.SourceRunID), logID(v.SourceEventID)
	case []core.WakeupReceipt:
		if len(v) != 0 {
			e.WakeupID = logID(v[0].Key)
		}
	case core.WakeupExplanation:
		w.linkResult(v.Rule)
	case core.Signal:
		e.ObjectID, e.EventID = logID(v.ID), logID(v.OriginEventID)
	case core.Thread:
		// Empty thread responses echo the caller's wildcard without a lookup hit.
		if len(v.Events)+len(v.Questions)+len(v.Timers)+len(v.Messages)+len(v.Operations) != 0 {
			e.ThreadID = logID(v.ID)
		}
	case core.ChatSession:
		e.ThreadID, e.RunID = logID(v.Thread), logID(v.RunID)
	case core.Turn:
		if v.RunID != "" {
			e.RunID, e.EventID, e.ThreadID = logID(v.RunID), logID(v.Event.ID), logID(v.Event.Thread)
			if v.Task != nil {
				e.TaskID = logID(v.Task.ID)
			}
		}
	}
}
