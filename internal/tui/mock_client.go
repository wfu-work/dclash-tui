package tui

import (
	"context"
	"fmt"
	"math/rand"
	"strings"
	"sync"
	"time"

	"dclash-tui/internal/config"
	"dclash-tui/internal/mihomo"
	"dclash-tui/pkg/ipc"
)

// MockBackend provides an interactive in-memory daemon for `dclash --mock` and TUI tests.
type MockBackend struct {
	mu                 sync.Mutex
	role               ipc.Role
	mode               string
	envEnabled         bool
	yumEnabled         bool
	gitEnabled         bool
	envNoProxy         []string
	dockerEnabled      bool
	dockerRestartReq   bool
	dockerNoProxy      []string
	dockerRestartCount int
	tproxyState        string
	tproxyEngine       string
	tproxyTxn          string
	tproxyConfirmCount int
	tproxyDisableCount int
	kernelUpgradeCount int
	subs               []config.SubscriptionMeta
	activeSubID        string
	proxies            map[string]mihomo.ProxyItem
	overrideContent    string
}

// NewMockBackend constructs realistic sample CentOS 7 state for local preview and automated tests.
func NewMockBackend(role ipc.Role) *MockBackend {
	return &MockBackend{
		role:          role,
		mode:          config.ModeRule,
		envEnabled:    true,
		yumEnabled:    true,
		envNoProxy:    append([]string(nil), config.DefaultNoProxy...),
		dockerEnabled: false,
		dockerNoProxy: append([]string(nil), config.DefaultNoProxy...),
		tproxyState:   "off",
		tproxyEngine:  config.EngineRedirect,
		activeSubID:   "sub-vpnsh",
		subs: []config.SubscriptionMeta{
			{
				ID:        "sub-vpnsh",
				Name:      "轻梭主线订阅",
				URL:       "https://vpnsh.example.com/sub/demo",
				Source:    "url",
				NodeCount: 4,
				UpdatedAt: time.Now().Add(-20 * time.Minute),
				Userinfo: &config.Userinfo{
					Upload:   18 << 30,
					Download: 70 << 30,
					Total:    500 << 30,
					Expire:   time.Now().Add(90 * 24 * time.Hour).Unix(),
				},
			},
			{
				ID:        "sub-backup",
				Name:      "备用专线订阅",
				URL:       "https://backup.example.com/sub/demo",
				Source:    "url",
				NodeCount: 2,
				UpdatedAt: time.Now().Add(-3 * time.Hour),
			},
		},
		proxies: map[string]mihomo.ProxyItem{
			"Proxy": {
				Name: "Proxy",
				Type: "Selector",
				Now:  "香港中转-美国原生",
				All:  []string{"香港中转-美国原生", "香港原生 01", "日本东京 02", "新加坡 01"},
			},
			"香港中转-美国原生": {Name: "香港中转-美国原生", Type: "VLESS", History: []mihomo.DelayHistory{{Delay: 42}}},
			"香港原生 01":   {Name: "香港原生 01", Type: "VLESS", History: []mihomo.DelayHistory{{Delay: 35}}},
			"日本东京 02":   {Name: "日本东京 02", Type: "Hysteria2", History: []mihomo.DelayHistory{{Delay: 68}}},
			"新加坡 01":    {Name: "新加坡 01", Type: "Trojan", History: []mihomo.DelayHistory{{Delay: 95}}},
		},
		overrideContent: "# Local override rules\nrules:\n  - DOMAIN-SUFFIX,internal.corp,DIRECT\n",
	}
}

func (m *MockBackend) CurrentMode() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.mode
}

func (m *MockBackend) DockerRestartCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.dockerRestartCount
}

func (m *MockBackend) TProxyConfirmCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.tproxyConfirmCount
}

func (m *MockBackend) TProxyDisableCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.tproxyDisableCount
}

func (m *MockBackend) KernelUpgradeCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.kernelUpgradeCount
}

func (m *MockBackend) checkAdmin() error {
	if m.role != ipc.RoleAdmin {
		return &ipc.APIError{
			StatusCode:   403,
			Code:         "forbidden",
			Message:      "该操作需要管理员权限，请使用 sudo dclash",
			RequiredRole: ipc.RoleAdmin,
		}
	}
	return nil
}

