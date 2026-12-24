package tui

import (
	"fmt"
	"strings"
)

func (a *App) viewModes() string {
	w := a.width - 2
	rootTag := ""
	if !a.isAdmin() {
		rootTag = " " + a.styles.badgeRoot.Render("[需 root]")
	}

	var b strings.Builder
	fmt.Fprintf(&b, "%s%s\n\n", a.styles.title.Render("代理模式控制中心"), rootTag)

	// 1. Routing mode
	fmt.Fprintf(&b, "1) 路由模式 [m]: %s  (规则 / 全局 / 直连，对全部三大代理同时生效)\n\n",
		a.styles.accent.Render(modeLabel(a.status.Mode)))

	// 2. CLI / Shell / yum / git
	yumWarn := ""
	if a.status.Env.YumExternalConflict {
		yumWarn = " " + a.styles.warn.Render("[yum.conf 存在外部 proxy= 冲突]")
	}
	fmt.Fprintf(&b, "2) 命令行拉包代理: %s Profile [E] | %s yum [Y] | %s git [G] | [n] 添加 no_proxy%s\n",
		checkMark(a.status.Env.Enabled), checkMark(a.status.Env.YumEnabled), checkMark(a.status.Env.GitEnabled), yumWarn)
	fmt.Fprintf(&b, "   当前终端生效: eval \"$(dclash env shell-on)\"  |  白名单: %s\n\n",
		clampLines(strings.Join(a.status.Env.NoProxy, ","), max(20, w-46)))

	// 3. Docker pull proxy
	dkState := a.styles.muted.Render("未启用")
	if a.status.Docker.Enabled {
		if a.status.Docker.RestartRequired {
			dkState = a.styles.warn.Render("已写 drop-in，待二次确认重启 dockerd [R]")
		} else {
			dkState = a.styles.ok.Render("已启用并生效")
		}
	}
	fmt.Fprintf(&b, "3) Docker 拉镜像代理 [D]: %s | [R] 重启确认 | [N] 添加私有仓库\n", dkState)
	fmt.Fprintf(&b, "   运行中容器: %d | live-restore: %v | NO_PROXY: %s\n\n",
		a.status.Docker.RunningContainers, a.status.Docker.LiveRestore,
		clampLines(strings.Join(a.status.Docker.NoProxy, ","), max(20, w-50)))

	// 4. Host transparent proxy
	tpState := a.styles.muted.Render("OFF")
	switch a.status.TProxy.State {
	case "active":
		tpState = a.styles.ok.Render("ACTIVE (" + a.status.TProxy.Engine + ")")
	case "suspended_fail_open":
		tpState = a.styles.danger.Render("SUSPENDED_FAIL_OPEN (保底直连中)")
	case "pending_confirm":
		tpState = a.styles.warn.Render("PENDING_CONFIRM (30s 倒计时)")
	}
	fmt.Fprintf(&b, "4) 整机透明代理 [T]: %s | SSH 保护端口: %v | Fail-Open + 开机自恢复\n",
		tpState, a.status.TProxy.SSHPorts)
	if len(a.tproxyRule) > 0 {
		fmt.Fprintf(&b, "   规则快照: %s", clampLines(a.tproxyRule[0], max(20, w-16)))
	}

	return a.styles.card.Width(w).Render(clampLines(strings.TrimRight(b.String(), "\n"), w-4))
}
