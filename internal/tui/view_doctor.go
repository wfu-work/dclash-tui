package tui

import (
	"fmt"
	"strings"
)

func (a *App) viewDoctor() string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s  OK=%d  WARN=%d  FAIL=%d  (按 [r] 重新体检)\n\n",
		a.styles.title.Render("系统与网络体检 (Doctor)"),
		a.doctorRep.OKCount, a.doctorRep.WarnCount, a.doctorRep.FailCount)

	if len(a.doctorRep.Checks) == 0 {
		b.WriteString(a.styles.muted.Render("正在采集体检项，或按 [r] 手动执行..."))
		return a.styles.card.Width(a.width - 2).Render(b.String())
	}

	maxRows := max(6, a.height-10)
	lines := 0
	for _, c := range a.doctorRep.Checks {
		if lines >= maxRows {
			break
		}
		badge := a.styles.ok.Render("[OK]  ")
		switch c.Status {
		case "WARN":
			badge = a.styles.warn.Render("[WARN]")
		case "FAIL":
			badge = a.styles.danger.Render("[FAIL]")
		}
		line := fmt.Sprintf("%s [%s] %s: %s", badge, c.Category, c.Name, c.Detail)
		b.WriteString(clampLines(line, a.width-6) + "\n")
		lines++
		if c.Remediation != "" && lines < maxRows {
			rem := "       -> " + c.Remediation
			b.WriteString(a.styles.muted.Render(clampLines(rem, a.width-6)) + "\n")
			lines++
		}
	}
	return a.styles.card.Width(a.width - 2).Render(strings.TrimRight(b.String(), "\n"))
}
