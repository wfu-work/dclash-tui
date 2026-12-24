package tui

import (
	"fmt"
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"
)

func (a *App) viewOverview() string {
	if a.statusErr != "" {
		return a.styles.card.Width(a.width - 2).Render(
			a.styles.danger.Render("无法连接 dclashd 守护进程") + "\n" + a.statusErr +
				"\n请确认 `systemctl status dclashd` 已启动，或用 `dclash --mock` 本地预览。",
		)
	}

	// Left card: Core + Subscription + Sparkline
	kernelLine := a.styles.danger.Render("● 离线")
	if a.status.Standby {
		kernelLine = a.styles.warn.Render("● 待命 (STANDBY，请先导入内核)")
	} else if a.status.MihomoRunning {
		kernelLine = a.styles.ok.Render("● 运行中 " + a.status.MihomoVersion)
	}

	subLine := a.styles.muted.Render("(未激活订阅)")
	quotaLine := ""
	if a.status.ActiveSub != nil {
		subLine = fmt.Sprintf("%s (%d 节点)", a.status.ActiveSub.Name, a.status.ActiveSub.NodeCount)
		if u := a.status.ActiveSub.Userinfo; u != nil && u.Total > 0 {
			used := u.Upload + u.Download
			rem := u.Total - used
			if rem < 0 {
				rem = 0
			}
			exp := ""
			if u.Expire > 0 {
				exp = " | 到期 " + time.Unix(u.Expire, 0).Format("2006-01-02")
			}
			quotaLine = fmt.Sprintf("余量: %s / %s%s", formatBytes(rem), formatBytes(u.Total), exp)
		}
	}

	curNode := "-"
	if len(a.groupNames) > 0 {
		g := a.proxies[a.groupNames[0]]
		curNode = fmt.Sprintf("%s -> %s", g.Name, g.Now)
	}

	var left strings.Builder
	fmt.Fprintf(&left, "%s\n", a.styles.title.Render("概览 · 运行状态"))
	fmt.Fprintf(&left, "内核: %s\n", kernelLine)
	fmt.Fprintf(&left, "端口: mixed :%d | redir :%d | dns :%d\n", a.status.MixedPort, a.status.RedirPort, a.status.DNSPort)
	fmt.Fprintf(&left, "订阅: %s\n", subLine)
	if quotaLine != "" {
		fmt.Fprintf(&left, "%s\n", a.styles.accent.Render(quotaLine))
	}
	fmt.Fprintf(&left, "节点: %s\n", curNode)
	fmt.Fprintf(&left, "速率: ↑%s ↓%s\n", formatRate(a.trafficUp), formatRate(a.trafficDown))
	fmt.Fprintf(&left, "趋势: %s", a.styles.ok.Render(renderSparkline(a.downHistory, max(16, a.width/2-12))))

	// Right card: Routing Mode + 3 Proxy Modes
	rootTag := ""
	if !a.isAdmin() {
		rootTag = " " + a.styles.badgeRoot.Render("[需 root]")
	}
	var right strings.Builder
	fmt.Fprintf(&right, "%s%s\n", a.styles.title.Render("三大代理模式与路由"), rootTag)
	fmt.Fprintf(&right, "路由模式 [m]: %s  (规则/全局/直连)\n", a.styles.accent.Render(modeLabel(a.status.Mode)))
	fmt.Fprintf(&right, "%s 命令行代理 [E]: profile=%v yum=%v git=%v\n",
		checkMark(a.status.Env.Enabled), a.status.Env.ProfileActive, a.status.Env.YumActive, a.status.Env.GitEnabled)

	dkDesc := "未启用"
	if a.status.Docker.Enabled {
		if a.status.Docker.RestartRequired {
			dkDesc = a.styles.warn.Render("待重启 dockerd")
		} else {
			dkDesc = a.styles.ok.Render("已生效")
		}
	}
	fmt.Fprintf(&right, "%s Docker 拉镜像 [D]: %s (容器:%d)\n", checkMark(a.status.Docker.Enabled), dkDesc, a.status.Docker.RunningContainers)

	tpDesc := a.styles.muted.Render("已关闭")
	switch a.status.TProxy.State {
	case "active":
		tpDesc = a.styles.ok.Render("运行中 (" + a.status.TProxy.Engine + ")")
	case "suspended_fail_open":
		tpDesc = a.styles.danger.Render("Fail-Open 降级直连")
	case "pending_confirm":
		tpDesc = a.styles.warn.Render("等待 30s 确认")
	}
	fmt.Fprintf(&right, "%s 整机透明代理 [T]: %s\n", checkMark(a.status.TProxy.State == "active"), tpDesc)
	fmt.Fprintf(&right, "权限角色: %s", a.status.Role)

	if a.width >= 100 {
		colW := (a.width - 4) / 2
		leftBox := a.styles.card.Width(colW).Render(clampLines(left.String(), colW-4))
		rightBox := a.styles.card.Width(a.width - colW - 4).Render(clampLines(right.String(), a.width-colW-8))
		return lipgloss.JoinHorizontal(lipgloss.Top, leftBox, rightBox)
	}
	w := a.width - 2
	return lipgloss.JoinVertical(lipgloss.Left,
		a.styles.card.Width(w).Render(clampLines(left.String(), w-4)),
		a.styles.card.Width(w).Render(clampLines(right.String(), w-4)),
	)
}

func checkMark(on bool) string {
	if on {
		return "[✓]"
	}
	return "[ ]"
}
