package profile

import (
	"net"
	"net/netip"
	"strings"

	"dclash-tui/internal/sysproxy/tproxy"
)

// NoProxySplit separates unified no_proxy / bypass_cidrs entries into IPv4 CIDRs and domains.
type NoProxySplit struct {
	CIDRs         []string
	Domains       []string
	SkippedFakeIP []string
}

// SplitNoProxyEntries classifies and deduplicates the union of env.no_proxy, docker.no_proxy,
// and tproxy.bypass_cidrs, excluding any IP/CIDR overlapping Mihomo's 198.18.0.0/15 fake-ip range.
func SplitNoProxyEntries(lists ...[]string) NoProxySplit {
	var out NoProxySplit
	seenCIDR := make(map[string]struct{})
	seenDom := make(map[string]struct{})
	seenSkip := make(map[string]struct{})

	for _, list := range lists {
		for _, raw := range list {
			s := strings.TrimSpace(raw)
			if s == "" {
				continue
			}
			if tproxy.OverlapsFakeIP(s) {
				if _, dup := seenSkip[s]; !dup {
					seenSkip[s] = struct{}{}
					out.SkippedFakeIP = append(out.SkippedFakeIP, s)
				}
				continue
			}

			// CIDR prefix
			if p, err := netip.ParsePrefix(s); err == nil {
				var norm string
				if p.Addr().Is4() {
					norm = p.Masked().String()
				} else if p.Addr().Is4In6() && p.Bits() >= 96 {
					norm = netip.PrefixFrom(p.Addr().Unmap(), p.Bits()-96).Masked().String()
				}
				if norm != "" {
					if _, dup := seenCIDR[norm]; !dup {
						seenCIDR[norm] = struct{}{}
						out.CIDRs = append(out.CIDRs, norm)
					}
				}
				continue
			}

			// Bare IP (or IPv6 ::1)
			if a, err := netip.ParseAddr(strings.Trim(s, "[]")); err == nil {
				a = a.Unmap()
				if a.Is4() {
					norm := netip.PrefixFrom(a, 32).String()
					if _, dup := seenCIDR[norm]; !dup {
						seenCIDR[norm] = struct{}{}
						out.CIDRs = append(out.CIDRs, norm)
					}
				}
				continue
			}

			// Strip optional host:port (for entries like harbor.internal.com:5000).
			host := s
			if h, _, err := net.SplitHostPort(s); err == nil && h != "" {
				host = h
				if tproxy.OverlapsFakeIP(host) {
					if _, dup := seenSkip[s]; !dup {
						seenSkip[s] = struct{}{}
						out.SkippedFakeIP = append(out.SkippedFakeIP, s)
					}
					continue
				}
				if a, err := netip.ParseAddr(strings.Trim(host, "[]")); err == nil {
					a = a.Unmap()
					if a.Is4() {
						norm := netip.PrefixFrom(a, 32).String()
						if _, dup := seenCIDR[norm]; !dup {
							seenCIDR[norm] = struct{}{}
							out.CIDRs = append(out.CIDRs, norm)
						}
					}
					continue
				}
			}

			host = strings.ToLower(strings.TrimSpace(host))
			if host == "" || host == "localhost" {
				continue
			}
			if _, dup := seenDom[host]; !dup {
				seenDom[host] = struct{}{}
				out.Domains = append(out.Domains, host)
			}
		}
	}
	return out
}
