package tproxy

import (
	"fmt"
	"strconv"
)

// BuildTProxyRules builds mangle OUTPUT + PREROUTING rules for optional TCP+UDP TPROXY mode.
func BuildTProxyRules(p ApplyParams) (mangleOut, manglePre [][]string, warnings []string) {
	sshPorts := p.SSHPorts
	if len(sshPorts) == 0 {
		sshPorts = []int{22}
	}
	tproxyPort := p.TProxyPort
	if tproxyPort == 0 {
		tproxyPort = 7894
	}

	addOut := func(args ...string) {
		mangleOut = append(mangleOut, append([]string{"-t", "mangle", "-A", ChainMangleOut}, args...))
	}
	addPre := func(args ...string) {
		manglePre = append(manglePre, append([]string{"-t", "mangle", "-A", ChainManglePre}, args...))
	}

	if p.MihomoUID > 0 {
		addOut("-m", "owner", "--uid-owner", strconv.Itoa(p.MihomoUID), "-j", "RETURN")
	}
	addOut("-o", "lo", "-j", "RETURN")
	for _, port := range sshPorts {
		addOut("-p", "tcp", "--sport", strconv.Itoa(port), "-j", "RETURN")
	}
	if caller := ParseCallerSSHIP(p.CallerSSHIP, ""); caller != "" {
		addOut("-d", caller+"/32", "-j", "RETURN")
	}
	if p.BypassOutboundSSH {
		for _, port := range sshPorts {
			addOut("-p", "tcp", "!", "-d", FakeIPCIDR, "--dport", strconv.Itoa(port), "-j", "RETURN")
		}
	}
	for _, iface := range dockerInterfaces {
		addOut("-o", iface, "-j", "RETURN")
	}
	seenCIDR := make(map[string]struct{})
	for _, cidr := range reservedBypassCIDRs {
		seenCIDR[cidr] = struct{}{}
		addOut("-d", cidr, "-j", "RETURN")
	}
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

	// Bypass port 53 in mangle OUTPUT so DNS queries proceed to nat OUTPUT DCLASH_DNS (Mihomo :1053)
	// instead of being marked and delivered to TPROXY :7894.
	addOut("-p", "udp", "--dport", "53", "-j", "RETURN")
	addOut("-p", "tcp", "--dport", "53", "-j", "RETURN")

	// Mark locally generated TCP/UDP packets so policy routing loops them to PREROUTING.
	addOut("-p", "tcp", "-j", "MARK", "--set-mark", DefaultTProxyMark)
	addOut("-p", "udp", "-j", "MARK", "--set-mark", DefaultTProxyMark)

	// Deliver marked packets to Mihomo's TPROXY listener on loopback.
	addPre("-p", "tcp", "-m", "mark", "--mark", DefaultTProxyMark, "-j", "TPROXY", "--on-port", strconv.Itoa(tproxyPort), "--tproxy-mark", DefaultTProxyMark)
	addPre("-p", "udp", "-m", "mark", "--mark", DefaultTProxyMark, "-j", "TPROXY", "--on-port", strconv.Itoa(tproxyPort), "--tproxy-mark", DefaultTProxyMark)

	return mangleOut, manglePre, warnings
}
