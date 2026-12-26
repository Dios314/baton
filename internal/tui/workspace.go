package tui

import (
	"context"
	"net"
	"net/url"
	"os"
	"path/filepath"

	tea "charm.land/bubbletea/v2"
	"charm.land/huh/v2"
)

func (c client) localServer() bool {
	u, err := url.Parse(c.base)
	return err == nil && (net.ParseIP(u.Hostname()).IsLoopback() || u.Hostname() == "localhost")
}

// Look up the starting directory once. Subsequent polling keeps the operator's selection.
func (c client) here(ctx context.Context) (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	if filepath.Dir(dir) == dir {
		return "", nil
	}
	var binding struct {
		Project string `json:"project_id"`
	}
	err = c.do(ctx, "GET", "/workspace?path="+url.QueryEscape(dir), nil, &binding)
	return binding.Project, err
}

func (m *model) configureWorkspace() tea.Cmd {
	if !m.data.workspaces || m.loc.project == "" {
		m.notice = "当前服务未启用本机工作区"
		return nil
	}
	id := m.loc.project
	endpoint := m.loc.path("workspace")
	if m.data.workspace != "" {
		return m.confirm("解除 "+one(id)+" 与 "+one(m.data.workspace)+" 的绑定？保留项目记录和目录文件。", func() tea.Cmd {
			return m.send(action{"DELETE", endpoint, nil, m.loc, "已解除绑定，保留了目录文件"})
		})
	}
	dir, err := os.Getwd()
	if err != nil {
		m.notice = one(err.Error())
		return nil
	}
	var ok bool
	g := huh.NewGroup(field("项目目录", &dir), huh.NewConfirm().Title("允许 Agent 和 Bash 直接读写这个目录？").Affirmative("绑定").Negative("取消").Value(&ok)).Title("绑定工作区 · " + one(id))
	return m.dialog([]*huh.Group{g}, func() tea.Cmd {
		if !ok {
			return nil
		}
		path, err := filepath.Abs(dir)
		if err != nil {
			m.notice = one(err.Error())
			return nil
		}
		return m.send(action{"PUT", endpoint, map[string]string{"path": path}, m.loc, "已绑定本机目录"})
	})
}
