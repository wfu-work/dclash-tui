package tui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"sort"
	"strings"
	"time"

	"dclash-tui/internal/config"
	"dclash-tui/internal/mihomo"
	"dclash-tui/internal/sysproxy/tproxy"
	"dclash-tui/internal/version"
	"dclash-tui/pkg/ipc"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

type Tab int

const (
	TabOverview Tab = iota
	TabNodes
	TabSubs
	TabModes
	TabConnections
	TabLogs
	TabDoctor
	TabSettings
)

var tabNames = []string{
	"概览", "节点", "订阅", "代理模式", "连接", "日志", "体检", "设置",
}

// App is the root Bubble Tea model for dclash-tui.
type App struct {
	backend Backend
	styles  themeStyles

	width  int
	height int
	tab    Tab

	status     ipc.StatusResponse
	statusErr  string
	proxies    map[string]mihomo.ProxyItem
	groupNames []string
	groupIdx   int
	nodeIdx    int
	sortDelay  bool
	subs       []config.SubscriptionMeta
	activeSub  string
	subIdx     int
	conns      mihomo.ConnectionSnapshot
	connIdx    int
	connPaused bool
	logs       []ipc.LogEntry
	logSource  string // "all", "mihomo", "daemon"
	logLevel   string // "all", "info", "warn", "error"
	logPaused  bool
	doctorRep  ipc.DoctorReport
	kernels    []ipc.KernelInfo
	operators  []string
	override   ipc.OverrideResponse
	tproxyRule []string

	trafficUp   int64
	trafficDown int64
	downHistory []int64

	modal ModalState
	toast string
}

// NewApp constructs the Bubble Tea TUI application.
func NewApp(backend Backend) *App {
	return &App{
		backend:   backend,
		styles:    defaultStyles(),
		width:     100,
		height:    30,
		tab:       TabOverview,
		logSource: "all",
		logLevel:  "all",
	}
}

// Run starts the fullscreen Bubble Tea TUI (exiting cleanly without stopping background daemon).
func Run(socketPath string, mock bool) error {
	var b Backend
	if mock {
		b = NewMockBackend(ipc.RoleAdmin)
	} else {
		b = NewIPCBackend(socketPath)
	}
	p := tea.NewProgram(NewApp(b), tea.WithAltScreen(), tea.WithMouseCellMotion())
	_, err := p.Run()
	return err
}

func (a *App) Init() tea.Cmd {
	return tea.Batch(
		a.cmdFetchStatus(),
		a.cmdFetchProxies(),
		a.cmdFetchSubs(),
		a.cmdFetchTraffic(),
		a.cmdTick(),
	)
}

func (a *App) cmdTick() tea.Cmd {
	return tea.Tick(time.Second, func(t time.Time) tea.Msg { return tickMsg(t) })
}

func (a *App) cmdFetchStatus() tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		st, err := a.backend.Status(ctx)
		return statusLoadedMsg{status: st, err: err}
	}
}

func (a *App) cmdFetchProxies() tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		p, err := a.backend.GetProxies(ctx)
		return proxiesLoadedMsg{proxies: p, err: err}
	}
}

func (a *App) cmdFetchSubs() tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		subs, active, err := a.backend.ListSubs(ctx)
		return subsLoadedMsg{subs: subs, activeID: active, err: err}
	}
}

func (a *App) cmdFetchConns() tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		snap, err := a.backend.GetConnections(ctx)
		return connsLoadedMsg{snap: snap, err: err}
	}
}

func (a *App) cmdFetchLogs() tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		logs, err := a.backend.DaemonLogs(ctx)
		return logsLoadedMsg{logs: logs, err: err}
	}
}

func (a *App) cmdFetchDoctor() tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		rep, err := a.backend.Doctor(ctx)
		return doctorLoadedMsg{report: rep, err: err}
	}
}

func (a *App) cmdFetchSettings() tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		kernels, _ := a.backend.KernelList(ctx)
		ops, _ := a.backend.ListOperators(ctx)
		ov, _ := a.backend.GetOverride(ctx)
		rulesResp, _ := a.backend.TProxyRules(ctx)
		return settingsLoadedMsg{kernels: kernels, operators: ops, override: ov, rules: rulesResp.Rules}
	}
}

