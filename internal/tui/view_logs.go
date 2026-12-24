package tui

import (
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
)

func (a *App) updateLogsKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "p":
		a.logPaused = !a.logPaused
		a.toast = fmt.Sprintf("日志暂停: %v", a.logPaused)
	case "s":
		switch a.logSource {
		case "all":
			a.logSource = "mihomo"
		case "mihomo":
			a.logSource = "daemon"
		default:
			a.logSource = "all"
		}
		a.toast = "日志来源: " + a.logSource
	case "l":
		switch a.logLevel {
		case "all":
			a.logLevel = "info"
		case "info":
			a.logLevel = "warn"
		case "warn":
			a.logLevel = "error"
		default:
			a.logLevel = "all"
		}
		a.toast = "日志级别: " + a.logLevel
	}
	return a, nil
}

func (a *App) viewLogs() string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s  来源=%s | 级别=%s | 暂停=%v\n\n",
		a.styles.title.Render("实时日志"), a.logSource, a.logLevel, a.logPaused)

	maxRows := max(6, a.height-10)
	shown := 0
	for i := len(a.logs) - 1; i >= 0 && shown < maxRows; i-- {
		entry := a.logs[i]
		if a.logSource != "all" && entry.Source != a.logSource {
			continue
		}
		if a.logLevel != "all" && entry.Level != a.logLevel {
			continue
		}
		lvl := strings.ToUpper(entry.Level)
		line := fmt.Sprintf("%s [%-6s] [%-5s] %s",
			entry.Time.Local().Format("15:04:05"), entry.Source, lvl, entry.Message)
		b.WriteString(clampLines(line, a.width-6) + "\n")
		shown++
	}
	if shown == 0 {
		b.WriteString(a.styles.muted.Render("暂无匹配日志"))
	}
	return a.styles.card.Width(a.width - 2).Render(strings.TrimRight(b.String(), "\n"))
}
