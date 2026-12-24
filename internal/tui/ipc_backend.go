package tui

import (
	"context"
	"net/http"
	"net/url"

	"dclash-tui/internal/config"
	"dclash-tui/internal/mihomo"
	"dclash-tui/pkg/ipc"
)

// IPCBackend adapts *ipc.Client to the TUI Backend interface.
type IPCBackend struct {
	client *ipc.Client
}

// NewIPCBackend wraps a UDS IPC client for live TUI operation.
func NewIPCBackend(socketPath string) *IPCBackend {
	return &IPCBackend{client: ipc.NewClient(socketPath)}
}

func (b *IPCBackend) Status(ctx context.Context) (ipc.StatusResponse, error) {
	return b.client.Status(ctx)
}
func (b *IPCBackend) SetMode(ctx context.Context, mode string) error {
	return b.client.SetMode(ctx, mode)
}
func (b *IPCBackend) GetProxies(ctx context.Context) (map[string]mihomo.ProxyItem, error) {
	var out struct {
		Proxies map[string]mihomo.ProxyItem `json:"proxies"`
	}
	err := b.client.MihomoProxyRequest(ctx, http.MethodGet, "/proxies", nil, &out)
	return out.Proxies, err
}
func (b *IPCBackend) SelectProxy(ctx context.Context, group, node string) error {
	return b.client.MihomoProxyRequest(ctx, http.MethodPut, "/proxies/"+url.PathEscape(group), map[string]string{"name": node}, nil)
}
func (b *IPCBackend) TestProxyDelay(ctx context.Context, name string) (int, error) {
	var out struct {
		Delay int `json:"delay"`
	}
	path := "/proxies/" + url.PathEscape(name) + "/delay?url=http%3A%2F%2Fwww.gstatic.com%2Fgenerate_204&timeout=4000"
	err := b.client.MihomoProxyRequest(ctx, http.MethodGet, path, nil, &out)
	return out.Delay, err
}
func (b *IPCBackend) ListSubs(ctx context.Context) ([]config.SubscriptionMeta, string, error) {
	return b.client.ListSubs(ctx)
}
func (b *IPCBackend) AddSub(ctx context.Context, req ipc.SubAddRequest) (config.SubscriptionMeta, error) {
	return b.client.AddSub(ctx, req)
}
func (b *IPCBackend) UpdateSub(ctx context.Context, id string) (config.SubscriptionMeta, error) {
	return b.client.UpdateSub(ctx, id)
}
func (b *IPCBackend) UseSub(ctx context.Context, id string) error {
	return b.client.UseSub(ctx, id)
}
func (b *IPCBackend) RollbackSub(ctx context.Context) error {
	return b.client.RollbackSub(ctx)
}
func (b *IPCBackend) DeleteSub(ctx context.Context, id string) error {
	return b.client.DeleteSub(ctx, id)
}
func (b *IPCBackend) EnvUpdate(ctx context.Context, req ipc.EnvUpdateRequest) (ipc.EnvStatus, error) {
	return b.client.EnvUpdate(ctx, req)
}
func (b *IPCBackend) EnvMutateNoProxy(ctx context.Context, req ipc.NoProxyMutateRequest) (ipc.EnvStatus, error) {
	return b.client.EnvMutateNoProxy(ctx, req)
}
func (b *IPCBackend) DockerToggle(ctx context.Context, enabled bool) (ipc.DockerToggleResponse, error) {
	return b.client.DockerToggle(ctx, ipc.DockerToggleRequest{Enabled: enabled})
}
func (b *IPCBackend) DockerRestart(ctx context.Context) (ipc.DockerStatus, error) {
	return b.client.DockerRestart(ctx)
}
func (b *IPCBackend) DockerMutateNoProxy(ctx context.Context, req ipc.NoProxyMutateRequest) (ipc.DockerToggleResponse, error) {
	return b.client.DockerMutateNoProxy(ctx, req)
}
func (b *IPCBackend) TProxyEnable(ctx context.Context, req ipc.TProxyEnableRequest) (ipc.TProxyEnableResponse, error) {
	return b.client.TProxyEnable(ctx, req)
}
func (b *IPCBackend) TProxyConfirm(ctx context.Context, txnID string) (ipc.TProxyStatus, error) {
	return b.client.TProxyConfirm(ctx, txnID)
}
func (b *IPCBackend) TProxyDisable(ctx context.Context) (ipc.TProxyStatus, error) {
	return b.client.TProxyDisable(ctx)
}
func (b *IPCBackend) TProxyRules(ctx context.Context) (ipc.TProxyRulesResponse, error) {
	return b.client.TProxyRules(ctx)
}
func (b *IPCBackend) GetConnections(ctx context.Context) (mihomo.ConnectionSnapshot, error) {
	var snap mihomo.ConnectionSnapshot
	err := b.client.MihomoProxyRequest(ctx, http.MethodGet, "/connections", nil, &snap)
	return snap, err
}
func (b *IPCBackend) CloseConnection(ctx context.Context, id string) error {
	return b.client.MihomoProxyRequest(ctx, http.MethodDelete, "/connections/"+url.PathEscape(id), nil, nil)
}
func (b *IPCBackend) CloseAllConnections(ctx context.Context) error {
	return b.client.MihomoProxyRequest(ctx, http.MethodDelete, "/connections", nil, nil)
}
func (b *IPCBackend) DaemonLogs(ctx context.Context) ([]ipc.LogEntry, error) {
	return b.client.DaemonLogs(ctx)
}
func (b *IPCBackend) Doctor(ctx context.Context) (ipc.DoctorReport, error) {
	return b.client.Doctor(ctx)
}
func (b *IPCBackend) KernelList(ctx context.Context) ([]ipc.KernelInfo, error) {
	return b.client.KernelList(ctx)
}
func (b *IPCBackend) KernelCheck(ctx context.Context) (ipc.KernelCheckResponse, error) {
	return b.client.KernelCheck(ctx, "")
}
func (b *IPCBackend) KernelUpgrade(ctx context.Context) (ipc.KernelUpgradeResponse, error) {
	return b.client.KernelUpgrade(ctx, ipc.KernelUpgradeRequest{WithGeoData: true})
}
func (b *IPCBackend) KernelImport(ctx context.Context, path string) (ipc.KernelInfo, error) {
	return b.client.KernelImport(ctx, ipc.KernelImportRequest{Path: path, Activate: true})
}
func (b *IPCBackend) KernelRollback(ctx context.Context) error {
	return b.client.KernelRollback(ctx)
}
func (b *IPCBackend) GeoDataUpdate(ctx context.Context) (ipc.GeoDataStatus, error) {
	return b.client.GeoDataUpdate(ctx)
}
func (b *IPCBackend) GetOverride(ctx context.Context) (ipc.OverrideResponse, error) {
	return b.client.GetOverride(ctx)
}
func (b *IPCBackend) SaveOverride(ctx context.Context, content string) error {
	return b.client.SaveOverride(ctx, content)
}
func (b *IPCBackend) ListOperators(ctx context.Context) ([]string, error) {
	return b.client.ListOperators(ctx)
}
func (b *IPCBackend) TrafficSample(ctx context.Context) (ipc.TrafficSample, error) {
	conn, err := b.client.DialMihomoWS(ctx, "/traffic")
	if err != nil {
		return ipc.TrafficSample{}, err
	}
	defer conn.Close()
	var s ipc.TrafficSample
	err = conn.ReadJSON(&s)
	return s, err
}
