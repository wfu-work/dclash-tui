package tproxy

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"dclash-tui/internal/config"
	"dclash-tui/internal/sysproxy/execx"
)

func TestParseSSHDPortsAndCallerIP(t *testing.T) {
	dir := t.TempDir()
	sshd := filepath.Join(dir, "sshd_config")
	content := "#Port 2222\nPort 22\n  Port 22022  # custom\nPort 22\nPermitRootLogin yes\n"
	if err := os.WriteFile(sshd, []byte(content), 0o600); err != nil {
		t.Fatalf("write sshd_config: %v", err)
	}
	ports := ParseSSHDPorts(sshd)
	if len(ports) != 2 || ports[0] != 22 || ports[1] != 22022 {
		t.Fatalf("ParseSSHDPorts = %v, want [22 22022]", ports)
	}

	// Missing file defaults to [22].
	defPorts := ParseSSHDPorts(filepath.Join(dir, "missing"))
	if len(defPorts) != 1 || defPorts[0] != 22 {
		t.Fatalf("default ports = %v, want [22]", defPorts)
	}

	if ip := ParseCallerSSHIP("203.0.113.5 54321 10.0.0.2 22", ""); ip != "203.0.113.5" {
		t.Fatalf("ParseCallerSSHIP = %q, want 203.0.113.5", ip)
	}
	if ip := ParseCallerSSHIP("", "198.51.100.9 44444 22"); ip != "198.51.100.9" {
		t.Fatalf("ParseCallerSSHIP fallback = %q, want 198.51.100.9", ip)
	}
	if ip := ParseCallerSSHIP("127.0.0.1 12345 127.0.0.1 22", ""); ip != "" {
		t.Fatalf("expected loopback caller IP ignored, got %q", ip)
	}
}

func TestBuildRedirectRulesOrderAndSSHGuard(t *testing.T) {
	outRules, dnsRules, warnings := BuildRedirectRules(ApplyParams{
		Engine:            config.EngineRedirect,
		MihomoUID:         995,
		RedirPort:         7893,
		DNSPort:           1053,
		SSHPorts:          []int{22},
		CallerSSHIP:       "203.0.113.5",
		BypassOutboundSSH: true,
		BypassCIDRs:       []string{"45.77.1.2/32"},
	})
	if len(warnings) != 0 {
		t.Fatalf("unexpected warnings: %v", warnings)
	}

	joined := make([]string, len(outRules))
	for i, r := range outRules {
		joined[i] = strings.Join(r, " ")
	}
	findIdx := func(substr string) int {
		for i, line := range joined {
			if strings.Contains(line, substr) {
				return i
			}
		}
		return -1
	}

	uidIdx := findIdx("-m owner --uid-owner 995 -j RETURN")
	loIdx := findIdx("-o lo -j RETURN")
	sportIdx := findIdx("-p tcp --sport 22 -j RETURN")
	callerIdx := findIdx("-d 203.0.113.5/32 -j RETURN")
	dportIdx := findIdx("-p tcp ! -d 198.18.0.0/15 --dport 22 -j RETURN")
	dockerIdx := findIdx("-o docker0 -j RETURN")
	privIdx := findIdx("-d 10.0.0.0/8 -j RETURN")
	customIdx := findIdx("-d 45.77.1.2/32 -j RETURN")
	redirIdx := findIdx("-p tcp -j REDIRECT --to-ports 7893")

	indices := []struct {
		name string
		idx  int
	}{
		{"uid", uidIdx}, {"lo", loIdx}, {"sport", sportIdx}, {"caller", callerIdx},
		{"dport-guarded", dportIdx}, {"docker0", dockerIdx}, {"private", privIdx},
		{"custom", customIdx}, {"redirect", redirIdx},
	}
	for i, item := range indices {
		if item.idx < 0 {
			t.Fatalf("missing rule %s in DCLASH_OUT:\n%s", item.name, strings.Join(joined, "\n"))
		}
		if i > 0 && item.idx <= indices[i-1].idx {
			t.Fatalf("rule ordering violation: %s (%d) must come after %s (%d)", item.name, item.idx, indices[i-1].name, indices[i-1].idx)
		}
	}

	dnsJoined := make([]string, len(dnsRules))
	for i, r := range dnsRules {
		dnsJoined[i] = strings.Join(r, " ")
	}
	dnsAll := strings.Join(dnsJoined, "\n")
	for _, want := range []string{
		"-m owner --uid-owner 995 -j RETURN",
		"-d 127.0.0.0/8 -j RETURN",
		"-p udp --dport 53 -j REDIRECT --to-ports 1053",
		"-p tcp --dport 53 -j REDIRECT --to-ports 1053",
	} {
		if !strings.Contains(dnsAll, want) {
			t.Fatalf("DCLASH_DNS missing %q:\n%s", want, dnsAll)
		}
	}
}

