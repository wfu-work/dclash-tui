package install

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"dclash-tui/internal/config"
	"dclash-tui/internal/mihomo"
	"dclash-tui/internal/sysproxy/docker"
	"dclash-tui/internal/sysproxy/execx"
	"dclash-tui/internal/sysproxy/shell"
	"dclash-tui/internal/sysproxy/tproxy"
)

// InstallOptions controls dclash installation and kernel/geodata bootstrapping.
type InstallOptions struct {
	MihomoFile string
	BundlePath string
	MirrorURL  string
	Download   bool
	BinaryPath string
}

// UninstallOptions controls cleanup depth during uninstall.
type UninstallOptions struct {
	Purge bool
}

// Manager performs CentOS 7 FHS installation, systemd registration, uninstall, and operator group control.
type Manager struct {
	paths  config.Paths
	runner execx.Runner
}

// NewManager creates an installer & operator manager.
func NewManager(paths config.Paths, runner execx.Runner) *Manager {
	if paths.ConfigFile == "" {
		paths = config.DefaultPaths()
	}
	if runner == nil {
		runner = execx.NewRealRunner()
	}
	return &Manager{paths: paths, runner: runner}
}

// Install idempotently initializes users/groups, FHS directories, default configs, optional
// offline/online kernel+geodata, convenience shell helpers, and systemd service.
func (m *Manager) Install(ctx context.Context, opts InstallOptions) error {
	if opts.BinaryPath == "" {
		opts.BinaryPath = "/usr/local/bin/dclash"
	}

	// 1. Create dclash-ops group and unprivileged dclash user for Mihomo data plane.
	if _, err := m.runner.LookPath("groupadd"); err == nil {
		_, _ = m.runner.Run(ctx, "groupadd", "-f", OperatorGroupName)
	}
	if _, err := m.runner.LookPath("useradd"); err == nil {
		// Exit code 9 on Linux useradd means user already exists; fail on real errors.
		if res, err := m.runner.Run(ctx, "useradd", "-r", "-s", "/sbin/nologin", "-M", "dclash"); err != nil && res.ExitCode != 9 {
			return fmt.Errorf("create system user 'dclash': %w (%s)", err, strings.TrimSpace(res.Stderr))
		}
	}

	// 2. Create FHS directory tree with proper permissions.
	dirs := []struct {
		path string
		perm os.FileMode
	}{
		{filepath.Dir(m.paths.ConfigFile), 0o750},
		{filepath.Dir(m.paths.StateFile), 0o755},
		{m.paths.SubscriptionsDir, 0o750},
		{m.paths.KernelsDir, 0o755},
		{m.paths.MihomoDir, 0o750},
		{m.paths.BackupsDir, 0o700},
		{filepath.Dir(m.paths.SocketPath), 0o755},
	}
	for _, d := range dirs {
		if err := os.MkdirAll(d.path, d.perm); err != nil {
			return fmt.Errorf("mkdir %s: %w", d.path, err)
		}
	}

	// 3. Seed config.yaml and override.yaml only if not already present (never overwrite user config).
	if _, err := os.Stat(m.paths.ConfigFile); errors.Is(err, os.ErrNotExist) {
		cfg := config.DefaultConfig()
		if opts.MirrorURL != "" {
			cfg.MirrorURL = strings.TrimSpace(opts.MirrorURL)
		}
		if err := config.SaveConfig(m.paths.ConfigFile, cfg); err != nil {
			return fmt.Errorf("seed config.yaml: %w", err)
		}
	}
	if _, err := os.Stat(m.paths.OverrideFile); errors.Is(err, os.ErrNotExist) {
		defaultOverride := "# dclash-tui local Mihomo override (merged with highest precedence)\n# rules:\n#   - DOMAIN-SUFFIX,corp.internal,DIRECT\n"
		if err := execx.AtomicWriteFile(m.paths.OverrideFile, []byte(defaultOverride), 0o640, m.runner, true); err != nil {
			return fmt.Errorf("seed override.yaml: %w", err)
		}
	}

	// 4. Optional kernel & GeoData bootstrap (otherwise daemon starts cleanly in STANDBY).
	km := mihomo.NewKernelManager(m.paths.KernelsDir, m.runner)
	gm := mihomo.NewGeoDataManager(m.paths.MihomoDir)

	if opts.MihomoFile != "" {
		info, err := km.ImportFile(ctx, opts.MihomoFile, "")
		if err != nil {
			return fmt.Errorf("import mihomo binary: %w", err)
		}
		if err := km.Use(info.Version); err != nil {
			return err
		}
	} else if opts.Download {
		info, err := km.DownloadRelease(ctx, "latest", opts.MirrorURL, runtime.GOARCH)
		if err != nil {
			return fmt.Errorf("download mihomo: %w", err)
		}
		if err := km.Use(info.Version); err != nil {
			return err
		}
	}

	if opts.BundlePath != "" {
		if err := gm.ImportBundle(opts.BundlePath); err != nil {
			return fmt.Errorf("import geodata bundle: %w", err)
		}
	} else if opts.Download {
		if err := gm.Download(ctx, opts.MirrorURL); err != nil {
			return fmt.Errorf("download geodata: %w", err)
		}
	}

	// Set ownership AFTER kernel/GeoData/config files are created so Mihomo (dclash:dclash)
	// and dclash-ops operators can read their respective files on CentOS 7.
	if os.Geteuid() == 0 {
		if _, err := m.runner.LookPath("chown"); err == nil {
			_, _ = m.runner.Run(ctx, "chown", "-R", "dclash:dclash", m.paths.MihomoDir)
			_, _ = m.runner.Run(ctx, "chown", "-R", "root:"+OperatorGroupName, filepath.Dir(m.paths.ConfigFile))
		}
	}

	// 5. Install convenience shell helper functions (dclash-on / dclash-off).
	shMgr := shell.NewManager(m.runner, shell.Options{
		ProfileProxyFile:  m.paths.ProfileProxyFile,
		ProfileHelperFile: m.paths.ProfileHelperFile,
		YumConfFile:       m.paths.YumConfFile,
		BackupDir:         m.paths.BackupsDir,
	})
	_ = shMgr.InstallHelpers(ctx)

	// 6. Install systemd unit with ExecStopPost cleanup-net safety net.
	unit := m.RenderSystemdUnit(opts.BinaryPath)
	if err := execx.AtomicWriteFile(m.paths.SystemdUnit, []byte(unit), 0o644, m.runner, true); err != nil {
		return fmt.Errorf("write systemd unit: %w", err)
	}
	if _, err := m.runner.LookPath("systemctl"); err == nil {
		if res, err := m.runner.Run(ctx, "systemctl", "daemon-reload"); err != nil {
			return fmt.Errorf("systemctl daemon-reload: %w (%s)", err, strings.TrimSpace(res.Stderr))
		}
		if res, err := m.runner.Run(ctx, "systemctl", "enable", "--now", "dclashd"); err != nil {
			return fmt.Errorf("systemctl enable --now dclashd: %w (%s)", err, strings.TrimSpace(res.Stderr))
		}
	}
	return nil
}

