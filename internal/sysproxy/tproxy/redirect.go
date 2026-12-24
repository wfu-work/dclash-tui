package tproxy

import (
	"fmt"
	"net/netip"
	"strconv"
	"strings"
)

const (
	ChainOut       = "DCLASH_OUT"
	ChainDNS       = "DCLASH_DNS"
	ChainMangleOut = "DCLASH_MANGLE_OUT"
	ChainManglePre = "DCLASH_MANGLE_PRE"

	FakeIPCIDR         = "198.18.0.0/15"
	DefaultTProxyMark  = "0x1"
	DefaultTProxyTable = "100"
)

var (
	fakeIPPrefix = netip.MustParsePrefix(FakeIPCIDR)

	reservedBypassCIDRs = []string{
		"0.0.0.0/8",
		"10.0.0.0/8",
		"100.64.0.0/10",
		"127.0.0.0/8",
		"169.254.0.0/16",
		"172.16.0.0/12",
		"192.168.0.0/16",
		"224.0.0.0/4",
		"240.0.0.0/4",
	}

	dockerInterfaces = []string{"docker0", "br-+", "veth+"}
)

// ApplyParams carries all inputs required to materialize transparent proxy rules.
type ApplyParams struct {
	Engine            string
	MihomoUID         int
	RedirPort         int
	TProxyPort        int
	DNSPort           int
	SSHPorts          []int
	CallerSSHIP       string
	BypassOutboundSSH bool
	BypassCIDRs       []string
}

// ApplyReport summarizes applied commands and any non-fatal sanitization warnings.
type ApplyReport struct {
	Warnings []string
	Commands []string
}

// OverlapsFakeIP reports whether cidrOrIP overlaps Mihomo's 198.18.0.0/15 fake-ip range.
func OverlapsFakeIP(cidrOrIP string) bool {
	p, ok := parseIPv4Prefix(cidrOrIP)
	if !ok {
		return false
	}
	return p.Overlaps(fakeIPPrefix)
}

func parseIPv4Prefix(raw string) (netip.Prefix, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return netip.Prefix{}, false
	}
	if p, err := netip.ParsePrefix(s); err == nil {
		if p.Addr().Is4() {
			return p.Masked(), true
		}
		if p.Addr().Is4In6() && p.Bits() >= 96 {
			return netip.PrefixFrom(p.Addr().Unmap(), p.Bits()-96).Masked(), true
		}
		return netip.Prefix{}, false
	}
	if a, err := netip.ParseAddr(s); err == nil {
		a = a.Unmap()
		if a.Is4() {
			return netip.PrefixFrom(a, 32), true
		}
	}
	return netip.Prefix{}, false
}

// BuildRedirectRules constructs the exact iptables argument sequences for DCLASH_OUT and DCLASH_DNS.
func BuildRedirectRules(p ApplyParams) (outRules, dnsRules [][]string, warnings []string) {
	sshPorts := p.SSHPorts
	if len(sshPorts) == 0 {
		sshPorts = []int{22}
	}
	redirPort := p.RedirPort
	if redirPort == 0 {
		redirPort = 7893
	}
	dnsPort := p.DNSPort
	if dnsPort == 0 {
		dnsPort = 1053
	}

	addOut := func(args ...string) {
		outRules = append(outRules, append([]string{"-t", "nat", "-A", ChainOut}, args...))
	}
	addDNS := func(args ...string) {
		dnsRules = append(dnsRules, append([]string{"-t", "nat", "-A", ChainDNS}, args...))
	}

	// 1. Loop prevention: never intercept Mihomo's own sockets.
	if p.MihomoUID > 0 {
		uid := strconv.Itoa(p.MihomoUID)
		addOut("-m", "owner", "--uid-owner", uid, "-j", "RETURN")
		addDNS("-m", "owner", "--uid-owner", uid, "-j", "RETURN")
	}

	// 2. Loopback interface.
	addOut("-o", "lo", "-j", "RETURN")

	// 3. SSH anti-lockout (inbound server replies + active caller IP).
	for _, port := range sshPorts {
		addOut("-p", "tcp", "--sport", strconv.Itoa(port), "-j", "RETURN")
	}
	if caller := ParseCallerSSHIP(p.CallerSSHIP, ""); caller != "" {
		addOut("-d", caller+"/32", "-j", "RETURN")
	}
	// Outbound SSH bypass guarded by `! -d 198.18.0.0/15` so hostname SSH (e.g. git@github.com)
	// still enters Mihomo REDIRECT instead of blackholing on fake-ip.
	if p.BypassOutboundSSH {
		for _, port := range sshPorts {
			addOut("-p", "tcp", "!", "-d", FakeIPCIDR, "--dport", strconv.Itoa(port), "-j", "RETURN")
		}
	}

	// 4. Docker & container bridge isolation.
	for _, iface := range dockerInterfaces {
		addOut("-o", iface, "-j", "RETURN")
	}

	// 5. Reserved & private IPv4 ranges (explicitly NEVER 198.18.0.0/15).
	seenCIDR := make(map[string]struct{}, len(reservedBypassCIDRs)+len(p.BypassCIDRs))
	for _, cidr := range reservedBypassCIDRs {
		seenCIDR[cidr] = struct{}{}
		addOut("-d", cidr, "-j", "RETURN")
	}

	// 6. User & unified no_proxy IPv4 CIDRs (filtering out any fake-ip overlap).
	for _, raw := range p.BypassCIDRs {
		if OverlapsFakeIP(raw) {
			warnings = append(warnings, fmt.Sprintf("skipped bypass CIDR %q: overlaps fake-ip range %s", raw, FakeIPCIDR))
			continue
		}
		pref, ok := parseIPv4Prefix(raw)
		if !ok {
			continue
		}
		norm := pref.String()
		if _, dup := seenCIDR[norm]; dup {
			continue
		}
		seenCIDR[norm] = struct{}{}
		addOut("-d", norm, "-j", "RETURN")
	}

	// 7. Redirect remaining TCP traffic to Mihomo redir-port.
	addOut("-p", "tcp", "-j", "REDIRECT", "--to-ports", strconv.Itoa(redirPort))

	// DCLASH_DNS: bypass loopback DNS, redirect external UDP/TCP 53 to Mihomo DNS.
	addDNS("-d", "127.0.0.0/8", "-j", "RETURN")
	addDNS("-p", "udp", "--dport", "53", "-j", "REDIRECT", "--to-ports", strconv.Itoa(dnsPort))
	addDNS("-p", "tcp", "--dport", "53", "-j", "REDIRECT", "--to-ports", strconv.Itoa(dnsPort))

	return outRules, dnsRules, warnings
}
