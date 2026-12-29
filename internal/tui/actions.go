package tui

// The key is a private action token understood by the page controller.
type cursorAction struct{ label, key string }

func (m *model) cursorActions() []cursorAction {
	var out []cursorAction
	add := func(label, key string) { out = append(out, cursorAction{label, key}) }
	back := func() { add("返回", "esc") }
	refresh := func() { add("刷新", "r") }
	if m.busy {
		return nil
	}
	if e := m.env; e != nil {
		switch {
		case e.confirm != "":
			add("取消", "esc")
			add("确认", "y")
		case e.pending != "":
			back()
		case e.form != nil:
			if e.form.mode == envBulk {
				add("应用草稿", "ctrl+d")
			} else {
				add("下一步", "enter")
				add("切换字段", "tab")
				add("换行", "ctrl+j")
				add("显示 / 隐藏", "ctrl+o")
			}
			add("保存", "ctrl+s")
			add("清空", "ctrl+u")
			back()
		default:
			if !e.unlocked && !e.legacy {
				add("解锁", "enter")
			} else {
				add("新增", "n")
				if len(e.rows) > 0 {
					add("编辑", "enter")
					if !e.legacy {
						if e.visible {
							add("隐藏", "v")
						} else {
							add("显示", "v")
						}
					}
					add("删除", "d")
				}
				if !e.legacy {
					add("保存", "s")
					add("批量编辑", "b")
				}
			}
			refresh()
			back()
		}
		return out
	}
	if m.retry != nil {
		return []cursorAction{{"重试", "r"}, {"放弃", "esc"}}
	}
	if m.live.cancel != nil || m.history.searching {
		return []cursorAction{{"返回", "esc"}}
	}
	if m.title != "" {
		back()
		if m.logs == nil {
			if m.title == quotaTitle || m.title == overviewTitle {
				add("重新读取", "r")
			}
			if m.title == overviewTitle && m.data.environment != 0 {
				add("环境变量", "e")
			}
			if m.title == taskDetailTitle {
				add("问题", "2")
				if m.selectedTaskWaitsForWakeup() {
					add("查看唤醒", "3")
				}
			}
			if m.loc.page == runs && m.data.hasTasks {
				add("任务", "7")
			}
		}
		return out
	}
	if l := m.logs; l != nil {
		if len(l.items) > 0 {
			add("详情", "enter")
		}
		if l.errorsOnly {
			add("全部等级", "e")
		} else {
			add("只看错误", "e")
		}
		if l.more {
			add("更早", "b")
		}
		if m.data.projectLogs() && m.data.hasSystemLogs {
			add("切换范围", "tab")
		}
		refresh()
		back()
		return out
	}
	if m.images.picker != nil {
		return []cursorAction{{"打开", "enter"}, {"多选", "space"}, {"确认", "ctrl+o"}, {"取消", "esc"}}
	}
	if m.composing {
		if m.activeChatRun() != "" {
			add("之后发送", "enter")
			add("插话", "chat-steer")
		} else {
			add("发送", "enter")
		}
		if m.loc.page == chatView {
			if m.data.tunable {
				add("会话配置", "ctrl+g")
			}
			if m.data.images {
				add("选择图片", "ctrl+o")
				add("粘贴截图", "ctrl+v")
				if len(m.images.files) > 0 {
					add("移除图片", "ctrl+x")
				}
			}
		}
		add("取消", "esc")
		return out
	}
	if !m.ready {
		return []cursorAction{{"刷新", "r"}}
	}
	if len(m.data.projects) == 0 {
		return []cursorAction{{"新建项目", "n"}, {"刷新", "r"}}
	}
	data := m.data
	i := m.grid.Cursor()
	has := i >= 0 && i < len(m.keys)
	switch m.loc.page {
	case dashboard:
		if data.chat {
			add("新对话", "c")
			add("继续会话", "enter")
		} else {
			add("打开对话", "1")
		}
		add("新建项目", "n")
		if data.hasOverview {
			add("项目摘要", "o")
		}
		if data.workspaces {
			add("工作区", "b")
		}
		if data.environment != 0 {
			add("环境变量", "e")
		}
		if data.logsAvailable() {
			add("日志", "l")
		}
		if data.discovery {
			add("额度", "u")
		}
	case projects, threads:
		if has {
			add("打开", "enter")
		}
		if m.loc.page == projects {
			add("新建项目", "n")
		} else {
			add("新建线程", "n")
		}
	case sessionList:
		if len(m.history.visible) > 0 {
			add("继续", "enter")
			add("详情", "space")
		}
		add("新对话", "n")
		add("搜索", "/")
		add("切换范围", "tab")
		back()
		return out
	case chat, chatView:
		add("写消息", "enter")
		if m.loc.page == chatView {
			if len(m.chatQueue()) > 0 {
				add("撤回", "queue-cancel")
				if m.activeChatRun() != "" {
					add("立即发送", "queue-now")
				}
			}
			add("新对话", "n")
			add("会话配置", "g")
			if m.rawChat {
				add("预览", "m")
			} else {
				add("原文", "m")
			}
			if data.images {
				add("看图", "v")
			}
			if data.hasWakeups {
				add("查看跟进", "w")
			}
		} else if data.model == "demo" {
			add("报价演示", "d")
		}
		add("回答", "a")
	case questions:
		if has {
			add("回答 / 详情", "enter")
			if data.questions[i].State == "open" {
				add("关闭", "x")
			}
		}
	case timers:
		if has {
			add("详情", "enter")
		}
		add("新建定时", "n")
		if data.hasWakeups {
			add("任务跟进", "w")
			if data.hasSubscriptions {
				add("新建订阅", "b")
			}
			if m.wakeThread != "" {
				add("全部规则", "f")
			}
			if has && i < len(data.wakeups) {
				add("回执历史", "v")
				add("复核", "!")
				add("截止时间", "e")
				if m.subscriptionSelected() {
					add("暂停 / 恢复", "p")
				}
			}
		}
		if has {
			add("取消", "x")
		}
	case tasks, readyTasks:
		if has {
			add("详情", "enter")
		}
		add("新建任务", "n")
		if m.loc.page == tasks {
			add("只看可领", "f")
		} else {
			add("查看全部", "f")
		}
		if has {
			for _, a := range taskActions(data.tasks[i]) {
				add(a.label, a.key)
			}
			if m.selectedTaskWaitsForWakeup() {
				add("查看唤醒", "3")
			}
		}
	case files, outbox:
		if has {
			add("详情", "enter")
		}
	case runs:
		if has {
			add("详情", "enter")
			if r := data.runs[i]; runNeedsRetry(r) && r.TaskID == "" {
				add("重试", "y")
			}
		}
	case work:
		if has {
			add("详情", "enter")
		}
		add("新建分段", "n")
		if has {
			if data.tunable {
				add("执行配置", "g")
			}
			add("取消", "x")
			add("重试", "y")
		}
	}
	if m.loc.page == dashboard || m.loc.page == chat || m.loc.page == runs {
		if data.tunable {
			add("项目配置", "g")
		}
		if data.status.Status == "paused" {
			add("恢复项目", "s")
		} else {
			add("暂停项目", "s")
		}
	}
	refresh()
	if m.loc.page != dashboard {
		back()
	}
	return out
}
