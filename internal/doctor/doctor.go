package doctor

import (
	"context"
	"time"

	"dclash-tui/internal/config"
	"dclash-tui/internal/mihomo"
	"dclash-tui/internal/sysproxy/docker"
	"dclash-tui/internal/sysproxy/execx"
	"dclash-tui/internal/sysproxy/shell"
	"dclash-tui/internal/sysproxy/tproxy"
	"dclash-tui/pkg/ipc"
)

// ProbeTarget defines a single connectivity test target.
type ProbeTarget struct {
	Name     string
	URL      string
	UseProxy bool
}

// DefaultProbeTargets are the standard live probes for CentOS 7 servers.
var DefaultProbeTargets = []ProbeTarget{
	{Name: "github", URL: "https://github.com", UseProxy: true},
	{Name: "docker_hub", URL: "https://registry-1.docker.io/v2/", UseProxy: true},
	{Name: "direct_cn", URL: "https://www.baidu.com", UseProxy: false},
}

// Deps supplies all components inspected by Doctor.
type Deps struct {
	Config       config.Config
	State        config.State
	Paths        config.Paths
	Runner       execx.Runner
	ShellMgr     *shell.Manager
	DockerMgr    *docker.Manager
	TProxyEng    *tproxy.Engine
	KernelMgr    *mihomo.KernelManager
	GeoMgr       *mihomo.GeoDataManager
	MihomoAPI    *mihomo.APIClient
	ResolvPath   string
	ProxyURL     string
	ProbeTargets []ProbeTarget
	ProbeTimeout time.Duration
}

// Runner executes system, proxy-mode, and connectivity checks.
type Runner struct {
	deps Deps
}

// New creates a Doctor runner.
func New(deps Deps) *Runner {
	if deps.ProbeTimeout <= 0 {
		deps.ProbeTimeout = 4 * time.Second
	}
	if deps.ProbeTargets == nil {
		deps.ProbeTargets = DefaultProbeTargets
	}
	if deps.ResolvPath == "" {
		deps.ResolvPath = deps.Paths.ResolvConfFile
	}
	return &Runner{deps: deps}
}

// Run executes all diagnostic categories and summarizes OK/WARN/FAIL totals.
func (r *Runner) Run(ctx context.Context) ipc.DoctorReport {
	rep := ipc.DoctorReport{
		GeneratedAt: time.Now().UTC(),
	}
	add := func(c ipc.DoctorCheck) {
		rep.Checks = append(rep.Checks, c)
		switch c.Status {
		case "OK":
			rep.OKCount++
		case "WARN":
			rep.WarnCount++
		default:
			rep.FailCount++
		}
	}

	for _, c := range r.checkSystem(ctx) {
		add(c)
	}
	for _, c := range r.checkKernelAndGeo(ctx) {
		add(c)
	}
	for _, c := range r.checkDNS() {
		add(c)
	}
	for _, c := range r.checkProxyModes(ctx) {
		add(c)
	}
	for _, c := range r.checkConnectivity(ctx) {
		add(c)
	}
	return rep
}