func (m *MockBackend) Status(_ context.Context) (ipc.StatusResponse, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var active *config.SubscriptionMeta
	for i := range m.subs {
		if m.subs[i].ID == m.activeSubID {
			cp := m.subs[i]
			active = &cp
			break
		}
	}
	return ipc.StatusResponse{
		Role:           m.role,
		DaemonVersion:  "v0.1.0-mock",
		OSPretty:       "CentOS Linux 7 (Core)",
		KernelRelease:  "3.10.0-1160.el7.x86_64",
		Mode:           m.mode,
		MihomoRunning:  true,
		MihomoVersion:  "v1.19.1",
		MixedPort:      7890,
		RedirPort:      7893,
		TProxyPort:     7894,
		DNSPort:        1053,
		ControllerPort: 19090,
		AutoUpdateMin:  360,
		ActiveSub:      active,
		Env: ipc.EnvStatus{
			Enabled:       m.envEnabled,
			ProfileActive: m.envEnabled,
			YumEnabled:    m.yumEnabled,
			YumActive:     m.yumEnabled,
			GitEnabled:    m.gitEnabled,
			MixedPort:     7890,
			NoProxy:       append([]string(nil), m.envNoProxy...),
		},
		Docker: ipc.DockerStatus{
			Installed:         true,
			ServiceActive:     true,
			Enabled:           m.dockerEnabled,
			DropInExists:      m.dockerEnabled,
			EffectiveInDaemon: m.dockerEnabled && !m.dockerRestartReq,
			RestartRequired:   m.dockerRestartReq,
			RunningContainers: 3,
			LiveRestore:       false,
			NoProxy:           append([]string(nil), m.dockerNoProxy...),
		},
		TProxy: ipc.TProxyStatus{
			State:             m.tproxyState,
			PersistedEnabled:  m.tproxyState == "active",
			Engine:            m.tproxyEngine,
			TxnID:             m.tproxyTxn,
			SSHPorts:          []int{22},
			BypassOutboundSSH: true,
		},
		GeoData: ipc.GeoDataStatus{
			GeoIPPresent:   true,
			GeoIPSize:      4200000,
			GeoSitePresent: true,
			GeoSiteSize:    6800000,
		},
	}, nil
}

func (m *MockBackend) SetMode(_ context.Context, mode string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.mode = mode
	return nil
}

func (m *MockBackend) GetProxies(_ context.Context) (map[string]mihomo.ProxyItem, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make(map[string]mihomo.ProxyItem, len(m.proxies))
	for k, v := range m.proxies {
		out[k] = v
	}
	return out, nil
}

func (m *MockBackend) SelectProxy(_ context.Context, group, node string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if g, ok := m.proxies[group]; ok {
		g.Now = node
		m.proxies[group] = g
	}
	return nil
}

func (m *MockBackend) TestProxyDelay(_ context.Context, name string) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	d := 25 + rand.Intn(85)
	if p, ok := m.proxies[name]; ok {
		p.History = append(p.History, mihomo.DelayHistory{Delay: d})
		m.proxies[name] = p
	}
	return d, nil
}

func (m *MockBackend) ListSubs(_ context.Context) ([]config.SubscriptionMeta, string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]config.SubscriptionMeta(nil), m.subs...), m.activeSubID, nil
}