func TestTProxyNeverBypassesFakeIPRange(t *testing.T) {
	if !OverlapsFakeIP("198.18.0.0/15") || !OverlapsFakeIP("198.18.1.0/24") || !OverlapsFakeIP("198.18.0.1") {
		t.Fatalf("OverlapsFakeIP failed to detect fake-ip overlap")
	}
	if OverlapsFakeIP("10.0.0.0/8") || OverlapsFakeIP("198.20.0.0/16") {
		t.Fatalf("OverlapsFakeIP false positive on non-overlapping range")
	}

	outRules, _, warnings := BuildRedirectRules(ApplyParams{
		Engine:      config.EngineRedirect,
		MihomoUID:   995,
		RedirPort:   7893,
		DNSPort:     1053,
		SSHPorts:    []int{22},
		BypassCIDRs: []string{"198.18.0.0/15", "198.18.1.0/24", "198.18.0.1", "8.8.8.8/32"},
	})
	if len(warnings) != 3 {
		t.Fatalf("expected 3 warnings for fake-ip overlaps, got %v", warnings)
	}
	for _, r := range outRules {
		line := strings.Join(r, " ")
		if strings.Contains(line, "-d 198.18.") && !strings.Contains(line, "! -d 198.18.0.0/15") {
			t.Fatalf("fake-ip range leaked into bypass RETURN rule: %s", line)
		}
	}
}

func TestTeardownIdempotentAndPreservesSystemChains(t *testing.T) {
	fake := execx.NewFakeRunner()
	fake.AllowLookPath("iptables", "/sbin/iptables")
	fake.AllowLookPath("ip", "/sbin/ip")
	// Simulate chains not existing on first teardown (iptables returns error).
	fake.StubPrefix(execx.FakeResponse{Err: errors.New("No chain/target/match")}, "iptables", "-t", "nat", "-D")
	fake.StubPrefix(execx.FakeResponse{Err: errors.New("No chain")}, "iptables", "-t", "nat", "-F")
	fake.StubPrefix(execx.FakeResponse{Err: errors.New("No chain")}, "iptables", "-t", "nat", "-X")

	eng := NewEngine(fake, filepath.Join(t.TempDir(), "sshd_config"))
	if err := eng.Teardown(context.Background()); err != nil {
		t.Fatalf("Teardown on clean host must be idempotent, got err=%v", err)
	}
	for _, c := range fake.Calls() {
		joined := strings.Join(c, " ")
		if strings.Contains(joined, "-F OUTPUT") || strings.Contains(joined, "-F PREROUTING") {
			t.Fatalf("Teardown must NEVER flush system OUTPUT/PREROUTING: %s", joined)
		}
	}
	if !fake.Saw("iptables", "-t", "nat", "-X", ChainOut) || !fake.Saw("iptables", "-t", "nat", "-X", ChainDNS) {
		t.Fatalf("expected teardown to delete DCLASH_OUT and DCLASH_DNS, calls=%v", fake.Calls())
	}
}

func TestCheckIntegrityDetectsFirewalldDrift(t *testing.T) {
	fake := execx.NewFakeRunner()
	fake.AllowLookPath("iptables", "/sbin/iptables")
	fake.StubPrefix(execx.FakeResponse{Err: errors.New("Bad rule")}, "iptables", "-t", "nat", "-C", "OUTPUT", "-p", "tcp", "-j", ChainOut)

	eng := NewEngine(fake, filepath.Join(t.TempDir(), "sshd_config"))
	ok, detail := eng.CheckIntegrity(context.Background(), config.EngineRedirect)
	if ok {
		t.Fatalf("expected CheckIntegrity ok=false on missing OUTPUT jump")
	}
	if detail == "" {
		t.Fatalf("expected non-empty drift detail")
	}
}

