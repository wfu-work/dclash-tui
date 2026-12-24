package profile

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"dclash-tui/internal/config"
	"gopkg.in/yaml.v3"
)

const maxSubscriptionBytes = 16 << 20 // 16 MiB

// ValidateSubscriptionYAML verifies raw bytes represent a valid Clash/Mihomo YAML subscription
// with at least one proxy or proxy-provider, rejecting HTML pages and Base64 URI lists.
func ValidateSubscriptionYAML(raw []byte) (int, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return 0, fmt.Errorf("subscription response is empty (expected Clash/Mihomo YAML)")
	}
	lowerPrefix := strings.ToLower(string(trimmed[:min(len(trimmed), 2048)]))
	if strings.HasPrefix(lowerPrefix, "<!doctype html") ||
		strings.HasPrefix(lowerPrefix, "<html") ||
		strings.Contains(lowerPrefix, "<body") ||
		strings.Contains(lowerPrefix, "<head>") ||
		strings.Contains(lowerPrefix, "<title>") {
		return 0, fmt.Errorf("subscription returned an HTML page instead of Clash/Mihomo YAML (check subscription URL or auth token)")
	}

	if looksLikeBase64URIList(trimmed) {
		return 0, fmt.Errorf("subscription appears to be a raw Base64 URI list; dclash-tui v1 requires standard Clash/Mihomo YAML subscriptions (e.g. append ?target=clash or use your Clash subscription URL)")
	}

	var doc map[string]any
	if err := yaml.Unmarshal(trimmed, &doc); err != nil {
		return 0, fmt.Errorf("invalid Clash/Mihomo YAML subscription: %w", err)
	}
	if len(doc) == 0 {
		return 0, fmt.Errorf("subscription is not a valid Clash/Mihomo YAML mapping")
	}

	proxiesVal, hasProxies := doc["proxies"]
	providersVal, hasProviders := doc["proxy-providers"]
	if !hasProxies && !hasProviders {
		return 0, fmt.Errorf("subscription YAML missing both 'proxies' and 'proxy-providers' (expected Clash/Mihomo YAML)")
	}

	proxyCount := 0
	if hasProxies && proxiesVal != nil {
		list, ok := proxiesVal.([]any)
		if !ok {
			return 0, fmt.Errorf("subscription YAML 'proxies' must be a list, got %T", proxiesVal)
		}
		proxyCount = len(list)
	}

	providerCount := 0
	if hasProviders && providersVal != nil {
		m, ok := providersVal.(map[string]any)
		if !ok {
			return 0, fmt.Errorf("subscription YAML 'proxy-providers' must be a mapping, got %T", providersVal)
		}
		providerCount = len(m)
	}

	total := proxyCount + providerCount
	if total == 0 {
		return 0, fmt.Errorf("subscription YAML contains zero proxies and zero proxy-providers")
	}
	return total, nil
}

func looksLikeBase64URIList(trimmed []byte) bool {
	if bytes.Contains(trimmed, []byte("\nproxies:")) || bytes.HasPrefix(trimmed, []byte("proxies:")) {
		return false
	}
	cleaned := bytes.Join(bytes.Fields(trimmed), nil)
	encodings := []*base64.Encoding{
		base64.StdEncoding,
		base64.RawStdEncoding,
		base64.URLEncoding,
		base64.RawURLEncoding,
	}
	for _, enc := range encodings {
		decoded, err := enc.DecodeString(string(cleaned))
		if err != nil {
			continue
		}
		s := strings.ToLower(string(decoded))
		for _, scheme := range []string{"vless://", "vmess://", "ss://", "ssr://", "trojan://", "hysteria2://", "hy2://", "tuic://"} {
			if strings.Contains(s, scheme) {
				return true
			}
		}
	}
	return false
}

// FetchURL downloads a Clash/Mihomo YAML subscription, trying direct first and falling back
// to the local Mihomo mixed proxy (when proxyPort > 0) if direct fails.
func FetchURL(ctx context.Context, rawURL string, proxyPort int, userAgent string) ([]byte, *config.Userinfo, error) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, nil, fmt.Errorf("invalid subscription URL %q", rawURL)
	}
	if userAgent == "" {
		userAgent = config.DefaultUserAgent
	}

	body, info, directErr := doFetch(ctx, u.String(), nil, userAgent)
	if directErr == nil {
		if _, err := ValidateSubscriptionYAML(body); err != nil {
			return nil, nil, err
		}
		return body, info, nil
	}

	if proxyPort > 0 {
		proxyURL, _ := url.Parse(fmt.Sprintf("http://127.0.0.1:%d", proxyPort))
		body, info, proxyErr := doFetch(ctx, u.String(), http.ProxyURL(proxyURL), userAgent)
		if proxyErr == nil {
			if _, err := ValidateSubscriptionYAML(body); err != nil {
				return nil, nil, err
			}
			return body, info, nil
		}
		return nil, nil, fmt.Errorf("fetch subscription failed (direct: %v; via proxy :%d: %v)", directErr, proxyPort, proxyErr)
	}
	return nil, nil, fmt.Errorf("fetch subscription: %w", directErr)
}

func doFetch(ctx context.Context, targetURL string, proxyFn func(*http.Request) (*url.URL, error), userAgent string) ([]byte, *config.Userinfo, error) {
	tr := &http.Transport{
		Proxy:               proxyFn,
		TLSHandshakeTimeout: 10 * time.Second,
	}
	client := &http.Client{
		Transport: tr,
		Timeout:   25 * time.Second,
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return nil, nil, err
	}
	req.Header.Set("User-Agent", userAgent)
	resp, err := client.Do(req)
	if err != nil {
		return nil, nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, nil, fmt.Errorf("HTTP %d from subscription server", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxSubscriptionBytes+1))
	if err != nil {
		return nil, nil, err
	}
	if len(body) > maxSubscriptionBytes {
		return nil, nil, fmt.Errorf("subscription response exceeds maximum allowed size (%d MiB)", maxSubscriptionBytes>>20)
	}
	info := ParseUserinfo(resp.Header.Get("Subscription-Userinfo"))
	return body, info, nil
}