func (m *MockBackend) AddSub(_ context.Context, req ipc.SubAddRequest) (config.SubscriptionMeta, error) {
	if err := m.checkAdmin(); err != nil {
		return config.SubscriptionMeta{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	name := req.Name
	if name == "" {
		name = "新订阅"
	}
	sub := config.SubscriptionMeta{
		ID:        fmt.Sprintf("sub-%d", len(m.subs)+1),
		Name:      name,
		URL:       req.URL,
		Source:    "url",
		NodeCount: 5,
		UpdatedAt: time.Now(),
	}
	m.subs = append(m.subs, sub)
	if req.Activate {
		m.activeSubID = sub.ID
	}
	return sub, nil
}

func (m *MockBackend) UpdateSub(_ context.Context, id string) (config.SubscriptionMeta, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.subs {
		if m.subs[i].ID == id {
			m.subs[i].UpdatedAt = time.Now()
			return m.subs[i], nil
		}
	}
	return config.SubscriptionMeta{}, fmt.Errorf("not found")
}

func (m *MockBackend) UseSub(_ context.Context, id string) error {
	if err := m.checkAdmin(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.activeSubID = id
	return nil
}

func (m *MockBackend) RollbackSub(_ context.Context) error { return m.checkAdmin() }

func (m *MockBackend) DeleteSub(_ context.Context, id string) error {
	if err := m.checkAdmin(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if id == m.activeSubID {
		return fmt.Errorf("不能删除当前激活订阅")
	}
	var next []config.SubscriptionMeta
	for _, s := range m.subs {
		if s.ID != id {
			next = append(next, s)
		}
	}
	m.subs = next
	return nil
}

func (m *MockBackend) EnvUpdate(_ context.Context, req ipc.EnvUpdateRequest) (ipc.EnvStatus, error) {
	if err := m.checkAdmin(); err != nil {
		return ipc.EnvStatus{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if req.Enabled != nil {
		m.envEnabled = *req.Enabled
	}
	if req.YumEnabled != nil {
		m.yumEnabled = *req.YumEnabled
	}
	if req.GitEnabled != nil {
		m.gitEnabled = *req.GitEnabled
	}
	return ipc.EnvStatus{Enabled: m.envEnabled, ProfileActive: m.envEnabled, YumEnabled: m.yumEnabled, YumActive: m.yumEnabled, GitEnabled: m.gitEnabled, MixedPort: 7890, NoProxy: m.envNoProxy}, nil
}

func (m *MockBackend) EnvMutateNoProxy(_ context.Context, req ipc.NoProxyMutateRequest) (ipc.EnvStatus, error) {
	if err := m.checkAdmin(); err != nil {
		return ipc.EnvStatus{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if req.Action == "add" {
		m.envNoProxy = config.NormalizeNoProxy(append(m.envNoProxy, req.Entry))
	}
	return ipc.EnvStatus{Enabled: m.envEnabled, NoProxy: m.envNoProxy}, nil
}

func (m *MockBackend) DockerToggle(_ context.Context, enabled bool) (ipc.DockerToggleResponse, error) {
	if err := m.checkAdmin(); err != nil {
		return ipc.DockerToggleResponse{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.dockerEnabled = enabled
	m.dockerRestartReq = true
	return ipc.DockerToggleResponse{
		Status: ipc.DockerStatus{
			Installed:         true,
			ServiceActive:     true,
			Enabled:           enabled,
			DropInExists:      enabled,
			RestartRequired:   true,
			RunningContainers: 3,
			LiveRestore:       false,
			NoProxy:           m.dockerNoProxy,
		},
	}, nil
}

func (m *MockBackend) DockerRestart(_ context.Context) (ipc.DockerStatus, error) {
	if err := m.checkAdmin(); err != nil {
		return ipc.DockerStatus{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.dockerRestartCount++
	m.dockerRestartReq = false
	return ipc.DockerStatus{
		Installed:         true,
		ServiceActive:     true,
		Enabled:           m.dockerEnabled,
		DropInExists:      m.dockerEnabled,
		EffectiveInDaemon: m.dockerEnabled,
		RestartRequired:   false,
		RunningContainers: 3,
		NoProxy:           m.dockerNoProxy,
	}, nil
}

func (m *MockBackend) DockerMutateNoProxy(_ context.Context, req ipc.NoProxyMutateRequest) (ipc.DockerToggleResponse, error) {
	if err := m.checkAdmin(); err != nil {
		return ipc.DockerToggleResponse{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if req.Action == "add" {
		m.dockerNoProxy = config.NormalizeNoProxy(append(m.dockerNoProxy, req.Entry))
	}
	return ipc.DockerToggleResponse{Status: ipc.DockerStatus{Enabled: m.dockerEnabled, NoProxy: m.dockerNoProxy}}, nil
}

func (m *MockBackend) TProxyEnable(_ context.Context, req ipc.TProxyEnableRequest) (ipc.TProxyEnableResponse, error) {
	if err := m.checkAdmin(); err != nil {
		return ipc.TProxyEnableResponse{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if req.Engine != "" {
		m.tproxyEngine = req.Engine
	}
	m.tproxyTxn = "mock-txn-01"
	m.tproxyState = "pending_confirm"
	return ipc.TProxyEnableResponse{
		Status: ipc.TProxyStatus{
			State:           "pending_confirm",
			Engine:          m.tproxyEngine,
			TxnID:           m.tproxyTxn,
			RemainingSec:    30,
			ConfirmDeadline: time.Now().Add(30 * time.Second),
		},
	}, nil
}

func (m *MockBackend) TProxyConfirm(_ context.Context, _ string) (ipc.TProxyStatus, error) {
	if err := m.checkAdmin(); err != nil {
		return ipc.TProxyStatus{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.tproxyConfirmCount++
	m.tproxyState = "active"
	return ipc.TProxyStatus{State: "active", PersistedEnabled: true, Engine: m.tproxyEngine}, nil
}

func (m *MockBackend) TProxyDisable(_ context.Context) (ipc.TProxyStatus, error) {
	if err := m.checkAdmin(); err != nil {
		return ipc.TProxyStatus{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.tproxyDisableCount++
	m.tproxyState = "off"
	return ipc.TProxyStatus{State: "off", Engine: m.tproxyEngine}, nil
}

func (m *MockBackend) TProxyRules(_ context.Context) (ipc.TProxyRulesResponse, error) {
	return ipc.TProxyRulesResponse{
		Engine: m.tproxyEngine,
		Rules: []string{
			"-N DCLASH_OUT",
			"-A DCLASH_OUT -m owner --uid-owner 995 -j RETURN",
			"-A DCLASH_OUT -p tcp --sport 22 -j RETURN",
			"-A DCLASH_OUT -p tcp ! -d 198.18.0.0/15 --dport 22 -j RETURN",
			"-A DCLASH_OUT -p tcp -j REDIRECT --to-ports 7893",
		},
	}, nil
}

func (m *MockBackend) GetConnections(_ context.Context) (mihomo.ConnectionSnapshot, error) {
	return mihomo.ConnectionSnapshot{
		UploadTotal:   24 << 20,
		DownloadTotal: 186 << 20,
		Connections: []mihomo.ConnectionItem{
			{ID: "c1", Upload: 12000, Download: 840000, Chains: []string{"香港中转-美国原生", "Proxy"}, Rule: "DOMAIN-SUFFIX", RuleBody: "github.com", Metadata: mihomo.ConnectionMetadata{Host: "github.com", DestinationPort: "443"}},
			{ID: "c2", Upload: 5400, Download: 12400000, Chains: []string{"香港中转-美国原生", "Proxy"}, Rule: "DOMAIN-SUFFIX", RuleBody: "docker.io", Metadata: mihomo.ConnectionMetadata{Host: "registry-1.docker.io", DestinationPort: "443"}},
		},
	}, nil
}

func (m *MockBackend) CloseConnection(_ context.Context, _ string) error { return nil }
func (m *MockBackend) CloseAllConnections(_ context.Context) error       { return nil }

func (m *MockBackend) DaemonLogs(_ context.Context) ([]ipc.LogEntry, error) {
	now := time.Now()
	return []ipc.LogEntry{
		{Time: now.Add(-30 * time.Second), Source: "daemon", Level: "info", Message: "dclash daemon listening on /run/dclash/dclash.sock"},
		{Time: now.Add(-15 * time.Second), Source: "mihomo", Level: "info", Message: "TCP proxy match github.com:443 -> 香港中转-美国原生"},
		{Time: now.Add(-5 * time.Second), Source: "daemon", Level: "info", Message: "scheduled drift check passed (CentOS 7 iptables OK)"},
	}, nil
}

func (m *MockBackend) Doctor(_ context.Context) (ipc.DoctorReport, error) {
	return ipc.DoctorReport{
		GeneratedAt: time.Now(),
		OKCount:     5,
		WarnCount:   1,
		Checks: []ipc.DoctorCheck{
			{Category: "System", Name: "Linux Kernel", Status: "OK", Detail: "3.10.0-1160.el7.x86_64 (redirect 推荐)"},
			{Category: "Kernel", Name: "Mihomo Controller API", Status: "OK", Detail: "在线 (v1.19.1, 127.0.0.1:19090)"},
			{Category: "DNS", Name: "宿主机 /etc/resolv.conf", Status: "OK", Detail: "上游: 100.100.2.136 | 搜索域已保留直连"},
			{Category: "ProxyModes", Name: "SSH 防锁死端口", Status: "OK", Detail: "已自动保护入站端口: [22]"},
			{Category: "ProxyModes", Name: "Docker 拉镜像代理", Status: "WARN", Detail: "drop-in 待重启生效", Remediation: "请在代理模式页二次确认重启 dockerd"},
			{Category: "Connectivity", Name: "github", Status: "OK", Detail: "经代理 HTTP 200 (118ms)", LatencyMs: 118},
		},
	}, nil
}

func (m *MockBackend) KernelList(_ context.Context) ([]ipc.KernelInfo, error) {
	return []ipc.KernelInfo{
		{Version: "v1.19.1", Path: "/var/lib/dclash/kernels/mihomo-v1.19.1", Active: true, SizeBytes: 24 << 20},
		{Version: "v1.18.9", Path: "/var/lib/dclash/kernels/mihomo-v1.18.9", Active: false, SizeBytes: 23 << 20},
	}, nil
}

func (m *MockBackend) KernelCheck(_ context.Context) (ipc.KernelCheckResponse, error) {
	return ipc.KernelCheckResponse{
		CurrentVersion:  "v1.19.1",
		LatestVersion:   "v1.19.2",
		UpdateAvailable: true,
		ReleaseURL:      "https://github.com/MetaCubeX/mihomo/releases/tag/v1.19.2",
	}, nil
}

func (m *MockBackend) KernelUpgrade(_ context.Context) (ipc.KernelUpgradeResponse, error) {
	if err := m.checkAdmin(); err != nil {
		return ipc.KernelUpgradeResponse{}, err
	}
	m.mu.Lock()
	m.kernelUpgradeCount++
	m.mu.Unlock()
	return ipc.KernelUpgradeResponse{
		PreviousVersion: "v1.19.1",
		CurrentVersion:  "v1.19.2",
		Upgraded:        true,
		GeoDataUpdated:  true,
		Message:         "内核已升级: v1.19.1 -> v1.19.2",
	}, nil
}

func (m *MockBackend) KernelImport(_ context.Context, path string) (ipc.KernelInfo, error) {
	if err := m.checkAdmin(); err != nil {
		return ipc.KernelInfo{}, err
	}
	return ipc.KernelInfo{Version: "v1.19.2", Path: strings.TrimSpace(path), Active: true}, nil
}

func (m *MockBackend) KernelRollback(_ context.Context) error { return m.checkAdmin() }

func (m *MockBackend) GeoDataUpdate(_ context.Context) (ipc.GeoDataStatus, error) {
	if err := m.checkAdmin(); err != nil {
		return ipc.GeoDataStatus{}, err
	}
	return ipc.GeoDataStatus{GeoIPPresent: true, GeoIPSize: 4300000, GeoSitePresent: true, GeoSiteSize: 6900000}, nil
}

func (m *MockBackend) GetOverride(_ context.Context) (ipc.OverrideResponse, error) {
	return ipc.OverrideResponse{Path: "/etc/dclash/override.yaml", Content: m.overrideContent}, nil
}

func (m *MockBackend) SaveOverride(_ context.Context, content string) error {
	if err := m.checkAdmin(); err != nil {
		return err
	}
	m.overrideContent = content
	return nil
}

func (m *MockBackend) ListOperators(_ context.Context) ([]string, error) {
	return []string{"ops"}, nil
}

func (m *MockBackend) TrafficSample(_ context.Context) (ipc.TrafficSample, error) {
	return ipc.TrafficSample{
		Up:   int64(40000 + rand.Intn(280000)),
		Down: int64(250000 + rand.Intn(2800000)),
	}, nil
}