func (a *App) cmdFetchTraffic() tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		s, err := a.backend.TrafficSample(ctx)
		if err != nil {
			return nil
		}
		return trafficMsg{sample: s}
	}
}

func (a *App) isAdmin() bool {
	return a.status.Role == "" || a.status.Role == ipc.RoleAdmin
}

func (a *App) guardAdmin() bool {
	if a.isAdmin() {
		return true
	}
	a.toast = "该操作需要管理员权限，请使用 `sudo dclash` 重新打开 TUI"
	return false
}

func (a *App) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		a.width = max(40, msg.Width)
		a.height = max(16, msg.Height)
		return a, nil

	case tickMsg:
		if a.modal.Kind == ModalTProxyConfirm && time.Now().After(a.modal.Deadline) {
			a.modal = ModalState{}
			a.toast = "30 秒确认超时，Daemon 已自动回滚透明代理规则"
			return a, tea.Batch(a.cmdFetchStatus(), a.cmdTick())
		}
		cmds := []tea.Cmd{a.cmdTick(), a.cmdFetchTraffic()}
		if a.tab == TabConnections && !a.connPaused {
			cmds = append(cmds, a.cmdFetchConns())
		}
		if a.tab == TabLogs && !a.logPaused {
			cmds = append(cmds, a.cmdFetchLogs())
		}
		return a, tea.Batch(cmds...)

	case statusLoadedMsg:
		if msg.err != nil {
			a.statusErr = msg.err.Error()
		} else {
			a.statusErr = ""
			a.status = msg.status
		}
		return a, nil

	case proxiesLoadedMsg:
		if msg.err == nil {
			a.proxies = msg.proxies
			a.rebuildGroups()
		}
		return a, nil

	case subsLoadedMsg:
		if msg.err == nil {
			a.subs = msg.subs
			a.activeSub = msg.activeID
			if a.subIdx >= len(a.subs) {
				a.subIdx = max(0, len(a.subs)-1)
			}
		}
		return a, nil

	case connsLoadedMsg:
		if msg.err == nil {
			a.conns = msg.snap
		}
		return a, nil

	case logsLoadedMsg:
		if msg.err == nil {
			a.logs = msg.logs
		}
		return a, nil

	case doctorLoadedMsg:
		if msg.err != nil {
			a.toast = "体检失败: " + msg.err.Error()
		} else {
			a.doctorRep = msg.report
			a.toast = fmt.Sprintf("体检完成: OK=%d WARN=%d FAIL=%d", msg.report.OKCount, msg.report.WarnCount, msg.report.FailCount)
		}
		return a, nil

	case settingsLoadedMsg:
		a.kernels = msg.kernels
		a.operators = msg.operators
		a.override = msg.override
		a.tproxyRule = msg.rules
		return a, nil

	case trafficMsg:
		a.trafficUp = msg.sample.Up
		a.trafficDown = msg.sample.Down
		a.downHistory = append(a.downHistory, msg.sample.Down)
		if len(a.downHistory) > 60 {
			a.downHistory = a.downHistory[len(a.downHistory)-60:]
		}
		return a, nil

	case dockerToggleMsg:
		if msg.err != nil {
			a.toast = formatErrToast(msg.err)
			return a, nil
		}
		a.status.Docker = msg.resp.Status
		if msg.resp.Status.RestartRequired {
			a.openDockerRestartModal(msg.resp.Status)
		} else {
			a.toast = "Docker 拉镜像代理配置已更新"
		}
		return a, a.cmdFetchStatus()

	case dockerRestartMsg:
		a.modal = ModalState{}
		if msg.err != nil {
			a.toast = "重启 dockerd 失败: " + formatErrToast(msg.err)
		} else {
			a.status.Docker = msg.status
			a.toast = fmt.Sprintf("dockerd 已重启 (代理生效=%v)", msg.status.EffectiveInDaemon)
		}
		return a, a.cmdFetchStatus()

	case tproxyEnableMsg:
		if msg.err != nil {
			a.toast = "开启透明代理失败: " + formatErrToast(msg.err)
			return a, nil
		}
		a.status.TProxy = msg.resp.Status
		if msg.resp.Status.State == "pending_confirm" {
			a.openTProxyConfirmModal(msg.resp.Status)
		} else {
			a.toast = "整机透明代理已启用"
		}
		return a, a.cmdFetchStatus()

	case actionResultMsg:
		if msg.err != nil {
			a.toast = formatErrToast(msg.err)
		} else if msg.toast != "" {
			a.toast = msg.toast
		}
		if msg.refresh {
			return a, tea.Batch(a.cmdFetchStatus(), a.cmdFetchProxies(), a.cmdFetchSubs(), a.cmdFetchSettings())
		}
		return a, nil

	case editorFinishedMsg:
		defer os.Remove(msg.tmpPath)
		if msg.err != nil {
			a.toast = "编辑器退出异常: " + msg.err.Error()
			return a, nil
		}
		data, err := os.ReadFile(msg.tmpPath)
		if err != nil {
			a.toast = "读取临时覆写文件失败: " + err.Error()
			return a, nil
		}
		return a, func() tea.Msg {
			err := a.backend.SaveOverride(context.Background(), string(data))
			return actionResultMsg{toast: "override.yaml 已保存并热重载", err: err, refresh: true}
		}

	case tea.MouseMsg:
		if a.modal.Kind == ModalNone && msg.Action == tea.MouseActionPress && msg.Y == 1 {
			a.handleTabClick(msg.X)
			return a, a.onTabEntered()
		}
		return a, nil

	case tea.KeyMsg:
		if a.modal.Kind != ModalNone {
			return a.updateModal(msg)
		}
		return a.updateMainKey(msg)
	}
	return a, nil
}

