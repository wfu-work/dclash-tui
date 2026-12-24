package profile

import (
	"fmt"
	"strings"

	"dclash-tui/internal/config"
	"gopkg.in/yaml.v3"
)

var (
	defaultChinaDNS = []string{"223.5.5.5", "119.29.29.29"}
	defaultFallback = []string{"https://1.1.1.1/dns-query", "https://8.8.8.8/dns-query"}
	baseFakeFilters = []string{
		"*.lan",
		"*.local",
		"localhost.ptlogin2.qq.com",
		"+.msftconnecttest.com",
		"+.msftncsi.com",
		"time.*.com",
		"ntp.*.com",
	}
)

// RenderRuntimeYAML deterministically merges an active Clash/Mihomo subscription with managed
// dclash ports/mode/DNS, unified no_proxy rules, and /etc/dclash/override.yaml.
func RenderRuntimeYAML(subYAML []byte, cfg config.Config, overrideYAML []byte, hostDNS HostDNS, secret string) ([]byte, []string, error) {
	if _, err := ValidateSubscriptionYAML(subYAML); err != nil {
		return nil, nil, err
	}

	var doc map[string]any
	if err := yaml.Unmarshal(subYAML, &doc); err != nil {
		return nil, nil, fmt.Errorf("parse subscription yaml: %w", err)
	}
	if doc == nil {
		doc = make(map[string]any)
	}

	var warnings []string

	// Managed base settings (always authoritative from /etc/dclash/config.yaml).
	doc["mixed-port"] = cfg.Ports.Mixed
	doc["redir-port"] = cfg.Ports.Redir
	if cfg.TProxy.Engine == config.EngineTProxy {
		doc["tproxy-port"] = cfg.Ports.TProxy
	} else {
		delete(doc, "tproxy-port")
	}
	doc["allow-lan"] = cfg.AllowLAN
	if cfg.AllowLAN {
		doc["bind-address"] = "*"
	} else {
		doc["bind-address"] = "127.0.0.1"
	}
	doc["mode"] = cfg.Mode
	doc["log-level"] = cfg.LogLevel
	doc["ipv6"] = false
	doc["external-controller"] = fmt.Sprintf("127.0.0.1:%d", cfg.Ports.Controller)
	doc["secret"] = secret
	// Keep geodata-mode: false so Mihomo uses provisioned geoip.metadb (while still loading geosite.dat).
	doc["geodata-mode"] = false

	// Rewrite geox-url when mirror prefix configured so online updates work behind the wall.
	if mirror := strings.TrimSpace(cfg.MirrorURL); mirror != "" {
		if !strings.HasSuffix(mirror, "/") {
			mirror += "/"
		}
		doc["geox-url"] = map[string]any{
			"geoip":   mirror + "https://github.com/MetaCubeX/meta-rules-dat/releases/download/latest/geoip.dat",
			"geosite": mirror + "https://github.com/MetaCubeX/meta-rules-dat/releases/download/latest/geosite.dat",
			"mmdb":    mirror + "https://github.com/MetaCubeX/meta-rules-dat/releases/download/latest/country.mmdb",
		}
	}

	// TUN engine support (only enabled when user explicitly selects tun).
	if cfg.TProxy.Enabled && cfg.TProxy.Engine == config.EngineTUN {
		doc["tun"] = map[string]any{
			"enable":                true,
			"stack":                 "gvisor",
			"device":                "dclash0",
			"auto-route":            true,
			"auto-redirect":         false,
			"auto-detect-interface": true,
		}
	} else {
		delete(doc, "tun")
	}

	// Unified no_proxy / bypass_cidrs split.
	split := SplitNoProxyEntries(cfg.Env.NoProxy, cfg.Docker.NoProxy, cfg.TProxy.BypassCIDRs)
	for _, skipped := range split.SkippedFakeIP {
		warnings = append(warnings, fmt.Sprintf("ignored %q in no_proxy/bypass: overlaps 198.18.0.0/15 fake-ip range", skipped))
	}

	// Host-aware split DNS synthesis (preserving VPC/corporate upstream DNS & search suffixes).
	subDNS, _ := doc["dns"].(map[string]any)
	dnsMap := buildDNSConfig(cfg.Ports.DNS, hostDNS, subDNS, split.Domains)

	// Parse override.yaml (highest precedence).
	var overrideDoc map[string]any
	if len(bytesTrimSpace(overrideYAML)) > 0 {
		if err := yaml.Unmarshal(overrideYAML, &overrideDoc); err != nil {
			return nil, warnings, fmt.Errorf("parse override.yaml: %w", err)
		}
	}
	if overrideDoc != nil {
		if ovDNS, ok := overrideDoc["dns"].(map[string]any); ok {
			deepMergeMaps(dnsMap, ovDNS)
		}
	}
	// Re-assert safety-critical managed DNS fields so override.yaml cannot break DCLASH_DNS.
	dnsMap["enable"] = true
	dnsMap["ipv6"] = false
	dnsMap["listen"] = fmt.Sprintf("127.0.0.1:%d", cfg.Ports.DNS)
	dnsMap["enhanced-mode"] = "fake-ip"
	dnsMap["fake-ip-range"] = "198.18.0.1/16"
	doc["dns"] = dnsMap

	// Assemble rules in strict precedence order:
	//   1) override.yaml custom rules (highest)
	//   2) unified no_proxy DIRECT rules
	//   3) active subscription original rules
	var mergedRules []string
	if overrideDoc != nil {
		mergedRules = append(mergedRules, asStringSlice(overrideDoc["rules"])...)
	}
	for _, dom := range split.Domains {
		if strings.HasPrefix(dom, ".") {
			mergedRules = append(mergedRules, fmt.Sprintf("DOMAIN-SUFFIX,%s,DIRECT", strings.TrimPrefix(dom, ".")))
		} else if strings.HasPrefix(dom, "*.") {
			mergedRules = append(mergedRules, fmt.Sprintf("DOMAIN-SUFFIX,%s,DIRECT", strings.TrimPrefix(dom, "*.")))
		} else {
			mergedRules = append(mergedRules, fmt.Sprintf("DOMAIN,%s,DIRECT", dom))
		}
	}
	for _, cidr := range split.CIDRs {
		mergedRules = append(mergedRules, fmt.Sprintf("IP-CIDR,%s,DIRECT,no-resolve", cidr))
	}
	mergedRules = append(mergedRules, asStringSlice(doc["rules"])...)
	doc["rules"] = dedupStringsKeepOrder(mergedRules)

	// Apply any remaining top-level non-protected keys from override.yaml.
	if overrideDoc != nil {
		protected := map[string]bool{
			"rules": true, "dns": true, "secret": true, "external-controller": true,
			"mixed-port": true, "redir-port": true, "tproxy-port": true, "mode": true,
			"ipv6": true, "bind-address": true, "allow-lan": true, "tun": true,
		}
		for k, v := range overrideDoc {
			if !protected[k] {
				doc[k] = v
			}
		}
	}

	out, err := yaml.Marshal(doc)
	if err != nil {
		return nil, warnings, fmt.Errorf("marshal runtime config: %w", err)
	}
	return out, warnings, nil
}

