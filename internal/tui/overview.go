package tui

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
)

const overviewTitle = "项目全局摘要"

// Decode only the fields shown here. In particular, never render raw runtime
// configuration, arbitrary response fields or environment assignments.
type projectOverview struct {
	LatestVerification *struct {
		TaskID   string `json:"task_id"`
		Script   string `json:"script_id"`
		State    string `json:"state"`
		ExitCode *int   `json:"exit_code"`
	} `json:"latest_verification"`
	ID            string `json:"project_id"`
	Title         string `json:"title"`
	Status        string `json:"status"`
	Goal          string `json:"goal"`
	Revision      int64  `json:"revision"`
	ActiveProfile string `json:"active_profile"`
	Agent         string `json:"agent"`
	Tasks         struct {
		Total   int `json:"total"`
		Done    int `json:"done"`
		Ready   int `json:"ready"`
		Running int `json:"running"`
		Blocked int `json:"blocked"`
		Waiting int `json:"waiting"`
		Todo    int `json:"todo"`
	} `json:"tasks"`
	OpenQuestions   int        `json:"open_questions"`
	ArmedWakeups    int        `json:"armed_wakeups"`
	ArmedTimers     int        `json:"armed_timers"`
	PendingReceipts int        `json:"pending_receipts"`
	FailedEvents    int        `json:"failed_events"`
	NextAt          *time.Time `json:"next_at,omitempty"`
	EnvKeys         []string   `json:"env_keys"`
	Usage           struct {
		Runs         int   `json:"runs"`
		ReportedRuns int   `json:"reported_runs"`
		Tokens       int64 `json:"tokens"`
	} `json:"usage"`
}

type overviewOpened struct {
	data projectOverview
	err  error
}

func (m *model) openOverview() tea.Cmd {
	if !m.data.hasOverview || m.loc.project == "" {
		return nil
	}
	m.busy = true
	m.generation++ // Discard a dashboard poll started before this request.
	m.loading = false
	api, loc := m.api, m.loc
	return func() tea.Msg {
		var msg overviewOpened
		if err := api.do(context.Background(), "GET", loc.path("overview"), nil, &msg.data); err != nil {
			msg.err = errors.New("项目摘要读取失败，请按 o 重试")
		} else if msg.data.ID != loc.project {
			msg.err = errors.New("摘要项目 ID 不匹配，请刷新")
		}
		return msg
	}
}

var overviewEnvKey = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,63}$`)

func (o projectOverview) detail(width int) string {
	var rows []string
	add := func(label, value string) {
		if strings.TrimSpace(value) == "" {
			value = "—"
		}
		rows = append(rows, fieldBlock(label, value, width))
	}
	add("项目", o.Title)
	add("项目 ID", o.ID)
	add("状态", fmt.Sprintf("%s · 版本 %d", state(o.Status), o.Revision))
	next := "暂无安排"
	if o.NextAt != nil {
		next = o.NextAt.Local().Format(time.DateTime)
	}
	add("下次动作", next)
	t := o.Tasks
	add("任务进度", fmt.Sprintf("共 %d · 已完成 %d · 执行中 %d", t.Total, t.Done, t.Running))
	add("任务队列", fmt.Sprintf("待办 %d · 可领取 %d · 等待中 %d · 阻塞 %d", t.Todo, t.Ready, t.Waiting, t.Blocked))
	add("待处理", fmt.Sprintf("待回答 %d · 待回执 %d · 失败事件 %d", o.OpenQuestions, o.PendingReceipts, o.FailedEvents))
	add("待触发", fmt.Sprintf("唤醒 %d · 定时 %d", o.ArmedWakeups, o.ArmedTimers))
	add("用量", fmt.Sprintf("运行 %d 次 · 已上报 %d 次 · %d Token", o.Usage.Runs, o.Usage.ReportedRuns, o.Usage.Tokens))
	if v := o.LatestVerification; v != nil {
		detail := v.TaskID + " · " + v.Script + " · " + state(v.State)
		if v.ExitCode != nil {
			detail += fmt.Sprintf(" · 退出码 %d", *v.ExitCode)
		}
		add("最近验收", detail)
	}
	add("执行器", o.Agent)
	add("配置档案", o.ActiveProfile)
	var keys []string
	for _, k := range o.EnvKeys {
		if overviewEnvKey.MatchString(k) {
			keys = append(keys, k)
		}
	}
	add("环境键名", strings.Join(keys, "、"))
	add("项目目标", o.Goal)
	return strings.Join(rows, "\n")
}