func (a *App) updateModal(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch a.modal.Kind {
	case ModalDockerRestart:
		switch msg.String() {
		case "y", "Y", "enter":
			return a, func() tea.Msg {
				st, err := a.backend.DockerRestart(context.Background())
				return dockerRestartMsg{status: st, err: err}
			}
		case "n", "N", "esc", "q":
			a.modal = ModalState{}
			a.toast = "已保存 Docker 代理配置，稍后可按 R 或执行 sudo dclash docker restart 生效"
			return a, nil
		}

	case ModalTProxyConfirm:
		switch msg.String() {
		case "y", "Y", "enter":
			txn := a.modal.TxnID
			a.modal = ModalState{}
			return a, func() tea.Msg {
				_, err := a.backend.TProxyConfirm(context.Background(), txn)
				return actionResultMsg{toast: "已确认锁定整机透明代理 (ACTIVE)", err: err, refresh: true}
			}
		case "n", "N", "esc", "q":
			a.modal = ModalState{}
			return a, func() tea.Msg {
				_, err := a.backend.TProxyDisable(context.Background())
				return actionResultMsg{toast: "已取消并立即回滚透明代理规则", err: err, refresh: true}
			}
		}

	case ModalInput:
		switch msg.String() {
		case "esc":
			a.modal = ModalState{}
			return a, nil
		case "enter":
			val := strings.TrimSpace(a.modal.Input.Value())
			act := a.modal.Action
			a.modal = ModalState{}
			if val == "" {
				return a, nil
			}
			return a, a.submitInputAction(act, val)
		}
		var cmd tea.Cmd
		a.modal.Input, cmd = a.modal.Input.Update(msg)
		return a, cmd
	}
	return a, nil
}

