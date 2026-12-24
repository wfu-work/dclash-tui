package tui

import (
	"fmt"
	"strings"
	"time"

	"dclash-tui/pkg/ipc"
	"github.com/charmbracelet/bubbles/textinput"
	"github.com/charmbracelet/lipgloss"
)

// ModalKind identifies the active overlay modal dialog.
type ModalKind int

const (
	ModalNone ModalKind = iota
	ModalDockerRestart
	ModalTProxyConfirm
	ModalInput
)

// InputAction determines what a submitted ModalInput saves.
type InputAction int

const (
	InputAddSubURL InputAction = iota
	InputAddEnvNoProxy
	InputAddDockerNoProxy
	InputImportKernel
)

// ModalState holds overlay state for confirmations and text entry.
type ModalState struct {
	Kind      ModalKind
	Title     string
	DockerSt  ipc.DockerStatus
	TxnID     string
	Engine    string
	Deadline  time.Time
	Action    InputAction
	Input     textinput.Model
	HelpHint  string
}

func (a *App) openDockerRestartModal(ds ipc.DockerStatus) {
	a.modal = ModalState{
		Kind:     ModalDockerRestart,
		Title:    "确认重启 Docker 守护进程 (dockerd)",
		DockerSt: ds,
	}
}

func (a *App) openTProxyConfirmModal(st ipc.TProxyStatus) {
	dl := st.ConfirmDeadline
	if dl.IsZero() {
		dl = time.Now().Add(30 * time.Second)
	}
	a.modal = ModalState{
		Kind:     ModalTProxyConfirm,
		Title:    "整机透明代理防锁死确认（超时自动回滚）",
		TxnID:    st.TxnID,
		Engine:   st.Engine,
		Deadline: dl,
	}
}

func (a *App) openInputModal(title, placeholder, hint string, action InputAction) {
	ti := textinput.New()
	ti.Placeholder = placeholder
	ti.Focus()
	ti.Width = max(24, min(a.width-16, 60))
	a.modal = ModalState{
		Kind:     ModalInput,
		Title:    title,
		Action:   action,
		Input:    ti,
		HelpHint: hint,
	}
}

func (a *App) renderModal() string {
	maxW := max(40, min(a.width-6, 72))
	var body strings.Builder

	switch a.modal.Kind {
	case ModalDockerRestart:
		lr := "未开启（重启会短时中断容器）"
		if a.modal.DockerSt.LiveRestore {
			lr = "已开启（容器将保持存活）"
		}
		fmt.Fprintf(&body, "%s\n\n", a.styles.warn.Render(a.modal.Title))
		fmt.Fprintf(&body, "已更新 /etc/systemd/system/docker.service.d/dclash-proxy.conf 并 reload systemd。\n")
		fmt.Fprintf(&body, "当前运行中容器: %d 个\n", a.modal.DockerSt.RunningContainers)
		fmt.Fprintf(&body, "live-restore 状态: %s\n\n", lr)
		fmt.Fprintf(&body, "%s   %s",
			a.styles.ok.Render("[Y / Enter] 确认立即重启 dockerd"),
			a.styles.muted.Render("[N / Esc] 仅保存配置，稍后手动重启"),
		)

	case ModalTProxyConfirm:
		rem := int(time.Until(a.modal.Deadline).Seconds()) + 1
		if rem < 0 {
			rem = 0
		}
		barLen := 20
		filled := min(barLen, max(0, rem*barLen/30))
		bar := strings.Repeat("█", filled) + strings.Repeat("░", barLen-filled)

		fmt.Fprintf(&body, "%s\n\n", a.styles.danger.Render(a.modal.Title))
		fmt.Fprintf(&body, "透明代理规则已下发（引擎: %s）。请确认当前 SSH 连接正常！\n", a.modal.Engine)
		fmt.Fprintf(&body, "剩余确认时间: %2d 秒  [%s]\n", rem, bar)
		fmt.Fprintf(&body, "若 %d 秒内未确认，Daemon 将自动回滚清空所有 DCLASH_* 规则。\n\n", rem)
		fmt.Fprintf(&body, "%s   %s",
			a.styles.ok.Render("[Y / Enter] 网络正常，确认锁定"),
			a.styles.danger.Render("[N / Esc] 立即回滚取消"),
		)

	case ModalInput:
		fmt.Fprintf(&body, "%s\n\n", a.styles.title.Render(a.modal.Title))
		fmt.Fprintf(&body, "%s\n", a.modal.Input.View())
		if a.modal.HelpHint != "" {
			fmt.Fprintf(&body, "\n%s\n", a.styles.muted.Render(a.modal.HelpHint))
		}
		fmt.Fprintf(&body, "\n%s   %s",
			a.styles.ok.Render("[Enter] 提交"),
			a.styles.muted.Render("[Esc] 取消"),
		)
	}

	box := a.styles.modalBox.MaxWidth(maxW).Render(body.String())
	return lipgloss.Place(a.width, max(10, a.height-4), lipgloss.Center, lipgloss.Center, box)
}