func TestTProxyModeAndTUNKernelWarning(t *testing.T) {
	fake := execx.NewFakeRunner()
	fake.AllowLookPath("iptables", "/sbin/iptables")
	fake.AllowLookPath("ip", "/sbin/ip")

	eng := NewEngine(fake, filepath.Join(t.TempDir(), "sshd_config"))
	rep, err := eng.Apply(context.Background(), ApplyParams{
		Engine:            config.EngineTProxy,
		MihomoUID:         995,
		TProxyPort:        7894,
		DNSPort:           1053,
		SSHPorts:          []int{22},
		BypassOutboundSSH: true,
	})
	if err != nil {
		t.Fatalf("Apply tproxy mode failed: %v", err)
	}
	if len(rep.Commands) == 0 {
		t.Fatalf("expected applied commands recorded")
	}
	if !fake.Saw("ip", "rule", "add", "fwmark", DefaultTProxyMark, "table", DefaultTProxyTable) {
		t.Fatalf("missing ip rule add fwmark: %v", fake.Calls())
	}
	if !fake.Saw("ip", "route", "replace", "local", "default", "dev", "lo", "table", DefaultTProxyTable) {
		t.Fatalf("missing ip route replace local default: %v", fake.Calls())
	}
	if !fake.SawPrefix("iptables", "-t", "mangle", "-N", ChainMangleOut) {
		t.Fatalf("missing mangle chain creation: %v", fake.Calls())
	}

	if w := KernelSupportsTUNWarn("3.10.0-1160.el7.x86_64"); w == "" {
		t.Fatalf("expected CentOS 7 kernel 3.10 TUN warning")
	}
	if w := KernelSupportsTUNWarn("5.15.0-91-generic"); w != "" {
		t.Fatalf("unexpected TUN warning on 5.15 kernel: %q", w)
	}
}

func TestTProxyRejectsZeroMihomoUIDAndBypassesDNSInMangle(t *testing.T) {
	fake := execx.NewFakeRunner()
	fake.AllowLookPath("iptables", "/sbin/iptables")
	eng := NewEngine(fake, filepath.Join(t.TempDir(), "sshd_config"))

	// Finding #4: MihomoUID <= 0 must fail closed so loop prevention is never silently omitted.
	if _, err := eng.Apply(context.Background(), ApplyParams{
		Engine:    config.EngineRedirect,
		MihomoUID: 0,
		RedirPort: 7893,
		DNSPort:   1053,
	}); err == nil {
		t.Fatalf("expected Apply to reject MihomoUID=0 for redirect engine")
	}

	// Finding #6: mangle OUTPUT in tproxy mode must RETURN port 53 before MARK so nat OUTPUT DCLASH_DNS handles DNS.
	mangleOut, _, _ := BuildTProxyRules(ApplyParams{
		Engine:     config.EngineTProxy,
		MihomoUID:  995,
		TProxyPort: 7894,
		DNSPort:    1053,
	})
	joined := make([]string, len(mangleOut))
	for i, r := range mangleOut {
		joined[i] = strings.Join(r, " ")
	}
	find := func(sub string) int {
		for i, l := range joined {
			if strings.Contains(l, sub) {
				return i
			}
		}
		return -1
	}
	udp53 := find("-p udp --dport 53 -j RETURN")
	tcp53 := find("-p tcp --dport 53 -j RETURN")
	markIdx := find("-j MARK --set-mark")
	if udp53 < 0 || tcp53 < 0 || udp53 >= markIdx || tcp53 >= markIdx {
		t.Fatalf("tproxy mangle OUTPUT must bypass UDP/TCP 53 before MARK:\n%s", strings.Join(joined, "\n"))
	}

	// Finding #13: IPv4-mapped IPv6 CIDR ::ffff:198.18.0.0/111 must be detected as fake-ip overlap.
	if !OverlapsFakeIP("::ffff:198.18.0.0/111") || !OverlapsFakeIP("::ffff:198.18.1.0/120") {
		t.Fatalf("OverlapsFakeIP failed to detect IPv4-mapped IPv6 fake-ip CIDR")
	}
}
