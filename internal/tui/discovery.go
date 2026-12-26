package tui

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"alwayson/internal/core"
	tea "charm.land/bubbletea/v2"
)

const quotaTitle = "实时额度"

type discoveryView struct {
	id       uint64
	cancel   context.CancelFunc
	open     func([]core.Capability) tea.Cmd
	back     func() tea.Cmd
	reload   func() tea.Cmd
	provider string
	noModels bool
}
type discoveryResult struct {
	id   uint64
	kind string
	data []core.Capability
	err  error
}

// Only explicit actions run discovery. The ordinary two-second refresh keeps
// using GET /health, which never spawns a CLI.
func (m *model) withAgents(open func() tea.Cmd) tea.Cmd {
	if !m.data.discovery || !m.data.tunable {
		return open()
	}
	return m.discover("agents", "", func(data []core.Capability) tea.Cmd {
		m.data.agents = nil
		for _, c := range data {
			m.data.agents = append(m.data.agents, c.AgentInfo)
		}
		return open()
	})
}
func (m *model) discover(kind, provider string, open func([]core.Capability) tea.Cmd) tea.Cmd {
	m.stopDiscovery()
	ctx, cancel := context.WithTimeout(context.Background(), 24*time.Second)
	m.live.cancel, m.live.open = cancel, open
	m.live.provider = provider
	path := "/agents"
	if kind != "agents" {
		path += "/" + kind
	}
	if provider != "" {
		path += "?provider=" + url.QueryEscape(provider)
	}
	id := m.live.id
	api := m.api
	api.http = &http.Client{Timeout: 24 * time.Second, Transport: api.http.Transport, CheckRedirect: api.http.CheckRedirect}
	if kind == "quota" {
		m.show(quotaTitle, func(int) string { return "正在读取 Codex 和 agy 的额度…" })
	}
	return func() tea.Msg {
		v := discoveryResult{id: id, kind: kind}
		v.err = api.do(ctx, "GET", path, nil, &v.data)
		return v
	}
}
func (m *model) stopDiscovery() {
	if m.live.cancel != nil {
		m.live.cancel()
	}
	m.live.cancel = nil
	m.live.open = nil
	m.live.id++
}
func (m *model) discovered(v discoveryResult) tea.Cmd {
	if m.live.cancel == nil || v.id != m.live.id {
		return nil
	}
	open := m.live.open
	m.stopDiscovery()
	if v.err != nil {
		title := "读取底座失败"
		if v.kind == "quota" {
			title = quotaTitle
		}
		m.show(title, func(int) string { return "无法读取实时数据，请检查服务连接并重试。" })
		return nil
	}
	if v.kind == "quota" {
		m.show(quotaTitle, func(w int) string { return quotaView(v.data, w) })
		return nil
	}
	return open(v.data)
}

func quotaView(rows []core.Capability, width int) string {
	var lines []string
	for _, c := range rows {
		label := one(c.Name)
		switch c.Name {
		case "codex":
			label = "Codex"
		case "agy":
			label = "agy"
		}
		if len(lines) > 0 {
			lines = append(lines, "")
		}
		heading := label
		if !c.CheckedAt.IsZero() {
			heading += "  ·  " + c.CheckedAt.Local().Format("15:04:05")
		}
		lines = append(lines, heading)
		if len(c.Quotas) == 0 {
			hint := "未取得额度，请检查登录和网络"
			switch c.Status {
			case "timeout":
				hint = "读取超时，按 r 重试"
			case "missing":
				hint = "未安装 CLI"
			case "unsupported":
				hint = "底座未提供额度接口"
			}
			lines = append(lines, fieldBlock("状态", hint, width))
			continue
		}
		var names []string
		groups := map[string]map[string]core.QuotaWindow{}
		for _, q := range c.Quotas {
			if groups[q.Group] == nil {
				names = append(names, q.Group)
				groups[q.Group] = map[string]core.QuotaWindow{}
			}
			groups[q.Group][q.Window] = q
		}
		for _, name := range names {
			if name != "" && name != c.Name {
				lines = append(lines, fieldBlock("模型组", one(name), width))
			}
			for _, k := range []string{"5h", "weekly"} {
				key := "5 小时"
				if k == "weekly" {
					key = "每周"
				}
				text := "未上报"
				if q, ok := groups[name][k]; ok {
					reset := "重置时间未上报"
					if q.ResetsAt != nil {
						reset = stamp(*q.ResetsAt) + " 重置"
					}
					percent := fmt.Sprintf("%5.1f%%", q.Remaining)
					if q.Remaining > 0 && q.Remaining < 0.05 {
						percent = " <0.1%"
					}
					text = "剩余  " + percent + "   ·   " + reset
				}
				lines = append(lines, fieldBlock(key, text, width))
			}
		}
	}
	if len(lines) == 0 {
		return "没有可读取的额度"
	}
	return strings.Join(lines, "\n")
}
