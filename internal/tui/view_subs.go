package tui

import (
	"context"
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
)

func (a *App) updateSubsKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "j", "down":
		if a.subIdx < len(a.subs)-1 {
			a.subIdx++
		}
	case "k", "up":
		if a.subIdx > 0 {
			a.subIdx--
		}
	case "a":
		if !a.guardAdmin() {
			return a, nil
		}
		a.openInputModal("添加 Clash / 轻梭订阅 URL", "https://your-panel/sub/token", "拉取后会校验 YAML 并自动热切换激活", InputAddSubURL)
		return a, nil
	case "u":
		if len(a.subs) > 0 && a.subIdx < len(a.subs) {
			id := a.subs[a.subIdx].ID
			return a, func() tea.Msg {
				meta, err := a.backend.UpdateSub(context.Background(), id)
				return actionResultMsg{toast: "已更新订阅: " + meta.Name, err: err, refresh: true}
			}
		}
	case "enter":
		if !a.guardAdmin() {
			return a, nil
		}
		if len(a.subs) > 0 && a.subIdx < len(a.subs) {
			id := a.subs[a.subIdx].ID
			return a, func() tea.Msg {
				err := a.backend.UseSub(context.Background(), id)
				return actionResultMsg{toast: "已校验并切换激活订阅: " + id, err: err, refresh: true}
			}
		}
	case "b":
		if !a.guardAdmin() {
			return a, nil
		}
		return a, func() tea.Msg {
			err := a.backend.RollbackSub(context.Background())
			return actionResultMsg{toast: "已回滚至上次可用配置 (LKG)", err: err, refresh: true}
		}
	case "d":
		if !a.guardAdmin() {
			return a, nil
		}
		if len(a.subs) > 0 && a.subIdx < len(a.subs) {
			id := a.subs[a.subIdx].ID
			return a, func() tea.Msg {
				err := a.backend.DeleteSub(context.Background(), id)
				return actionResultMsg{toast: "已删除订阅: " + id, err: err, refresh: true}
			}
		}
	}
	return a, nil
}

func (a *App) viewSubs() string {
	var b strings.Builder
	rootTag := ""
	if !a.isAdmin() {
		rootTag = " " + a.styles.badgeRoot.Render("[增删切需 root]")
	}
	fmt.Fprintf(&b, "%s%s\n\n", a.styles.title.Render("订阅管理 (Clash/Mihomo YAML)"), rootTag)

	if len(a.subs) == 0 {
		b.WriteString(a.styles.muted.Render("暂无订阅，按 [a] 添加订阅链接"))
		return a.styles.card.Width(a.width - 2).Render(b.String())
	}

	for i, s := range a.subs {
		mark := "  "
		if s.ID == a.activeSub {
			mark = "● "
		}
		quota := ""
		if s.Userinfo != nil && s.Userinfo.Total > 0 {
			rem := max(int64(0), s.Userinfo.Total-(s.Userinfo.Upload+s.Userinfo.Download))
			quota = fmt.Sprintf(" 余:%s", formatBytes(rem))
		}
		line := fmt.Sprintf("%s%-18s 节点:%-3d%s 更新:%s", mark, s.Name, s.NodeCount, quota, s.UpdatedAt.Local().Format("01-02 15:04"))
		if i == a.subIdx {
			b.WriteString(a.styles.selectedRow.Render(clampLines(line, a.width-6)) + "\n")
		} else {
			b.WriteString(clampLines(line, a.width-6) + "\n")
		}
	}
	return a.styles.card.Width(a.width - 2).Render(strings.TrimRight(b.String(), "\n"))
}
