package tui

import (
	"context"
	"time"

	"dclash-tui/internal/config"
	"dclash-tui/internal/mihomo"
	"dclash-tui/pkg/ipc"
)

// Backend abstracts daemon IPC so the Bubble Tea TUI runs identically against a live
// Unix socket daemon or the local --mock backend for testing/preview.
type Backend interface {
	Status(ctx context.Context) (ipc.StatusResponse, error)
	SetMode(ctx context.Context, mode string) error

	GetProxies(ctx context.Context) (map[string]mihomo.ProxyItem, error)
	SelectProxy(ctx context.Context, group, node string) error
	TestProxyDelay(ctx context.Context, name string) (int, error)

	ListSubs(ctx context.Context) ([]config.SubscriptionMeta, string, error)
	AddSub(ctx context.Context, req ipc.SubAddRequest) (config.SubscriptionMeta, error)
	UpdateSub(ctx context.Context, id string) (config.SubscriptionMeta, error)
	UseSub(ctx context.Context, id string) error
	RollbackSub(ctx context.Context) error
	DeleteSub(ctx context.Context, id string) error

	EnvUpdate(ctx context.Context, req ipc.EnvUpdateRequest) (ipc.EnvStatus, error)
	EnvMutateNoProxy(ctx context.Context, req ipc.NoProxyMutateRequest) (ipc.EnvStatus, error)

	DockerToggle(ctx context.Context, enabled bool) (ipc.DockerToggleResponse, error)
	DockerRestart(ctx context.Context) (ipc.DockerStatus, error)
	DockerMutateNoProxy(ctx context.Context, req ipc.NoProxyMutateRequest) (ipc.DockerToggleResponse, error)

	TProxyEnable(ctx context.Context, req ipc.TProxyEnableRequest) (ipc.TProxyEnableResponse, error)
	TProxyConfirm(ctx context.Context, txnID string) (ipc.TProxyStatus, error)
	TProxyDisable(ctx context.Context) (ipc.TProxyStatus, error)
	TProxyRules(ctx context.Context) (ipc.TProxyRulesResponse, error)

	GetConnections(ctx context.Context) (mihomo.ConnectionSnapshot, error)
	CloseConnection(ctx context.Context, id string) error
	CloseAllConnections(ctx context.Context) error

	DaemonLogs(ctx context.Context) ([]ipc.LogEntry, error)
	Doctor(ctx context.Context) (ipc.DoctorReport, error)

	KernelList(ctx context.Context) ([]ipc.KernelInfo, error)
	KernelCheck(ctx context.Context) (ipc.KernelCheckResponse, error)
	KernelUpgrade(ctx context.Context) (ipc.KernelUpgradeResponse, error)
	KernelImport(ctx context.Context, path string) (ipc.KernelInfo, error)
	KernelRollback(ctx context.Context) error
	GeoDataUpdate(ctx context.Context) (ipc.GeoDataStatus, error)
	GetOverride(ctx context.Context) (ipc.OverrideResponse, error)
	SaveOverride(ctx context.Context, content string) error
	ListOperators(ctx context.Context) ([]string, error)
	TrafficSample(ctx context.Context) (ipc.TrafficSample, error)
}

type tickMsg time.Time

type statusLoadedMsg struct {
	status ipc.StatusResponse
	err    error
}

type proxiesLoadedMsg struct {
	proxies map[string]mihomo.ProxyItem
	err     error
}

type subsLoadedMsg struct {
	subs     []config.SubscriptionMeta
	activeID string
	err      error
}

type connsLoadedMsg struct {
	snap mihomo.ConnectionSnapshot
	err  error
}

type logsLoadedMsg struct {
	logs []ipc.LogEntry
	err  error
}

type doctorLoadedMsg struct {
	report ipc.DoctorReport
	err    error
}

type settingsLoadedMsg struct {
	kernels   []ipc.KernelInfo
	operators []string
	override  ipc.OverrideResponse
	rules     []string
}

type trafficMsg struct {
	sample ipc.TrafficSample
}

type dockerToggleMsg struct {
	resp ipc.DockerToggleResponse
	err  error
}

type dockerRestartMsg struct {
	status ipc.DockerStatus
	err    error
}

type tproxyEnableMsg struct {
	resp ipc.TProxyEnableResponse
	err  error
}

type actionResultMsg struct {
	toast   string
	err     error
	refresh bool
}

type editorFinishedMsg struct {
	tmpPath string
	err     error
}
