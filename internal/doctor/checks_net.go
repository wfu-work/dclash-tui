package doctor

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"sync"
	"time"

	"dclash-tui/pkg/ipc"
)

func (r *Runner) checkConnectivity(ctx context.Context) []ipc.DoctorCheck {
	targets := r.deps.ProbeTargets
	if len(targets) == 0 {
		return nil
	}
	proxyAddr := r.deps.ProxyURL
	if proxyAddr == "" {
		proxyAddr = fmt.Sprintf("http://127.0.0.1:%d", r.deps.Config.Ports.Mixed)
	}
	parsedProxy, _ := url.Parse(proxyAddr)

	results := make([]ipc.DoctorCheck, len(targets))
	var wg sync.WaitGroup
	for i, tgt := range targets {
		wg.Add(1)
		go func(idx int, t ProbeTarget) {
			defer wg.Done()
			results[idx] = runSingleProbe(ctx, t, parsedProxy, r.deps.ProbeTimeout)
		}(i, tgt)
	}
	wg.Wait()
	return results
}

func runSingleProbe(ctx context.Context, target ProbeTarget, proxyURL *url.URL, timeout time.Duration) ipc.DoctorCheck {
	tr := &http.Transport{
		TLSHandshakeTimeout: timeout,
		DisableKeepAlives:   true,
	}
	if target.UseProxy && proxyURL != nil {
		tr.Proxy = http.ProxyURL(proxyURL)
	}
	client := &http.Client{
		Transport: tr,
		Timeout:   timeout,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}

	pCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	start := time.Now()
	req, err := http.NewRequestWithContext(pCtx, http.MethodHead, target.URL, nil)
	if err != nil {
		return ipc.DoctorCheck{
			Category:    "Connectivity",
			Name:        target.Name,
			Status:      "FAIL",
			Detail:      err.Error(),
			Remediation: "检查探测 URL 配置",
		}
	}
	resp, err := client.Do(req)
	latency := time.Since(start).Milliseconds()
	if err != nil {
		mode := "直连"
		if target.UseProxy {
			mode = "经代理"
		}
		return ipc.DoctorCheck{
			Category:    "Connectivity",
			Name:        target.Name,
			Status:      "WARN",
			Detail:      fmt.Sprintf("%s探测 %s 失败: %v", mode, target.URL, err),
			Remediation: "检查当前选中节点是否可用或尝试切换延迟更低的节点",
			LatencyMs:   latency,
		}
	}
	_ = resp.Body.Close()

	mode := "直连"
	if target.UseProxy {
		mode = "经代理"
	}
	return ipc.DoctorCheck{
		Category:  "Connectivity",
		Name:      target.Name,
		Status:    "OK",
		Detail:    fmt.Sprintf("%s HTTP %d (%dms)", mode, resp.StatusCode, latency),
		LatencyMs: latency,
	}
}