func buildDNSConfig(dnsPort int, hostDNS HostDNS, subDNS map[string]any, noProxyDomains []string) map[string]any {
	defaultNS := append([]string(nil), hostDNS.Nameservers...)
	if len(defaultNS) == 0 {
		defaultNS = append([]string(nil), defaultChinaDNS...)
	}
	domesticNS := append([]string(nil), hostDNS.Nameservers...)
	for _, fallbackChina := range defaultChinaDNS {
		domesticNS = append(domesticNS, fallbackChina)
	}
	domesticNS = dedupStringsKeepOrder(domesticNS)

	fallbacks := asStringSlice(subDNS["fallback"])
	if len(fallbacks) == 0 {
		fallbacks = append([]string(nil), defaultFallback...)
	}
	proxyServerNS := asStringSlice(subDNS["proxy-server-nameserver"])
	if len(proxyServerNS) == 0 {
		proxyServerNS = append([]string(nil), defaultNS...)
	}

	fakeFilters := append([]string(nil), baseFakeFilters...)
	fakeFilters = append(fakeFilters, asStringSlice(subDNS["fake-ip-filter"])...)
	nsPolicy := make(map[string]any)
	if subPol, ok := subDNS["nameserver-policy"].(map[string]any); ok {
		for k, v := range subPol {
			nsPolicy[k] = v
		}
	}

	// Preserve VPC / corporate search domains via host's original resolvers.
	for _, sdom := range hostDNS.SearchDomains {
		fakeFilters = append(fakeFilters, "*."+sdom, sdom)
		if len(hostDNS.Nameservers) > 0 {
			nsPolicy["+."+sdom] = append([]string(nil), hostDNS.Nameservers...)
		}
	}

	// Unified no_proxy domains should resolve to real IPs (not fake-ip) so direct tools work cleanly.
	for _, dom := range noProxyDomains {
		if strings.HasPrefix(dom, ".") {
			fakeFilters = append(fakeFilters, "*"+dom)
			if len(hostDNS.Nameservers) > 0 {
				nsPolicy["+"+dom] = append([]string(nil), hostDNS.Nameservers...)
			}
		} else if strings.HasPrefix(dom, "*.") {
			fakeFilters = append(fakeFilters, dom)
			if len(hostDNS.Nameservers) > 0 {
				nsPolicy["+"+strings.TrimPrefix(dom, "*")] = append([]string(nil), hostDNS.Nameservers...)
			}
		} else {
			fakeFilters = append(fakeFilters, dom)
			if len(hostDNS.Nameservers) > 0 {
				nsPolicy[dom] = append([]string(nil), hostDNS.Nameservers...)
			}
		}
	}

	dnsMap := map[string]any{
		"enable":                  true,
		"ipv6":                    false,
		"listen":                  fmt.Sprintf("127.0.0.1:%d", dnsPort),
		"enhanced-mode":           "fake-ip",
		"fake-ip-range":           "198.18.0.1/16",
		"respect-rules":           true,
		"default-nameserver":      defaultNS,
		"nameserver":              domesticNS,
		"proxy-server-nameserver": proxyServerNS,
		"fallback":                fallbacks,
		"fake-ip-filter":          dedupStringsKeepOrder(fakeFilters),
	}
	if len(nsPolicy) > 0 {
		dnsMap["nameserver-policy"] = nsPolicy
	}
	return dnsMap
}

func deepMergeMaps(dst, src map[string]any) {
	for k, v := range src {
		if srcMap, ok := v.(map[string]any); ok {
			if dstMap, exists := dst[k].(map[string]any); exists {
				deepMergeMaps(dstMap, srcMap)
				continue
			}
		}
		if k == "fake-ip-filter" {
			combined := append(asStringSlice(dst[k]), asStringSlice(v)...)
			dst[k] = dedupStringsKeepOrder(combined)
			continue
		}
		dst[k] = v
	}
}

func asStringSlice(v any) []string {
	switch x := v.(type) {
	case []string:
		return append([]string(nil), x...)
	case []any:
		out := make([]string, 0, len(x))
		for _, item := range x {
			if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
				out = append(out, strings.TrimSpace(s))
			}
		}
		return out
	default:
		return nil
	}
}

func dedupStringsKeepOrder(in []string) []string {
	seen := make(map[string]struct{}, len(in))
	out := make([]string, 0, len(in))
	for _, s := range in {
		if _, ok := seen[s]; ok {
			continue
		}
		seen[s] = struct{}{}
		out = append(out, s)
	}
	return out
}

func bytesTrimSpace(b []byte) []byte {
	return []byte(strings.TrimSpace(string(b)))
}
