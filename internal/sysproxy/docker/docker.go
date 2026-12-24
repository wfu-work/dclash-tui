package docker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"

	"dclash-tui/internal/config"
	"dclash-tui/internal/sysproxy/execx"
	"dclash-tui/pkg/ipc"
)

// Options configures file paths used by the Docker pull proxy manager.
type Options struct {
	DropInPath     string
	DaemonJSONPath string
}

// Manager manages /etc/systemd/system/docker.service.d/dclash-proxy.conf exclusively.
type Manager struct {
	runner execx.Runner
	opts   Options
}

// NewManager creates a Docker pull proxy manager.
func NewManager(runner execx.Runner, opts Options) *Manager {
	if opts.DropInPath == "" {
		opts.DropInPath = "/etc/systemd/system/docker.service.d/dclash-proxy.conf"
	}
	if opts.DaemonJSONPath == "" {
		opts.DaemonJSONPath = "/etc/docker/daemon.json"
	}
	return &Manager{runner: runner, opts: opts}
}

// RenderDropIn formats the managed systemd drop-in file for dockerd.
func RenderDropIn(mixedPort int, noProxy []string) (string, error) {
	if mixedPort < 1 || mixedPort > 65535 {
		return "", fmt.Errorf("invalid mixed port %d", mixedPort)
	}
	norm := config.NormalizeNoProxy(noProxy)
	for _, entry := range norm {
		if err := config.ValidateNoProxyEntry(entry); err != nil {
			return "", err
		}
	}
	proxyURL := fmt.Sprintf("http://127.0.0.1:%d", mixedPort)
	var b strings.Builder
	b.WriteString("# Managed by dclash-tui. Do not edit manually.\n")
	b.WriteString("[Service]\n")
	fmt.Fprintf(&b, "Environment=\"HTTP_PROXY=%s\"\n", proxyURL)
	fmt.Fprintf(&b, "Environment=\"HTTPS_PROXY=%s\"\n", proxyURL)
	fmt.Fprintf(&b, "Environment=\"NO_PROXY=%s\"\n", strings.Join(norm, ","))
	return b.String(), nil
}

// Inspect reads current Docker installation, drop-in, running containers, live-restore,
// and loaded daemon proxy environment.
func (m *Manager) Inspect(ctx context.Context) (ipc.DockerStatus, error) {
	var st ipc.DockerStatus

	if raw, err := os.ReadFile(m.opts.DropInPath); err == nil {
		st.DropInExists = true
		st.Enabled = true
		st.DropInContent = string(raw)
		dropEnv := parseDropInEnv(st.DropInContent)
		if np := dropEnv["NO_PROXY"]; np != "" {
			st.NoProxy = config.NormalizeNoProxy(strings.Split(np, ","))
		}
	}

	st.LiveRestore = readLiveRestore(m.opts.DaemonJSONPath)

	if m.runner == nil {
		return st, nil
	}
	if _, err := m.runner.LookPath("docker"); err == nil {
		st.Installed = true
	} else if _, err := m.runner.LookPath("systemctl"); err == nil {
		if _, err := m.runner.Run(ctx, "systemctl", "cat", "docker.service"); err == nil {
			st.Installed = true
		}
	}
	if !st.Installed {
		return st, nil
	}

	if _, err := m.runner.LookPath("systemctl"); err == nil {
		if res, err := m.runner.Run(ctx, "systemctl", "is-active", "docker"); err == nil && strings.TrimSpace(res.Stdout) == "active" {
			st.ServiceActive = true
		}
	}

	if st.ServiceActive {
		if res, err := m.runner.Run(ctx, "docker", "ps", "-q"); err == nil {
			for _, line := range strings.Split(strings.TrimSpace(res.Stdout), "\n") {
				if strings.TrimSpace(line) != "" {
					st.RunningContainers++
				}
			}
		}

		loadedEnv := m.readLoadedDaemonEnv(ctx)
		if st.DropInExists {
			wantEnv := parseDropInEnv(st.DropInContent)
			matched := loadedEnv["HTTP_PROXY"] == wantEnv["HTTP_PROXY"] &&
				loadedEnv["HTTPS_PROXY"] == wantEnv["HTTPS_PROXY"] &&
				loadedEnv["NO_PROXY"] == wantEnv["NO_PROXY"] &&
				wantEnv["HTTP_PROXY"] != ""
			st.EffectiveInDaemon = matched
			st.RestartRequired = !matched
		} else {
			if loadedEnv["HTTP_PROXY"] != "" || loadedEnv["HTTPS_PROXY"] != "" {
				st.RestartRequired = true
			}
		}
	}

	return st, nil
}

