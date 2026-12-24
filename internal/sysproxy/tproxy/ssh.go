package tproxy

import (
	"net/netip"
	"os"
	"sort"
	"strconv"
	"strings"
)

// ParseSSHDPorts parses all uncommented `Port <num>` directives from sshd_config.
// Falls back to [22] when the file is absent or specifies no explicit Port.
func ParseSSHDPorts(path string) []int {
	data, err := os.ReadFile(path)
	if err != nil {
		return []int{22}
	}
	seen := make(map[int]struct{})
	var ports []int
	for _, raw := range strings.Split(string(data), "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if idx := strings.IndexByte(line, '#'); idx >= 0 {
			line = strings.TrimSpace(line[:idx])
		}
		fields := strings.Fields(line)
		if len(fields) >= 2 && strings.EqualFold(fields[0], "Port") {
			if p, err := strconv.Atoi(fields[1]); err == nil && p >= 1 && p <= 65535 {
				if _, ok := seen[p]; !ok {
					seen[p] = struct{}{}
					ports = append(ports, p)
				}
			}
		}
	}
	if len(ports) == 0 {
		return []int{22}
	}
	sort.Ints(ports)
	return ports
}

// ParseCallerSSHIP extracts the client IPv4 address from SSH_CONNECTION or SSH_CLIENT.
// Returns "" for invalid, loopback, or non-IPv4 addresses.
func ParseCallerSSHIP(sshConn, sshClient string) string {
	for _, raw := range []string{sshConn, sshClient} {
		fields := strings.Fields(strings.TrimSpace(raw))
		if len(fields) == 0 {
			continue
		}
		addr, err := netip.ParseAddr(fields[0])
		if err != nil {
			continue
		}
		addr = addr.Unmap()
		if !addr.Is4() || addr.IsLoopback() || addr.IsUnspecified() {
			continue
		}
		return addr.String()
	}
	return ""
}
