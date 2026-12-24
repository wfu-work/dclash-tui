package mihomo

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/gorilla/websocket"
)

// ProxyItem represents a Mihomo proxy node or proxy group.
type ProxyItem struct {
	Name    string         `json:"name"`
	Type    string         `json:"type"`
	Now     string         `json:"now,omitempty"`
	All     []string       `json:"all,omitempty"`
	History []DelayHistory `json:"history,omitempty"`
}

// DelayHistory stores latency test samples reported by Mihomo.
type DelayHistory struct {
	Time  string `json:"time"`
	Delay int    `json:"delay"`
}

// ConnectionSnapshot represents GET /connections output.
type ConnectionSnapshot struct {
	DownloadTotal int64            `json:"downloadTotal"`
	UploadTotal   int64            `json:"uploadTotal"`
	Connections   []ConnectionItem `json:"connections"`
}

// ConnectionItem describes an active Mihomo connection.
type ConnectionItem struct {
	ID       string             `json:"id"`
	Upload   int64              `json:"upload"`
	Download int64              `json:"download"`
	Start    string             `json:"start"`
	Chains   []string           `json:"chains"`
	Rule     string             `json:"rule"`
	RuleBody string             `json:"rulePayload"`
	Metadata ConnectionMetadata `json:"metadata"`
}

// ConnectionMetadata contains network metadata for an active connection.
type ConnectionMetadata struct {
	Network         string `json:"network"`
	Type            string `json:"type"`
	SourceIP        string `json:"sourceIP"`
	DestinationIP   string `json:"destinationIP"`
	SourcePort      string `json:"sourcePort"`
	DestinationPort string `json:"destinationPort"`
	Host            string `json:"host"`
	ProcessPath     string `json:"processPath"`
}

// RuleItem describes a Mihomo routing rule.
type RuleItem struct {
	Type    string `json:"type"`
	Payload string `json:"payload"`
	Proxy   string `json:"proxy"`
}

// APIClient communicates with Mihomo's loopback external controller.
type APIClient struct {
	baseURL string
	secret  string
	http    *http.Client
}

// NewAPIClient constructs a typed Mihomo REST/WS API client.
func NewAPIClient(baseURL, secret string) *APIClient {
	return &APIClient{
		baseURL: strings.TrimRight(baseURL, "/"),
		secret:  secret,
		http:    &http.Client{Timeout: 10 * time.Second},
	}
}

// BaseURL returns the controller base URL.
func (c *APIClient) BaseURL() string { return c.baseURL }

// Secret returns the controller bearer secret.
func (c *APIClient) Secret() string { return c.secret }

func (c *APIClient) do(ctx context.Context, method, path string, reqBody, respBody any) error {
	var body io.Reader
	if reqBody != nil {
		b, err := json.Marshal(reqBody)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, body)
	if err != nil {
		return err
	}
	if c.secret != "" {
		req.Header.Set("Authorization", "Bearer "+c.secret)
	}
	if reqBody != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode >= 400 {
		return fmt.Errorf("mihomo API %s %s: HTTP %d (%s)", method, path, resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	if respBody != nil && len(raw) > 0 {
		return json.Unmarshal(raw, respBody)
	}
	return nil
}

func (c *APIClient) Version(ctx context.Context) (string, error) {
	var out struct {
		Version string `json:"version"`
	}
	if err := c.do(ctx, http.MethodGet, "/version", nil, &out); err != nil {
		return "", err
	}
	return out.Version, nil
}

func (c *APIClient) GetConfigs(ctx context.Context) (map[string]any, error) {
	var out map[string]any
	err := c.do(ctx, http.MethodGet, "/configs", nil, &out)
	return out, err
}

func (c *APIClient) PatchMode(ctx context.Context, mode string) error {
	return c.do(ctx, http.MethodPatch, "/configs", map[string]string{"mode": mode}, nil)
}

func (c *APIClient) ReloadConfig(ctx context.Context, path string) error {
	return c.do(ctx, http.MethodPut, "/configs?force=true", map[string]string{"path": path}, nil)
}

func (c *APIClient) GetProxies(ctx context.Context) (map[string]ProxyItem, error) {
	var out struct {
		Proxies map[string]ProxyItem `json:"proxies"`
	}
	err := c.do(ctx, http.MethodGet, "/proxies", nil, &out)
	return out.Proxies, err
}

func (c *APIClient) SelectProxy(ctx context.Context, group, node string) error {
	return c.do(ctx, http.MethodPut, "/proxies/"+url.PathEscape(group), map[string]string{"name": node}, nil)
}

func (c *APIClient) TestProxyDelay(ctx context.Context, name, testURL string, timeoutMs int) (int, error) {
	if testURL == "" {
		testURL = "http://www.gstatic.com/generate_204"
	}
	if timeoutMs <= 0 {
		timeoutMs = 5000
	}
	q := url.Values{}
	q.Set("url", testURL)
	q.Set("timeout", strconv.Itoa(timeoutMs))
	var out struct {
		Delay int `json:"delay"`
	}
	err := c.do(ctx, http.MethodGet, "/proxies/"+url.PathEscape(name)+"/delay?"+q.Encode(), nil, &out)
	return out.Delay, err
}

func (c *APIClient) GetConnections(ctx context.Context) (ConnectionSnapshot, error) {
	var out ConnectionSnapshot
	err := c.do(ctx, http.MethodGet, "/connections", nil, &out)
	return out, err
}

func (c *APIClient) CloseConnection(ctx context.Context, id string) error {
	return c.do(ctx, http.MethodDelete, "/connections/"+url.PathEscape(id), nil, nil)
}

func (c *APIClient) CloseAllConnections(ctx context.Context) error {
	return c.do(ctx, http.MethodDelete, "/connections", nil, nil)
}

func (c *APIClient) GetRules(ctx context.Context) ([]RuleItem, error) {
	var out struct {
		Rules []RuleItem `json:"rules"`
	}
	err := c.do(ctx, http.MethodGet, "/rules", nil, &out)
	return out.Rules, err
}

func (c *APIClient) DialWS(ctx context.Context, path string) (*websocket.Conn, error) {
	wsURL := strings.Replace(c.baseURL, "http://", "ws://", 1)
	wsURL = strings.Replace(wsURL, "https://", "wss://", 1)
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	hdr := http.Header{}
	if c.secret != "" {
		hdr.Set("Authorization", "Bearer "+c.secret)
	}
	conn, _, err := websocket.DefaultDialer.DialContext(ctx, wsURL+path, hdr)
	return conn, err
}
