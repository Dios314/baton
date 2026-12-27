package httpapi

import (
	"net/http"
	"regexp"
	"strings"

	"alwayson/internal/core"
)

// The store checks publication and binds the script version atomically with
// the task edit. An empty verify value in a patch explicitly clears the binding.
var taskVerifyID = regexp.MustCompile(`^[A-Za-z0-9_-][A-Za-z0-9_.-]{0,63}$`)

// Handler registers these routes only when health.tasks is true (AgentHost
// with long work enabled). The store checks versions and leases atomically.
func taskRoutes(route func(string, string, handler)) {
	route("GET", "tasks", func(r *http.Request, p *core.Store) (any, error) {
		q := r.URL.Query()
		if values, ok := q["ready"]; ok && (len(values) != 1 || values[0] != "true" && values[0] != "false") {
			return nil, core.ErrInvalid
		}
		tasks, err := p.Tasks(q.Get("ready") == "true")
		if tasks == nil {
			tasks = []core.Task{}
		}
		return tasks, err
	})
	route("GET", "tasks/{task}", func(r *http.Request, p *core.Store) (any, error) {
		return p.Task(r.PathValue("task"))
	})
	route("POST", "tasks", func(r *http.Request, p *core.Store) (any, error) {
		spec, err := decode[core.TaskSpec](r)
		if err != nil {
			return nil, err
		}
		if strings.TrimSpace(spec.Title) == "" || spec.Priority < 0 || spec.Priority > 100 ||
			spec.Verify != "" && !taskVerifyID.MatchString(spec.Verify) {
			return nil, core.ErrInvalid
		}
		if spec.Thread == "" {
			spec.Thread = spec.ID
		}
		return p.AddTask(spec)
	})
	route("PATCH", "tasks/{task}", func(r *http.Request, p *core.Store) (any, error) {
		patch, err := decode[core.TaskPatch](r)
		if err != nil {
			return nil, err
		}
		if patch.Version < 1 || patch.Priority != nil && (*patch.Priority < 0 || *patch.Priority > 100) ||
			patch.Title != nil && strings.TrimSpace(*patch.Title) == "" ||
			patch.Verify != nil && *patch.Verify != "" && !taskVerifyID.MatchString(*patch.Verify) {
			return nil, core.ErrInvalid
		}
		return p.UpdateTask(r.PathValue("task"), patch)
	})
	route("POST", "tasks/claim", func(r *http.Request, p *core.Store) (any, error) {
		in, err := decode[core.TaskClaim](r)
		if err != nil {
			return nil, err
		}
		if strings.TrimSpace(in.RunID) == "" {
			return nil, core.ErrInvalid
		}
		return p.ClaimTask(in)
	})
	route("POST", "tasks/{task}/{action}", func(r *http.Request, p *core.Store) (any, error) {
		in, err := decode[core.TaskAction](r)
		if err != nil {
			return nil, err
		}
		action := r.PathValue("action")
		manual := in.RunID == "" && in.Version > 0
		leased := strings.TrimSpace(in.RunID) != "" && in.Version == 0
		switch action {
		case "complete":
			if !manual && !leased {
				return nil, core.ErrInvalid
			}
		case "release":
			if !leased || in.Result != "" {
				return nil, core.ErrInvalid
			}
		case "reopen", "block", "cancel":
			if !manual || in.Result != "" {
				return nil, core.ErrInvalid
			}
		default:
			return nil, core.ErrInvalid
		}
		return p.ActTask(r.PathValue("task"), action, in)
	})
}
