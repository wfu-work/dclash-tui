package tui

import (
	"context"
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
)

func (a *App) updateSettingsKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "c":
		return a, func() tea.Msg {
			chk, err := a.backend.KernelCheck(context.Background())
			if err != nil {
				return actionResultMsg{err: err}
			}
			cur := nonEmptyOr(chk.CurrentVersion, "未安装")
			if chk.UpdateAvailable {
				return actionResultMsg{toast: fmt.Sprintf("发现新内核: %s -> %s (按 [U] 一键升级)", cur, chk.LatestVersion)}
			}
			return actionResultMsg{toast: fmt.Sprintf("内核已是最新版本: %s", cur)}
		}
	case "U":
		if !a.guardAdmin() {
			return a, nil
		}
		return a, func() tea.Msg {
			resp, err := a.backend.KernelUpgrade(context.Background())
			if err != nil {
				return actionResultMsg{err: err}
			}
			if !resp.Upgraded {
				return actionResultMsg{toast: fmt.Sprintf("当前内核 %s 已是最新版本", resp.CurrentVersion), refresh: true}
			}
			return actionResultMsg{toast: fmt.Sprintf("内核已安装/升级至 %s", resp.CurrentVersion), refresh: true}
		}
	case "i":
		if !a.guardAdmin() {
			return a, nil
		}
		a.openInputModal("离线导入 Mihomo 内核二进制 / .gz", "/tmp/mihomo-linux-amd64-compatible-v1.19.1.gz", "导入后将自动校验 `-v` 并切换激活", InputImportKernel)
		return a, nil
	case "b":
		if !a.guardAdmin() {
			return a, nil
		}
		return a, func() tea.Msg {
			err := a.backend.KernelRollback(context.Background())
			return actionResultMsg{toast: "已回滚 Mihomo 内核版本", err: err, refresh: true}
		}
	case "g":
		if !a.guardAdmin() {
			return a, nil
		}
		return a, func() tea.Msg {
			_, err := a.backend.GeoDataUpdate(context.Background())
			return actionResultMsg{toast: "GeoIP / GeoSite 已更新", err: err, refresh: true}
		}
	case "o":
		return a, a.launchOverrideEditor()
	}
	return a, nil
}

func (a *App) viewSettings() string {
	var b strings.Builder
	rootTag := ""
	if !a.isAdmin() {
		rootTag = " " + a.styles.badgeRoot.Render("[需 root]")
	}
	fmt.Fprintf(&b, "%s%s\n\n", a.styles.title.Render("设置 · 内核 / GeoData / 覆写 / 操作员"), rootTag)

	fmt.Fprintf(&b, "监听端口: mixed=%d | redir=%d | tproxy=%d | dns=%d | ctrl=127.0.0.1:%d\n",
		a.status.MixedPort, a.status.RedirPort, a.status.TProxyPort, a.status.DNSPort, a.status.ControllerPort)
	fmt.Fprintf(&b, "允许局域网: %v | 定时更新: %d 分钟 | 镜像源: %s\n\n",
		a.status.AllowLAN, a.status.AutoUpdateMin, nonEmptyOr(a.status.MirrorURL, "(直连/自动镜像回退)"))

	fmt.Fprintf(&b, "Mihomo 内核 [c 检查 / U 一键安装升级 / i 离线导入 / b 回滚]: ")
	if len(a.kernels) == 0 {
		b.WriteString(a.styles.warn.Render("未安装（STANDBY）\n"))
	} else {
		var ks []string
		for _, k := range a.kernels {
			if k.Active {
				ks = append(ks, "*"+k.Version)
			} else {
				ks = append(ks, k.Version)
			}
		}
		b.WriteString(strings.Join(ks, ", ") + "\n")
	}

	fmt.Fprintf(&b, "GeoData [g 在线更新]: GeoIP=%v (%s) | GeoSite=%v (%s)\n",
		a.status.GeoData.GeoIPPresent, formatBytes(a.status.GeoData.GeoIPSize),
		a.status.GeoData.GeoSitePresent, formatBytes(a.status.GeoData.GeoSiteSize))
	fmt.Fprintf(&b, "本地覆写 [o 使用 $EDITOR 编辑]: %s\n", nonEmptyOr(a.override.Path, "/etc/dclash/override.yaml"))
	fmt.Fprintf(&b, "操作员组 (dclash-ops): %s", nonEmptyOr(strings.Join(a.operators, ", "), "(仅 root)"))

	return a.styles.card.Width(a.width - 2).Render(clampLines(b.String(), a.width-6))
}

func nonEmptyOr(s, fallback string) string {
	if strings.TrimSpace(s) == "" {
		return fallback
	}
	return s
}
