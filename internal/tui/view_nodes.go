package tui

import (
	"context"
	"fmt"
	"sort"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
)

func (a *App) currentGroupNodes() (string, []string) {
	if len(a.groupNames) == 0 || a.groupIdx >= len(a.groupNames) {
		return "", nil
	}
	gName := a.groupNames[a.groupIdx]
	grp := a.proxies[gName]
	nodes := append([]string(nil), grp.All...)
	if a.sortDelay {
		sort.SliceStable(nodes, func(i, j int) bool {
			di := a.nodeDelay(nodes[i])
			dj := a.nodeDelay(nodes[j])
			if di <= 0 {
				di = 999999
			}
			if dj <= 0 {
				dj = 999999
			}
			return di < dj
		})
	}
	return gName, nodes
}

func (a *App) nodeDelay(name string) int {
	p := a.proxies[name]
	if len(p.History) == 0 {
		return 0
	}
	return p.History[len(p.History)-1].Delay
}

func (a *App) updateNodesKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	gName, nodes := a.currentGroupNodes()
	switch msg.String() {
	case "h", "left":
		if a.groupIdx > 0 {
			a.groupIdx--
			a.nodeIdx = 0
		}
	case "l", "right":
		if a.groupIdx < len(a.groupNames)-1 {
			a.groupIdx++
			a.nodeIdx = 0
		}
	case "j", "down":
		if a.nodeIdx < len(nodes)-1 {
			a.nodeIdx++
		}
	case "k", "up":
		if a.nodeIdx > 0 {
			a.nodeIdx--
		}
	case "s":
		a.sortDelay = !a.sortDelay
		a.toast = fmt.Sprintf("延迟排序: %v", a.sortDelay)
	case "enter":
		if gName != "" && a.nodeIdx < len(nodes) {
			chosen := nodes[a.nodeIdx]
			return a, func() tea.Msg {
				err := a.backend.SelectProxy(context.Background(), gName, chosen)
				return actionResultMsg{toast: fmt.Sprintf("已切换 %s -> %s", gName, chosen), err: err, refresh: true}
			}
		}
	case "t":
		if len(nodes) > 0 && a.nodeIdx < len(nodes) {
			target := nodes[a.nodeIdx]
			return a, func() tea.Msg {
				ms, err := a.backend.TestProxyDelay(context.Background(), target)
				return actionResultMsg{toast: fmt.Sprintf("%s 延迟: %dms", target, ms), err: err, refresh: true}
			}
		}
	}
	return a, nil
}

func (a *App) viewNodes() string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s  (策略组 %d/%d, 延迟排序=%v)\n",
		a.styles.title.Render("节点管理"),
		min(a.groupIdx+1, len(a.groupNames)), len(a.groupNames), a.sortDelay)

	if len(a.groupNames) == 0 {
		b.WriteString(a.styles.muted.Render("暂无策略组（请先激活订阅并启动 Mihomo 内核）"))
		return a.styles.card.Width(a.width - 2).Render(b.String())
	}

	// Render group selector strip.
	var gChips []string
	for i, g := range a.groupNames {
		if i == a.groupIdx {
			gChips = append(gChips, a.styles.tabActive.Render(g))
		} else {
			gChips = append(gChips, a.styles.tabInactive.Render(g))
		}
	}
	b.WriteString(clampLines(strings.Join(gChips, " "), a.width-6) + "\n\n")

	gName, nodes := a.currentGroupNodes()
	activeNode := a.proxies[gName].Now
	maxRows := max(6, a.height-11)
	start := 0
	if a.nodeIdx >= maxRows {
		start = a.nodeIdx - maxRows + 1
	}

	for i := start; i < len(nodes) && i < start+maxRows; i++ {
		n := nodes[i]
		p := a.proxies[n]
		mark := "  "
		if n == activeNode {
			mark = "● "
		}
		delay := a.nodeDelay(n)
		delayStr := a.styles.muted.Render("--")
		if delay > 0 && delay < 150 {
			delayStr = a.styles.ok.Render(fmt.Sprintf("%dms", delay))
		} else if delay >= 150 && delay < 400 {
			delayStr = a.styles.warn.Render(fmt.Sprintf("%dms", delay))
		} else if delay >= 400 {
			delayStr = a.styles.danger.Render(fmt.Sprintf("%dms", delay))
		}
		line := fmt.Sprintf("%s%-26s %-10s %s", mark, n, p.Type, delayStr)
		if i == a.nodeIdx {
			b.WriteString(a.styles.selectedRow.Render(clampLines(line, a.width-6)) + "\n")
		} else {
			b.WriteString(clampLines(line, a.width-6) + "\n")
		}
	}
	return a.styles.card.Width(a.width - 2).Render(strings.TrimRight(b.String(), "\n"))
}
