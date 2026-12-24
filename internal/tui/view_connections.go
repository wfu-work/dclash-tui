package tui

import (
	"context"
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
)

func (a *App) updateConnsKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "j", "down":
		if a.connIdx < len(a.conns.Connections)-1 {
			a.connIdx++
		}
	case "k", "up":
		if a.connIdx > 0 {
			a.connIdx--
		}
	case "p":
		a.connPaused = !a.connPaused
		a.toast = fmt.Sprintf("连接刷新暂停: %v", a.connPaused)
	case "x":
		if len(a.conns.Connections) > 0 && a.connIdx < len(a.conns.Connections) {
			id := a.conns.Connections[a.connIdx].ID
			return a, func() tea.Msg {
				err := a.backend.CloseConnection(context.Background(), id)
				return actionResultMsg{toast: "已关闭连接 " + id, err: err, refresh: true}
			}
		}
	case "X":
		return a, func() tea.Msg {
			err := a.backend.CloseAllConnections(context.Background())
			return actionResultMsg{toast: "已关闭全部活跃连接", err: err, refresh: true}
		}
	}
	return a, nil
}

func (a *App) viewConnections() string {
	var b strings.Builder
	pausedTag := ""
	if a.connPaused {
		pausedTag = " " + a.styles.warn.Render("[已暂停]")
	}
	fmt.Fprintf(&b, "%s  活跃: %d | 总上行: %s | 总下行: %s%s\n\n",
		a.styles.title.Render("实时连接"),
		len(a.conns.Connections), formatBytes(a.conns.UploadTotal), formatBytes(a.conns.DownloadTotal), pausedTag)

	if len(a.conns.Connections) == 0 {
		b.WriteString(a.styles.muted.Render("当前无活跃连接"))
		return a.styles.card.Width(a.width - 2).Render(b.String())
	}

	maxRows := max(6, a.height-10)
	for i := 0; i < len(a.conns.Connections) && i < maxRows; i++ {
		c := a.conns.Connections[i]
		host := c.Metadata.Host
		if host == "" {
			host = c.Metadata.DestinationIP
		}
		chain := "-"
		if len(c.Chains) > 0 {
			chain = c.Chains[0]
		}
		line := fmt.Sprintf("%-24s %-16s ↑%-8s ↓%-8s %s",
			host+":"+c.Metadata.DestinationPort, chain, formatBytes(c.Upload), formatBytes(c.Download), c.Rule)
		if i == a.connIdx {
			b.WriteString(a.styles.selectedRow.Render(clampLines(line, a.width-6)) + "\n")
		} else {
			b.WriteString(clampLines(line, a.width-6) + "\n")
		}
	}
	return a.styles.card.Width(a.width - 2).Render(strings.TrimRight(b.String(), "\n"))
}