// Apply writes or removes the managed docker.service drop-in and reloads systemd.
// It NEVER restarts dockerd automatically.
func (m *Manager) Apply(ctx context.Context, enabled bool, mixedPort int, noProxy []string) (ipc.DockerStatus, error) {
	if !enabled {
		if err := os.Remove(m.opts.DropInPath); err != nil && !errors.Is(err, os.ErrNotExist) {
			return ipc.DockerStatus{}, fmt.Errorf("remove docker drop-in: %w", err)
		}
	} else {
		content, err := RenderDropIn(mixedPort, noProxy)
		if err != nil {
			return ipc.DockerStatus{}, err
		}
		if err := execx.AtomicWriteFile(m.opts.DropInPath, []byte(content), 0o644, m.runner, true); err != nil {
			return ipc.DockerStatus{}, fmt.Errorf("write docker drop-in: %w", err)
		}
	}

	if m.runner != nil {
		if _, err := m.runner.LookPath("systemctl"); err == nil {
			if res, err := m.runner.Run(ctx, "systemctl", "daemon-reload"); err != nil {
				return ipc.DockerStatus{}, fmt.Errorf("systemctl daemon-reload: %w (%s)", err, strings.TrimSpace(res.Stderr))
			}
		}
	}
	st, err := m.Inspect(ctx)
	if err != nil {
		return st, err
	}
	if enabled && len(st.NoProxy) == 0 {
		st.NoProxy = config.NormalizeNoProxy(noProxy)
	}
	return st, nil
}

// Restart restarts dockerd via systemd and re-inspects the loaded proxy environment.
func (m *Manager) Restart(ctx context.Context) (ipc.DockerStatus, error) {
	if m.runner == nil {
		return ipc.DockerStatus{}, fmt.Errorf("runner not configured")
	}
	if res, err := m.runner.Run(ctx, "systemctl", "restart", "docker"); err != nil {
		return ipc.DockerStatus{}, fmt.Errorf("systemctl restart docker: %w (%s)", err, strings.TrimSpace(res.Stderr))
	}
	return m.Inspect(ctx)
}

func (m *Manager) readLoadedDaemonEnv(ctx context.Context) map[string]string {
	// Prefer live /proc/<MainPID>/environ on real Linux hosts so we accurately detect
	// whether dockerd has been restarted since daemon-reload.
	if res, err := m.runner.Run(ctx, "systemctl", "show", "-p", "MainPID", "docker"); err == nil {
		pidStr := strings.TrimPrefix(strings.TrimSpace(res.Stdout), "MainPID=")
		if pid, err := strconv.Atoi(pidStr); err == nil && pid > 0 {
			if envData, err := os.ReadFile(fmt.Sprintf("/proc/%d/environ", pid)); err == nil {
				return parseNullEnviron(envData)
			}
		}
	}
	// Fallback compatible with CentOS 7 systemd 219 (without --value).
	if res, err := m.runner.Run(ctx, "systemctl", "show", "-p", "Environment", "docker"); err == nil {
		line := strings.TrimSpace(res.Stdout)
		line = strings.TrimPrefix(line, "Environment=")
		return parseSpaceEnviron(line)
	}
	return map[string]string{}
}

func parseNullEnviron(data []byte) map[string]string {
	out := make(map[string]string)
	for _, entry := range strings.Split(string(data), "\x00") {
		if k, v, ok := strings.Cut(entry, "="); ok {
			out[k] = v
		}
	}
	return out
}

func parseSpaceEnviron(line string) map[string]string {
	out := make(map[string]string)
	for _, field := range strings.Fields(line) {
		field = strings.Trim(field, `"'`)
		if k, v, ok := strings.Cut(field, "="); ok {
			out[k] = strings.Trim(v, `"'`)
		}
	}
	return out
}

func parseDropInEnv(content string) map[string]string {
	out := make(map[string]string)
	for _, line := range strings.Split(content, "\n") {
		trim := strings.TrimSpace(line)
		if !strings.HasPrefix(trim, "Environment=") {
			continue
		}
		val := strings.TrimPrefix(trim, "Environment=")
		val = strings.Trim(val, `"'`)
		if k, v, ok := strings.Cut(val, "="); ok {
			out[k] = v
		}
	}
	return out
}

func readLiveRestore(daemonJSONPath string) bool {
	data, err := os.ReadFile(daemonJSONPath)
	if err != nil {
		return false
	}
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		return false
	}
	v, ok := doc["live-restore"].(bool)
	return ok && v
}
