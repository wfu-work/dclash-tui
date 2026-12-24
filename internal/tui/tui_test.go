package tui

import (
	"strings"
	"testing"
	"time"

	"dclash-tui/pkg/ipc"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

func execCmds(m *App, cmd tea.Cmd) {
	if cmd == nil {
		return
	}
	msg := cmd()
	if msg == nil {
		return
	}
	if batch, ok := msg.(tea.BatchMsg); ok {
		for _, sub := range batch {
			execCmds(m, sub)
		}
		return
	}
	_, next := m.Update(msg)
	if next != nil {
		// Prevent infinite recursion on tick messages; only run one-shot async results.
		switch msg.(type) {
		case tickMsg:
			return
		default:
			execCmds(m, next)
		}
	}
}

func sendKey(m *App, r rune) {
	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
	execCmds(m, cmd)
}

func sendSpecialKey(m *App, kt tea.KeyType) {
	_, cmd := m.Update(tea.KeyMsg{Type: kt})
	execCmds(m, cmd)
}

func TestAllEightTabsRenderCleanlyAt80x24And140x40(t *testing.T) {
	mock := NewMockBackend(ipc.RoleAdmin)
	app := NewApp(mock)
	execCmds(app, app.Init())

	tabs := []struct {
		key     rune
		heading string
	}{
		{'1', "概览"},
		{'2', "节点"},
		{'3', "订阅"},
		{'4', "代理模式"},
		{'5', "连接"},
		{'6', "日志"},
		{'7', "体检"},
		{'8', "设置"},
	}

	for _, sz := range []tea.WindowSizeMsg{{Width: 80, Height: 24}, {Width: 140, Height: 40}} {
		_, _ = app.Update(sz)
		for _, tab := range tabs {
			sendKey(app, tab.key)
			view := app.View()
			if strings.TrimSpace(view) == "" {
				t.Fatalf("empty view for tab %c at %dx%d", tab.key, sz.Width, sz.Height)
			}
			if !strings.Contains(view, tab.heading) {
				t.Fatalf("tab %c (%dx%d) missing heading %q:\n%s", tab.key, sz.Width, sz.Height, tab.heading, view)
			}
			for i, line := range strings.Split(view, "\n") {
				if w := lipgloss.Width(line); w > sz.Width {
					t.Fatalf("tab %c (%dx%d) line %d overflowed width (%d > %d): %q", tab.key, sz.Width, sz.Height, i+1, w, sz.Width, line)
				}
			}
		}
	}
}

func TestGlobalRoutingModeCycle(t *testing.T) {
	mock := NewMockBackend(ipc.RoleAdmin)
	app := NewApp(mock)
	execCmds(app, app.Init())
	_, _ = app.Update(tea.WindowSizeMsg{Width: 120, Height: 34})

	if !strings.Contains(app.View(), "[规则]") {
		t.Fatalf("expected initial [规则] badge in header:\n%s", app.View())
	}

	sendKey(app, 'm')
	if mock.CurrentMode() != "global" || !strings.Contains(app.View(), "[全局]") {
		t.Fatalf("after 1st 'm': mode=%q, view missing [全局]", mock.CurrentMode())
	}

	sendKey(app, 'm')
	if mock.CurrentMode() != "direct" || !strings.Contains(app.View(), "[直连]") {
		t.Fatalf("after 2nd 'm': mode=%q, view missing [直连]", mock.CurrentMode())
	}

	sendKey(app, 'm')
	if mock.CurrentMode() != "rule" || !strings.Contains(app.View(), "[规则]") {
		t.Fatalf("after 3rd 'm': mode=%q, view missing [规则]", mock.CurrentMode())
	}
}

func TestDockerToggleShowsTwoStepRestartModal(t *testing.T) {
	mock := NewMockBackend(ipc.RoleAdmin)
	app := NewApp(mock)
	execCmds(app, app.Init())
	_, _ = app.Update(tea.WindowSizeMsg{Width: 120, Height: 34})

	// Switch to Proxy Modes tab [4] and toggle Docker (hotkey 'D' or item toggle).
	sendKey(app, '4')
	sendKey(app, 'k') // ensure focus
	sendKey(app, 'D')

	view := app.View()
	if app.modal.Kind != ModalDockerRestart {
		t.Fatalf("expected Docker restart confirmation modal, got kind=%v", app.modal.Kind)
	}
	if !strings.Contains(view, "运行中容器") || !strings.Contains(view, "live-restore") {
		t.Fatalf("Docker modal missing container count or live-restore info:\n%s", view)
	}

	// Press 'n' -> must close modal WITHOUT restarting dockerd.
	sendKey(app, 'n')
	if app.modal.Kind != ModalNone {
		t.Fatalf("expected modal closed after 'n'")
	}
	if mock.DockerRestartCount() != 0 {
		t.Fatalf("dockerd restarted despite pressing 'n'")
	}

	// Trigger again and press 'y' -> must call DockerRestart!
	sendKey(app, 'D')
	sendKey(app, 'y')
	if app.modal.Kind != ModalNone {
		t.Fatalf("expected modal closed after 'y'")
	}
	if mock.DockerRestartCount() != 1 {
		t.Fatalf("expected DockerRestart called once after 'y', got %d", mock.DockerRestartCount())
	}
}

func TestTProxyToggleShows30sWatchdogModal(t *testing.T) {
	mock := NewMockBackend(ipc.RoleAdmin)
	app := NewApp(mock)
	execCmds(app, app.Init())
	_, _ = app.Update(tea.WindowSizeMsg{Width: 120, Height: 34})

	sendKey(app, '4')
	// Enable transparent proxy via hotkey 'T'.
	sendKey(app, 'T')
	if app.modal.Kind != ModalTProxyConfirm {
		t.Fatalf("expected TProxy 30s confirmation modal, got kind=%v", app.modal.Kind)
	}
	view := app.View()
	if !strings.Contains(view, "自动回滚") {
		t.Fatalf("TProxy modal missing countdown rollback text:\n%s", view)
	}

	// Press 'y' -> calls TProxyConfirm.
	sendKey(app, 'y')
	if mock.TProxyConfirmCount() != 1 {
		t.Fatalf("expected TProxyConfirm count 1, got %d", mock.TProxyConfirmCount())
	}

	// Disable then re-enable and press 'n' -> calls TProxyDisable.
	sendKey(app, 'T') // turns off since currently active
	sendKey(app, 'T') // turns on -> opens modal
	if app.modal.Kind != ModalTProxyConfirm {
		t.Fatalf("expected modal open on re-enable")
	}
	prevDisables := mock.TProxyDisableCount()
	sendKey(app, 'n')
	if mock.TProxyDisableCount() != prevDisables+1 {
		t.Fatalf("expected TProxyDisable called on 'n'")
	}

	// Re-enable and simulate deadline expiry tick -> closes modal with rollback toast.
	sendKey(app, 'T')
	app.modal.Deadline = time.Now().Add(-1 * time.Second)
	_, _ = app.Update(tickMsg(time.Now()))
	if app.modal.Kind != ModalNone {
		t.Fatalf("expected expired watchdog modal to close")
	}
	if !strings.Contains(app.toast, "回滚") {
		t.Fatalf("expected rollback toast on expiry, got %q", app.toast)
	}
}

func TestNonRootOperatorShowsRootBadgeAndBlocksHostMutations(t *testing.T) {
	mock := NewMockBackend(ipc.RoleOperator)
	app := NewApp(mock)
	execCmds(app, app.Init())
	_, _ = app.Update(tea.WindowSizeMsg{Width: 120, Height: 34})

	sendKey(app, '4')
	if !strings.Contains(app.View(), "[需 root]") {
		t.Fatalf("expected [需 root] badge on Proxy Modes tab for non-root operator:\n%s", app.View())
	}
	sendKey(app, 'D')
	if !strings.Contains(app.toast, "sudo dclash") {
		t.Fatalf("expected sudo dclash hint toast when non-root triggers Docker toggle, got %q", app.toast)
	}
	sendKey(app, 'T')
	if !strings.Contains(app.toast, "sudo dclash") {
		t.Fatalf("expected sudo dclash hint toast when non-root triggers TProxy toggle, got %q", app.toast)
	}

	sendKey(app, '8')
	if !strings.Contains(app.View(), "[需 root]") {
		t.Fatalf("expected [需 root] badge on Settings tab for non-root operator")
	}
}

func TestSettingsTabKernelCheckAndUpgradeShortcuts(t *testing.T) {
	mock := NewMockBackend(ipc.RoleAdmin)
	app := NewApp(mock)
	execCmds(app, app.Init())
	_, _ = app.Update(tea.WindowSizeMsg{Width: 120, Height: 34})

	sendKey(app, '8')
	sendKey(app, 'c')
	if !strings.Contains(app.toast, "v1.19.2") {
		t.Fatalf("expected kernel check toast mentioning latest version v1.19.2, got %q", app.toast)
	}

	sendKey(app, 'U')
	if mock.KernelUpgradeCount() != 1 {
		t.Fatalf("expected KernelUpgrade called once on 'U', got %d", mock.KernelUpgradeCount())
	}
	if !strings.Contains(app.toast, "v1.19.2") {
		t.Fatalf("expected upgrade success toast, got %q", app.toast)
	}
}
