package ipc

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"dclash-tui/internal/config"
	"github.com/gorilla/websocket"
)

// Client communicates with dclash daemon exclusively over its Unix domain socket.
type Client struct {
	socketPath string
	httpClient *http.Client
	wsDialer   *websocket.Dialer
}

// NewClient constructs a UDS IPC client.
func NewClient(socketPath string) *Client {
	if socketPath == "" {
		socketPath = config.DefaultSocketPath
	}
	dialFn := func(ctx context.Context, _, _ string) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, "unix", socketPath)
	}
	transport := &http.Transport{
		DialContext:           dialFn,
		MaxIdleConns:          16,
		IdleConnTimeout:       30 * time.Second,
		ResponseHeaderTimeout: 60 * time.Second,
	}
	return &Client{
		socketPath: socketPath,
		httpClient: &http.Client{Transport: transport},
		wsDialer: &websocket.Dialer{
			NetDialContext:   dialFn,
			HandshakeTimeout: 10 * time.Second,
		},
	}
}

// SocketPath returns the configured UDS path.
func (c *Client) SocketPath() string {
	return c.socketPath
}

func (c *Client) doJSON(ctx context.Context, method, path string, reqBody, respBody any) error {
	var bodyReader io.Reader
	if reqBody != nil {
		b, err := json.Marshal(reqBody)
		if err != nil {
			return fmt.Errorf("marshal request: %w", err)
		}
		bodyReader = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://dclash.local"+path, bodyReader)
	if err != nil {
		return err
	}
	if reqBody != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("connect daemon (%s): %w", c.socketPath, err)
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode >= 400 {
		var apiErr APIError
		if json.Unmarshal(raw, &apiErr) == nil && apiErr.Message != "" {
			if apiErr.StatusCode == 0 {
				apiErr.StatusCode = resp.StatusCode
			}
			return &apiErr
		}
		return &APIError{
			StatusCode: resp.StatusCode,
			Code:       "http_error",
			Message:    strings.TrimSpace(string(raw)),
		}
	}
	if respBody != nil && len(raw) > 0 {
		if err := json.Unmarshal(raw, respBody); err != nil {
			return fmt.Errorf("decode response %s: %w", path, err)
		}
	}
	return nil
}

func (c *Client) Status(ctx context.Context) (StatusResponse, error) {
	var out StatusResponse
	err := c.doJSON(ctx, http.MethodGet, "/api/v1/status", nil, &out)
	return out, err
}

func (c *Client) SetMode(ctx context.Context, mode string) error {
	return c.doJSON(ctx, http.MethodPost, "/api/v1/mode", ModeRequest{Mode: mode}, nil)
}

func (c *Client) ListSubs(ctx context.Context) ([]config.SubscriptionMeta, string, error) {
	var out struct {
		ActiveID      string                    `json:"active_id"`
		Subscriptions []config.SubscriptionMeta `json:"subscriptions"`
	}
	err := c.doJSON(ctx, http.MethodGet, "/api/v1/subscriptions", nil, &out)
	return out.Subscriptions, out.ActiveID, err
}

func (c *Client) AddSub(ctx context.Context, req SubAddRequest) (config.SubscriptionMeta, error) {
	var out config.SubscriptionMeta
	err := c.doJSON(ctx, http.MethodPost, "/api/v1/subscriptions", req, &out)
	return out, err
}

func (c *Client) ImportSub(ctx context.Context, req SubImportRequest) (config.SubscriptionMeta, error) {
	var out config.SubscriptionMeta
	err := c.doJSON(ctx, http.MethodPost, "/api/v1/subscriptions/import", req, &out)
	return out, err
}

func (c *Client) UpdateSub(ctx context.Context, id string) (config.SubscriptionMeta, error) {
	var out config.SubscriptionMeta
	err := c.doJSON(ctx, http.MethodPost, "/api/v1/subscriptions/"+url.PathEscape(id)+"/update", nil, &out)
	return out, err
}

func (c *Client) UseSub(ctx context.Context, id string) error {
	return c.doJSON(ctx, http.MethodPost, "/api/v1/subscriptions/use", SubUseRequest{ID: id}, nil)
}

func (c *Client) RollbackSub(ctx context.Context) error {
	return c.doJSON(ctx, http.MethodPost, "/api/v1/subscriptions/rollback", nil, nil)
}

func (c *Client) DeleteSub(ctx context.Context, id string) error {
	return c.doJSON(ctx, http.MethodDelete, "/api/v1/subscriptions/"+url.PathEscape(id), nil, nil)
}

func (c *Client) EnvStatus(ctx context.Context) (EnvStatus, error) {
	var out EnvStatus
	err := c.doJSON(ctx, http.MethodGet, "/api/v1/env", nil, &out)
	return out, err
}

func (c *Client) EnvUpdate(ctx context.Context, req EnvUpdateRequest) (EnvStatus, error) {
	var out EnvStatus
	err := c.doJSON(ctx, http.MethodPost, "/api/v1/env", req, &out)
	return out, err
}

func (c *Client) EnvMutateNoProxy(ctx context.Context, req NoProxyMutateRequest) (EnvStatus, error) {
	var out EnvStatus
	err := c.doJSON(ctx, http.MethodPost, "/api/v1/env/no-proxy", req, &out)
	return out, err
}

func (c *Client) DockerStatus(ctx context.Context) (DockerStatus, error) {
	var out DockerStatus
	err := c.doJSON(ctx, http.MethodGet, "/api/v1/docker", nil, &out)
	return out, err
}

func (c *Client) DockerToggle(ctx context.Context, req DockerToggleRequest) (DockerToggleResponse, error) {
	var out DockerToggleResponse
	err := c.doJSON(ctx, http.MethodPost, "/api/v1/docker/toggle", req, &out)
	return out, err
}

func (c *Client) DockerRestart(ctx context.Context) (DockerStatus, error) {
	var out DockerStatus
	err := c.doJSON(ctx, http.MethodPost, "/api/v1/docker/restart", nil, &out)
	return out, err
}

func (c *Client) DockerMutateNoProxy(ctx context.Context, req NoProxyMutateRequest) (DockerToggleResponse, error) {
	var out DockerToggleResponse
	err := c.doJSON(ctx, http.MethodPost, "/api/v1/docker/no-proxy", req, &out)
	return out, err
}

func (c *Client) TProxyStatus(ctx context.Context) (TProxyStatus, error) {
	var out TProxyStatus
	err := c.doJSON(ctx, http.MethodGet, "/api/v1/tproxy", nil, &out)
	return out, err
}

func (c *Client) TProxyEnable(ctx context.Context, req TProxyEnableRequest) (TProxyEnableResponse, error) {
	var out TProxyEnableResponse
	err := c.doJSON(ctx, http.MethodPost, "/api/v1/tproxy/enable", req, &out)
	return out, err
}

func (c *Client) TProxyConfirm(ctx context.Context, txnID string) (TProxyStatus, error) {
	var out TProxyStatus
	err := c.doJSON(ctx, http.MethodPost, "/api/v1/tproxy/confirm", TProxyConfirmRequest{TxnID: txnID}, &out)
	return out, err
}

func (c *Client) TProxyDisable(ctx context.Context) (TProxyStatus, error) {
	var out TProxyStatus
	err := c.doJSON(ctx, http.MethodPost, "/api/v1/tproxy/disable", nil, &out)
	return out, err
}

func (c *Client) TProxyRules(ctx context.Context) (TProxyRulesResponse, error) {
	var out TProxyRulesResponse
	err := c.doJSON(ctx, http.MethodGet, "/api/v1/tproxy/rules", nil, &out)
	return out, err
}

func (c *Client) KernelList(ctx context.Context) ([]KernelInfo, error) {
	var out struct {
		Kernels []KernelInfo `json:"kernels"`
	}
	err := c.doJSON(ctx, http.MethodGet, "/api/v1/kernel", nil, &out)
	return out.Kernels, err
}

func (c *Client) KernelImport(ctx context.Context, req KernelImportRequest) (KernelInfo, error) {
	var out KernelInfo
	err := c.doJSON(ctx, http.MethodPost, "/api/v1/kernel/import", req, &out)
	return out, err
}

func (c *Client) KernelDownload(ctx context.Context, req KernelDownloadRequest) (KernelInfo, error) {
	var out KernelInfo
	err := c.doJSON(ctx, http.MethodPost, "/api/v1/kernel/download", req, &out)
	return out, err
}

func (c *Client) KernelCheck(ctx context.Context, mirrorURL string) (KernelCheckResponse, error) {
	path := "/api/v1/kernel/check"
	if strings.TrimSpace(mirrorURL) != "" {
		path += "?mirror=" + url.QueryEscape(strings.TrimSpace(mirrorURL))
	}
	var out KernelCheckResponse
	err := c.doJSON(ctx, http.MethodGet, path, nil, &out)
	return out, err
}

func (c *Client) KernelUpgrade(ctx context.Context, req KernelUpgradeRequest) (KernelUpgradeResponse, error) {
	var out KernelUpgradeResponse
	err := c.doJSON(ctx, http.MethodPost, "/api/v1/kernel/upgrade", req, &out)
	return out, err
}

func (c *Client) KernelRemove(ctx context.Context, version string) error {
	return c.doJSON(ctx, http.MethodDelete, "/api/v1/kernel/"+url.PathEscape(version), nil, nil)
}

func (c *Client) KernelUse(ctx context.Context, version string) error {
	return c.doJSON(ctx, http.MethodPost, "/api/v1/kernel/use", KernelUseRequest{Version: version}, nil)
}

func (c *Client) KernelRollback(ctx context.Context) error {
	return c.doJSON(ctx, http.MethodPost, "/api/v1/kernel/rollback", nil, nil)
}

func (c *Client) GeoDataStatus(ctx context.Context) (GeoDataStatus, error) {
	var out GeoDataStatus
	err := c.doJSON(ctx, http.MethodGet, "/api/v1/geodata", nil, &out)
	return out, err
}

func (c *Client) GeoDataImport(ctx context.Context, req GeoDataImportRequest) (GeoDataStatus, error) {
	var out GeoDataStatus
	err := c.doJSON(ctx, http.MethodPost, "/api/v1/geodata/import", req, &out)
	return out, err
}

func (c *Client) GeoDataUpdate(ctx context.Context) (GeoDataStatus, error) {
	var out GeoDataStatus
	err := c.doJSON(ctx, http.MethodPost, "/api/v1/geodata/update", nil, &out)
	return out, err
}

func (c *Client) GetOverride(ctx context.Context) (OverrideResponse, error) {
	var out OverrideResponse
	err := c.doJSON(ctx, http.MethodGet, "/api/v1/override", nil, &out)
	return out, err
}

func (c *Client) SaveOverride(ctx context.Context, content string) error {
	return c.doJSON(ctx, http.MethodPut, "/api/v1/override", OverrideSaveRequest{Content: content}, nil)
}

func (c *Client) UpdateSettings(ctx context.Context, req SettingsUpdateRequest) (StatusResponse, error) {
	var out StatusResponse
	err := c.doJSON(ctx, http.MethodPut, "/api/v1/settings", req, &out)
	return out, err
}

func (c *Client) Doctor(ctx context.Context) (DoctorReport, error) {
	var out DoctorReport
	err := c.doJSON(ctx, http.MethodGet, "/api/v1/doctor", nil, &out)
	return out, err
}

func (c *Client) ListOperators(ctx context.Context) ([]string, error) {
	var out struct {
		Operators []string `json:"operators"`
	}
	err := c.doJSON(ctx, http.MethodGet, "/api/v1/operators", nil, &out)
	return out.Operators, err
}

func (c *Client) GrantOperator(ctx context.Context, username string) error {
	return c.doJSON(ctx, http.MethodPost, "/api/v1/operators/grant", OperatorRequest{Username: username}, nil)
}

func (c *Client) RevokeOperator(ctx context.Context, username string) error {
	return c.doJSON(ctx, http.MethodPost, "/api/v1/operators/revoke", OperatorRequest{Username: username}, nil)
}

func (c *Client) DaemonLogs(ctx context.Context) ([]LogEntry, error) {
	var out struct {
		Logs []LogEntry `json:"logs"`
	}
	err := c.doJSON(ctx, http.MethodGet, "/api/v1/logs/daemon", nil, &out)
	return out.Logs, err
}

// MihomoProxyRequest sends a REST call through the daemon's authenticated /api/v1/mihomo/ reverse proxy.
func (c *Client) MihomoProxyRequest(ctx context.Context, method, mihomoPath string, reqBody, respBody any) error {
	if !strings.HasPrefix(mihomoPath, "/") {
		mihomoPath = "/" + mihomoPath
	}
	return c.doJSON(ctx, method, "/api/v1/mihomo"+mihomoPath, reqBody, respBody)
}

// DialMihomoWS dials a Mihomo WebSocket stream (e.g. "/traffic", "/logs?level=info", "/connections") over UDS.
func (c *Client) DialMihomoWS(ctx context.Context, mihomoPath string) (*websocket.Conn, error) {
	if !strings.HasPrefix(mihomoPath, "/") {
		mihomoPath = "/" + mihomoPath
	}
	conn, resp, err := c.wsDialer.DialContext(ctx, "ws://dclash.local/api/v1/mihomo"+mihomoPath, nil)
	if err != nil {
		if resp != nil {
			defer resp.Body.Close()
			return nil, fmt.Errorf("ws dial %s (HTTP %d): %w", mihomoPath, resp.StatusCode, err)
		}
		return nil, fmt.Errorf("ws dial %s: %w", mihomoPath, err)
	}
	return conn, nil
}