func (a *App) submitInputAction(act InputAction, val string) tea.Cmd {
	return func() tea.Msg {
		ctx := context.Background()
		switch act {
		case InputAddSubURL:
			meta, err := a.backend.AddSub(ctx, ipc.SubAddRequest{URL: val, Activate: true})
			return actionResultMsg{toast: "已添加并激活订阅: " + meta.Name, err: err, refresh: true}
		case InputAddEnvNoProxy:
			_, err := a.backend.EnvMutateNoProxy(ctx, ipc.NoProxyMutateRequest{Action: "add", Entry: val})
			return actionResultMsg{toast: "已添加命令行 no_proxy 并联动: " + val, err: err, refresh: true}
		case InputAddDockerNoProxy:
			_, err := a.backend.DockerMutateNoProxy(ctx, ipc.NoProxyMutateRequest{Action: "add", Entry: val})
			return actionResultMsg{toast: "已添加 Docker NO_PROXY 并联动: " + val, err: err, refresh: true}
		case InputImportKernel:
			info, err := a.backend.KernelImport(ctx, val)
			return actionResultMsg{toast: "已导入并激活内核: " + info.Version, err: err, refresh: true}
		}
		return nil
	}
}

func (a *App) updateMainKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "ctrl+c", "q":
		return a, tea.Quit
	case "1":
		a.tab = TabOverview
		return a, a.onTabEntered()
	case "2":
		a.tab = TabNodes
		return a, a.onTabEntered()
	case "3":
		a.tab = TabSubs
		return a, a.onTabEntered()
	case "4":
		a.tab = TabModes
		return a, a.onTabEntered()
	case "5":
		a.tab = TabConnections
		return a, a.onTabEntered()
	case "6":
		a.tab = TabLogs
		return a, a.onTabEntered()
	case "7":
		a.tab = TabDoctor
		return a, a.onTabEntered()
	case "8":
		a.tab = TabSettings
		return a, a.onTabEntered()
	case "tab":
		a.tab = Tab((int(a.tab) + 1) % len(tabNames))
		return a, a.onTabEntered()
	case "shift+tab":
		a.tab = Tab((int(a.tab) + len(tabNames) - 1) % len(tabNames))
		return a, a.onTabEntered()
	case "m":
		next := nextMode(a.status.Mode)
		a.status.Mode = next
		return a, func() tea.Msg {
			err := a.backend.SetMode(context.Background(), next)
			return actionResultMsg{toast: "路由模式已切换为 " + modeLabel(next), err: err, refresh: true}
		}
	case "r":
		if a.tab == TabDoctor {
			return a, a.cmdFetchDoctor()
		}
		return a, tea.Batch(a.cmdFetchStatus(), a.cmdFetchProxies(), a.cmdFetchSubs())
	}

	// Global quick toggles usable on both Overview [1] and Proxy Modes [4]:
	if a.tab == TabOverview || a.tab == TabModes {
		switch msg.String() {
		case "E":
			if !a.guardAdmin() {
				return a, nil
			}
			target := !a.status.Env.Enabled
			return a, func() tea.Msg {
				_, err := a.backend.EnvUpdate(context.Background(), ipc.EnvUpdateRequest{Enabled: &target})
				return actionResultMsg{toast: fmt.Sprintf("命令行代理已切换: %v", target), err: err, refresh: true}
			}
		case "Y":
			if !a.guardAdmin() {
				return a, nil
			}
			target := !a.status.Env.YumEnabled
			return a, func() tea.Msg {
				_, err := a.backend.EnvUpdate(context.Background(), ipc.EnvUpdateRequest{YumEnabled: &target})
				return actionResultMsg{toast: fmt.Sprintf("yum 代理已切换: %v", target), err: err, refresh: true}
			}
		case "G":
			if !a.guardAdmin() {
				return a, nil
			}
			target := !a.status.Env.GitEnabled
			return a, func() tea.Msg {
				_, err := a.backend.EnvUpdate(context.Background(), ipc.EnvUpdateRequest{GitEnabled: &target})
				return actionResultMsg{toast: fmt.Sprintf("git 代理已切换: %v", target), err: err, refresh: true}
			}
		case "D":
			if !a.guardAdmin() {
				return a, nil
			}
			target := !a.status.Docker.Enabled
			return a, func() tea.Msg {
				resp, err := a.backend.DockerToggle(context.Background(), target)
				return dockerToggleMsg{resp: resp, err: err}
			}
		case "R":
			if !a.guardAdmin() {
				return a, nil
			}
			a.openDockerRestartModal(a.status.Docker)
			return a, nil
		case "T":
			if !a.guardAdmin() {
				return a, nil
			}
			if a.status.TProxy.State == "active" || a.status.TProxy.State == "suspended_fail_open" {
				return a, func() tea.Msg {
					_, err := a.backend.TProxyDisable(context.Background())
					return actionResultMsg{toast: "已关闭整机透明代理", err: err, refresh: true}
				}
			}
			callerIP := tproxy.ParseCallerSSHIP(os.Getenv("SSH_CONNECTION"), os.Getenv("SSH_CLIENT"))
			return a, func() tea.Msg {
				resp, err := a.backend.TProxyEnable(context.Background(), ipc.TProxyEnableRequest{CallerSSHIP: callerIP})
				return tproxyEnableMsg{resp: resp, err: err}
			}
		case "n":
			if a.tab == TabModes {
				if !a.guardAdmin() {
					return a, nil
				}
				a.openInputModal("添加命令行 no_proxy 白名单", "如 mirrors.cloud.aliyuncs.com 或 10.20.0.0/16", "自动同步联动至 Mihomo 直连与透明代理", InputAddEnvNoProxy)
				return a, nil
			}
		case "N":
			if a.tab == TabModes {
				if !a.guardAdmin() {
					return a, nil
				}
				a.openInputModal("添加 Docker NO_PROXY 私有仓库", "如 harbor.internal.com", "自动同步联动至 Mihomo 直连与透明代理", InputAddDockerNoProxy)
				return a, nil
			}
		}
	}

	switch a.tab {
	case TabNodes:
		return a.updateNodesKey(msg)
	case TabSubs:
		return a.updateSubsKey(msg)
	case TabConnections:
		return a.updateConnsKey(msg)
	case TabLogs:
		return a.updateLogsKey(msg)
	case TabSettings:
		return a.updateSettingsKey(msg)
	}
	return a, nil
}

