package shell

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"dclash-tui/internal/config"
	"dclash-tui/internal/sysproxy/execx"
)

// Options configures paths managed by the shell/yum/git proxy manager.
type Options struct {
	ProfileProxyFile  string
	ProfileHelperFile string
	YumConfFile       string
	BackupDir         string
}

// YumStatus describes /etc/yum.conf proxy state.
type YumStatus struct {
	FileExists            bool
	ManagedBlockActive    bool
	ExternalProxyConflict bool
}

// ShellStatus aggregates shell/yum/git state observed on disk.
type ShellStatus struct {
	ProfileActive       bool
	YumActive           bool
	YumExternalConflict bool
}

// Manager orchestrates /etc/profile.d, shell eval helpers, /etc/yum.conf, and system git proxy.
type Manager struct {
	runner execx.Runner
	opts   Options
}

// NewManager creates a shell proxy manager with default CentOS 7 FHS fallbacks.
func NewManager(runner execx.Runner, opts Options) *Manager {
	if opts.ProfileProxyFile == "" {
		opts.ProfileProxyFile = "/etc/profile.d/dclash-proxy.sh"
	}
	if opts.ProfileHelperFile == "" {
		opts.ProfileHelperFile = "/etc/profile.d/dclash-helpers.sh"
	}
	if opts.YumConfFile == "" {
		opts.YumConfFile = "/etc/yum.conf"
	}
	if opts.BackupDir == "" {
		opts.BackupDir = "/var/lib/dclash/backups"
	}
	return &Manager{runner: runner, opts: opts}
}

// RenderShellOn builds POSIX-safe single-quoted export statements for `eval "$(dclash env shell-on)"`.
func (m *Manager) RenderShellOn(mixedPort int, noProxy []string) (string, error) {
	if mixedPort < 1 || mixedPort > 65535 {
		return "", fmt.Errorf("invalid mixed port %d", mixedPort)
	}
	norm := config.NormalizeNoProxy(noProxy)
	for _, entry := range norm {
		if err := config.ValidateNoProxyEntry(entry); err != nil {
			return "", err
		}
	}
	httpURL := fmt.Sprintf("http://127.0.0.1:%d", mixedPort)
	socksURL := fmt.Sprintf("socks5://127.0.0.1:%d", mixedPort)
	noProxyJoined := strings.Join(norm, ",")

	var b strings.Builder
	fmt.Fprintf(&b, "export http_proxy='%s'\n", httpURL)
	fmt.Fprintf(&b, "export https_proxy='%s'\n", httpURL)
	fmt.Fprintf(&b, "export HTTP_PROXY='%s'\n", httpURL)
	fmt.Fprintf(&b, "export HTTPS_PROXY='%s'\n", httpURL)
	fmt.Fprintf(&b, "export all_proxy='%s'\n", socksURL)
	fmt.Fprintf(&b, "export ALL_PROXY='%s'\n", socksURL)
	fmt.Fprintf(&b, "export no_proxy='%s'\n", noProxyJoined)
	fmt.Fprintf(&b, "export NO_PROXY='%s'\n", noProxyJoined)
	return b.String(), nil
}

// RenderShellOff builds POSIX unset statements for `eval "$(dclash env shell-off)"`.
func (m *Manager) RenderShellOff() string {
	return "unset http_proxy https_proxy HTTP_PROXY HTTPS_PROXY all_proxy ALL_PROXY no_proxy NO_PROXY\n"
}

// ApplyProfile writes or removes /etc/profile.d/dclash-proxy.sh.
func (m *Manager) ApplyProfile(_ context.Context, enabled bool, mixedPort int, noProxy []string) error {
	if !enabled {
		if err := os.Remove(m.opts.ProfileProxyFile); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("remove %s: %w", m.opts.ProfileProxyFile, err)
		}
		return nil
	}
	exports, err := m.RenderShellOn(mixedPort, noProxy)
	if err != nil {
		return err
	}
	content := "# Managed by dclash-tui. Do not edit manually.\n" + exports
	return execx.AtomicWriteFile(m.opts.ProfileProxyFile, []byte(content), 0o644, m.runner, true)
}

// InstallHelpers writes convenience dclash-on/dclash-off shell functions.
func (m *Manager) InstallHelpers(_ context.Context) error {
	content := `# Managed by dclash-tui. Convenience shell helpers.
dclash-on() {
  eval "$(dclash env shell-on)"
}
dclash-off() {
  eval "$(dclash env shell-off)"
}
`
	return execx.AtomicWriteFile(m.opts.ProfileHelperFile, []byte(content), 0o644, m.runner, true)
}

// RemoveHelpers deletes /etc/profile.d/dclash-helpers.sh if present.
func (m *Manager) RemoveHelpers() error {
	if err := os.Remove(m.opts.ProfileHelperFile); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// Status reports current on-disk state of shell and yum proxies.
func (m *Manager) Status() (ShellStatus, error) {
	var st ShellStatus
	if _, err := os.Stat(m.opts.ProfileProxyFile); err == nil {
		st.ProfileActive = true
	}
	ys, err := m.InspectYum()
	if err != nil {
		return st, err
	}
	st.YumActive = ys.ManagedBlockActive
	st.YumExternalConflict = ys.ExternalProxyConflict
	return st, nil
}