// Uninstall cleanly tears down transparent proxy rules, profile/yum/docker integrations,
// and the systemd service. With Purge=true, also removes /etc/dclash and /var/lib/dclash.
func (m *Manager) Uninstall(ctx context.Context, opts UninstallOptions) error {
	// 1. Always tear down iptables transparent proxy rules first!
	tpEng := tproxy.NewEngine(m.runner, m.paths.SSHDConfigFile)
	_ = tpEng.Teardown(ctx)

	// 2. Remove managed shell/yum/git proxies.
	shMgr := shell.NewManager(m.runner, shell.Options{
		ProfileProxyFile:  m.paths.ProfileProxyFile,
		ProfileHelperFile: m.paths.ProfileHelperFile,
		YumConfFile:       m.paths.YumConfFile,
		BackupDir:         m.paths.BackupsDir,
	})
	_ = shMgr.ApplyProfile(ctx, false, 0, nil)
	_ = shMgr.RemoveHelpers()
	_ = shMgr.ApplyYum(ctx, false, 0)
	if st, err := config.LoadState(m.paths.StateFile); err == nil && st.GitProxyOwned {
		_, _ = shMgr.ApplyGit(ctx, false, 0, true)
	}

	// 3. Remove Docker pull drop-in without restarting dockerd unexpectedly.
	dkMgr := docker.NewManager(m.runner, docker.Options{
		DropInPath:     m.paths.DockerDropInFile,
		DaemonJSONPath: m.paths.DockerDaemonJSON,
	})
	_, _ = dkMgr.Apply(ctx, false, 0, nil)

	// 4. Disable & stop systemd unit and delete unit file.
	if _, err := m.runner.LookPath("systemctl"); err == nil {
		_, _ = m.runner.Run(ctx, "systemctl", "disable", "--now", "dclashd")
	}
	_ = os.Remove(m.paths.SystemdUnit)
	if _, err := m.runner.LookPath("systemctl"); err == nil {
		_, _ = m.runner.Run(ctx, "systemctl", "daemon-reload")
	}
	_ = os.Remove(m.paths.SocketPath)

	// 5. Optional full purge of config & state directories.
	if opts.Purge {
		_ = os.RemoveAll(filepath.Dir(m.paths.ConfigFile))
		_ = os.RemoveAll(filepath.Dir(m.paths.StateFile))
	}
	return nil
}