func (a *App) onTabEntered() tea.Cmd {
	switch a.tab {
	case TabOverview:
		return a.cmdFetchStatus()
	case TabNodes:
		return a.cmdFetchProxies()
	case TabSubs:
		return a.cmdFetchSubs()
	case TabModes:
		return tea.Batch(a.cmdFetchStatus(), a.cmdFetchSettings())
	case TabConnections:
		return a.cmdFetchConns()
	case TabLogs:
		return a.cmdFetchLogs()
	case TabDoctor:
		return a.cmdFetchDoctor()
	case TabSettings:
		return a.cmdFetchSettings()
	}
	return nil
}

func (a *App) handleTabClick(x int) {
	cursor := 0
	for i, name := range tabNames {
		label := fmt.Sprintf(" [%d]%s ", i+1, name)
		w := lipgloss.Width(label)
		if x >= cursor && x < cursor+w {
			a.tab = Tab(i)
			return
		}
		cursor += w
	}
}

func (a *App) rebuildGroups() {
	var groups []string
	for k, p := range a.proxies {
		if len(p.All) > 0 {
			groups = append(groups, k)
		}
	}
	sort.Strings(groups)
	a.groupNames = groups
	if a.groupIdx >= len(a.groupNames) {
		a.groupIdx = max(0, len(a.groupNames)-1)
	}
}

func (a *App) launchOverrideEditor() tea.Cmd {
	if !a.guardAdmin() {
		return nil
	}
	tmp, err := os.CreateTemp("", "dclash-override-*.yaml")
	if err != nil {
		a.toast = "创建临时文件失败: " + err.Error()
		return nil
	}
	tmpPath := tmp.Name()
	_, _ = tmp.WriteString(a.override.Content)
	_ = tmp.Close()

	editor := os.Getenv("EDITOR")
	if editor == "" {
		editor = "vi"
	}
	c := exec.Command(editor, tmpPath)
	return tea.ExecProcess(c, func(err error) tea.Msg {
		return editorFinishedMsg{tmpPath: tmpPath, err: err}
	})
}

