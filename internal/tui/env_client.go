package tui

import (
	"context"
	"maps"
	"net/http"
	"slices"

	tea "charm.land/bubbletea/v2"
)

type envCapability int

const (
	envLegacy envCapability = iota + 1
	envEditor
)

type envMetadata struct {
	ProjectID   string   `json:"project_id"`
	Revision    int64    `json:"revision"`
	Active      string   `json:"active"`
	ProfileKeys []string `json:"profile_keys"`
}

type envResult struct {
	gen uint64
	envMetadata
	rows      []envEntry
	problem   string
	uncertain bool
}

// A list response cannot populate any values. Only an explicit unlock may
// decode the project map. Reject incomplete snapshots before allowing replace.
func (m *model) readEnvironment(unlock bool) tea.Cmd {
	e := m.env
	e.pending = envListing
	if unlock {
		e.pending = envUnlocking
	}
	m.generation++
	api, loc, gen := m.api, m.loc, m.generation
	return func() tea.Msg {
		var keys []string
		var values map[string]*string
		r := envResult{gen: gen, problem: "键名读取失败，请按 r 刷新"}
		ctx := context.Background()
		if unlock {
			r.problem = "解锁失败，请核对项目及服务版本后刷新"
			var data struct {
				envMetadata
				Items map[string]*string
			}
			if err := api.do(ctx, "POST", loc.path("runtime/env/reveal"), struct{}{}, &data); err != nil || data.Items == nil || data.ProjectID != loc.project {
				return r
			}
			r.envMetadata, values = data.envMetadata, data.Items
			keys = slices.Sorted(maps.Keys(values))
		} else {
			var data struct {
				envMetadata
				Items []string
			}
			if err := api.do(ctx, "GET", loc.path("runtime/env"), nil, &data); err != nil || data.Items == nil || data.ProjectID != "" && data.ProjectID != loc.project {
				return r
			}
			r.envMetadata, keys = data.envMetadata, data.Items
			slices.Sort(keys)
		}
		if r.Revision <= 0 || r.Active != "" && validID(r.Active) != nil {
			return r
		}
		r.ProfileKeys = slices.DeleteFunc(r.ProfileKeys, func(key string) bool {
			return !overviewEnvKey.MatchString(key)
		})
		for i, key := range keys {
			if !overviewEnvKey.MatchString(key) || i > 0 && key == keys[i-1] {
				return r
			}
			row := envEntry{Key: key}
			if unlock {
				if values[key] == nil {
					return r
				}
				row.Value = *values[key]
			}
			r.rows = append(r.rows, row)
		}
		r.problem = ""
		return r
	}
}

// Keep values out of the generic action, retry and result paths. Only the
// command captures the payload. Its receipt carries keys and revision only.
func (m *model) writeEnvironment(op, name string, value any) tea.Cmd {
	e := m.env
	if e.uncertain {
		e.notice = "结果待核实，请先刷新，勿重复提交"
		return nil
	}
	if m.data.status.Status == "frozen" {
		e.notice = "项目已冻结，无法保存"
		return nil
	}
	if e.Revision <= 0 || e.project != m.loc.project || e.project != m.data.status.ID ||
		(op == "env.replace" && !e.unlocked) || (op != "env.replace" && !e.legacy) {
		e.notice = "项目或版本已变化，请重新打开"
		return nil
	}
	body := map[string]any{"op": op, "revision": e.Revision}
	if name != "" {
		body["name"] = name
	}
	if op != "env.unset" {
		body["value"] = value
	}
	e.pending, e.visible = envSaving, false
	m.generation++
	api, path := m.api, m.loc.path("runtime")
	r := envResult{gen: m.generation, envMetadata: e.envMetadata}
	for _, row := range e.rows {
		if row.Key != name {
			r.rows = append(r.rows, envEntry{Key: row.Key})
		}
	}
	if op == "env.set" {
		r.rows = append(r.rows, envEntry{Key: name})
	}
	slices.SortFunc(r.rows, compareEnvKeys)
	return func() tea.Msg {
		var ack struct {
			OK       bool
			Revision int64
		}
		err := api.do(context.Background(), "POST", path, body, &ack)
		if err == nil && ack.OK && ack.Revision >= r.Revision {
			r.Revision = ack.Revision
			return r
		}
		// Never display a response body or transport error here.
		resp, _ := err.(responseError)
		switch resp.status {
		case http.StatusConflict:
			r.problem = "项目忙碌或版本冲突，已保留草稿"
		case http.StatusBadRequest, http.StatusRequestEntityTooLarge:
			r.problem = "保存被拒，请检查变量、引用和大小"
		default:
			r.problem, r.uncertain = "结果未知，请先刷新核实", true
		}
		return r
	}
}
