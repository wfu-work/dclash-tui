package profile

import (
	"net/netip"
	"os"
	"strings"
)

// HostDNS holds parsed upstream resolvers and search suffixes from host /etc/resolv.conf.
type HostDNS struct {
	Nameservers   []string
	SearchDomains []string
	OnlyLoopback  bool
}

// ParseHostResolvConf reads /etc/resolv.conf without modifying it, extracting non-loopback
// nameservers and search/domain suffixes so VPC and corporate hostnames keep resolving under DCLASH_DNS.
func ParseHostResolvConf(path string) (HostDNS, error) {
	if path == "" {
		path = "/etc/resolv.conf"
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return HostDNS{}, err
	}
	var res HostDNS
	seenNS := make(map[string]struct{})
	seenSearch := make(map[string]struct{})
	sawLoopback := false

	for _, raw := range strings.Split(string(data), "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") {
			continue
		}
		if idx := strings.IndexAny(line, "#;"); idx >= 0 {
			line = strings.TrimSpace(line[:idx])
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		switch strings.ToLower(fields[0]) {
		case "nameserver":
			addr, err := netip.ParseAddr(fields[1])
			if err != nil {
				continue
			}
			addr = addr.Unmap()
			if addr.IsLoopback() || addr.IsUnspecified() {
				sawLoopback = true
				continue
			}
			s := addr.String()
			if _, dup := seenNS[s]; !dup {
				seenNS[s] = struct{}{}
				res.Nameservers = append(res.Nameservers, s)
			}
		case "search", "domain":
			for _, dom := range fields[1:] {
				d := strings.Trim(strings.ToLower(strings.TrimSpace(dom)), ".")
				if d == "" {
					continue
				}
				if _, dup := seenSearch[d]; !dup {
					seenSearch[d] = struct{}{}
					res.SearchDomains = append(res.SearchDomains, d)
				}
			}
		}
	}

	if len(res.Nameservers) == 0 && sawLoopback {
		res.OnlyLoopback = true
	}
	return res, nil
}