func (a *App) View() string {
	header := a.renderHeader()
	tabBar := a.renderTabBar()

	var body string
	if a.modal.Kind != ModalNone {
		body = a.renderModal()
	} else {
		switch a.tab {
		case TabOverview:
			body = a.viewOverview()
		case TabNodes:
			body = a.viewNodes()
		case TabSubs:
			body = a.viewSubs()
		case TabModes:
			body = a.viewModes()
		case TabConnections:
			body = a.viewConnections()
		case TabLogs:
			body = a.viewLogs()
		case TabDoctor:
			body = a.viewDoctor()
		case TabSettings:
			body = a.viewSettings()
		}
	}

	footer := a.renderFooter()
	parts := []string{header, tabBar, body}
	if a.toast != "" {
		parts = append(parts, a.styles.toast.MaxWidth(a.width).Render(" "+a.toast+" "))
	}
	parts = append(parts, footer)
	return clampLines(strings.Join(parts, "\n"), a.width)
}

func (a *App) renderHeader() string {
	ver := a.status.DaemonVersion
	if ver == "" {
		ver = version.Version
	}
	modeStyle := a.styles.badgeRule
	switch a.status.Mode {
	case config.ModeGlobal:
		modeStyle = a.styles.badgeGlobal
	case config.ModeDirect:
		modeStyle = a.styles.badgeDirect
	}
	tpBadge := ""
	if a.status.TProxy.State == "suspended_fail_open" {
		tpBadge = " " + a.styles.danger.Render("[FAIL-OPEN]")
	} else if a.status.TProxy.State == "active" {
		tpBadge = " " + a.styles.ok.Render("[透明代理]")
	}
	rate := fmt.Sprintf("↑%s ↓%s", formatRate(a.trafficUp), formatRate(a.trafficDown))
	line := fmt.Sprintf("dclash %s %s%s  %s", ver, modeStyle.Render(modeLabel(a.status.Mode)), tpBadge, rate)
	if a.width >= 100 && a.status.OSPretty != "" {
		line = fmt.Sprintf("dclash %s | %s (%s) %s%s | %s",
			ver, a.status.OSPretty, a.status.KernelRelease, modeStyle.Render(modeLabel(a.status.Mode)), tpBadge, rate)
	}
	return a.styles.header.Width(a.width).Render(clampLines(line, a.width-2))
}

func (a *App) renderTabBar() string {
	var tabs []string
	for i, name := range tabNames {
		label := fmt.Sprintf("[%d]%s", i+1, name)
		if Tab(i) == a.tab {
			tabs = append(tabs, a.styles.tabActive.Render(label))
		} else {
			tabs = append(tabs, a.styles.tabInactive.Render(label))
		}
	}
	return clampLines(strings.Join(tabs, ""), a.width)
}

func (a *App) renderFooter() string {
	hint := "[1-8]切页 [m]切换规则/全局/直连 [r]刷新 [q]退出(后台常驻)"
	switch a.tab {
	case TabOverview, TabModes:
		hint = "[m]切模式 [E]命令行 [Y]yum [G]git [D]Docker [R]重启Docker [T]透明代理 [q]退出"
	case TabNodes:
		hint = "[h/l]切组 [j/k]选节点 [Enter]应用 [t]测速 [s]延迟排序 [m]切模式 [q]退出"
	case TabSubs:
		hint = "[j/k]选择 [a]添加URL [u]更新 [Enter]激活 [b]回滚LKG [d]删除 [q]退出"
	case TabConnections:
		hint = "[j/k]选择 [p]暂停 [x]关闭单条 [X]关闭全部 [q]退出"
	case TabLogs:
		hint = "[s]切换来源 [l]级别过滤 [p]暂停 [q]退出"
	case TabDoctor:
		hint = "[r]重新体检 [q]退出(后台常驻)"
	case TabSettings:
		hint = "[c]检查更新 [U]一键安装/升级内核 [i]离线导入 [b]回滚 [g]GeoData [o]编辑覆写 [q]退出"
	}
	return a.styles.footer.Width(a.width).Render(clampLines(hint, a.width-2))
}

func formatErrToast(err error) string {
	var apiErr *ipc.APIError
	if errors.As(err, &apiErr) && apiErr.RequiredRole == ipc.RoleAdmin {
		return "需要管理员权限，请使用 `sudo dclash` 操作"
	}
	return err.Error()
}
