package tproxy

import (
	"context"
	"fmt"
	"strings"

	"dclash-tui/internal/config"
	"dclash-tui/internal/sysproxy/execx"
)

// Engine applies, checks, snapshots, and tears down transparent proxy host rules.
type Engine struct {
	runner         execx.Runner
	sshdConfigPath string
}

// NewEngine creates a transparent proxy engine.
func NewEngine(runner execx.Runner, sshdConfigPath string) *Engine {
	if sshdConfigPath == "" {
		sshdConfigPath = "/etc/ssh/sshd_config"
	}
	return &Engine{runner: runner, sshdConfigPath: sshdConfigPath}
}

// DetectedSSHPorts returns sshd_config ports merged with any explicit overrides.
func (e *Engine) DetectedSSHPorts(extra []int) []int {
	base := ParseSSHDPorts(e.sshdConfigPath)
	seen := make(map[int]struct{}, len(base)+len(extra))
	out := make([]int, 0, len(base)+len(extra))
	for _, p := range append(base, extra...) {
		if p < 1 || p > 65535 {
			continue
		}
		if _, ok := seen[p]; !ok {
			seen[p] = struct{}{}
			out = append(out, p)
		}
	}
	return out
}

// Apply cleanly resets any previous DCLASH_* rules and installs rules for p.Engine.
// On any error mid-apply, it immediately invokes Teardown so no half-applied rules remain.
func (e *Engine) Apply(ctx context.Context, p ApplyParams) (ApplyReport, error) {
	if e.runner == nil {
		return ApplyReport{}, fmt.Errorf("runner not configured")
	}
	if p.Engine == "" {
		p.Engine = config.EngineRedirect
	}
	if (p.Engine == config.EngineRedirect || p.Engine == config.EngineTProxy) && p.MihomoUID <= 0 {
		return ApplyReport{}, fmt.Errorf("refusing to apply %s transparent proxy without valid non-root Mihomo UID (got %d; ensure 'dclash' user exists)", p.Engine, p.MihomoUID)
	}
	if len(p.SSHPorts) == 0 {
		p.SSHPorts = e.DetectedSSHPorts(nil)
	}

	// Idempotent baseline cleanup.
	_ = e.Teardown(ctx)

	var rep ApplyReport
	runStep := func(name string, args ...string) error {
		rep.Commands = append(rep.Commands, name+" "+strings.Join(args, " "))
		res, err := e.runner.Run(ctx, name, args...)
		if err != nil {
			return fmt.Errorf("%s %s: %w (%s)", name, strings.Join(args, " "), err, strings.TrimSpace(res.Stderr))
		}
		return nil
	}

	switch p.Engine {
	case config.EngineRedirect:
		outRules, dnsRules, warns := BuildRedirectRules(p)
		rep.Warnings = append(rep.Warnings, warns...)
		if err := runStep("iptables", "-t", "nat", "-N", ChainOut); err != nil {
			_ = e.Teardown(ctx)
			return rep, err
		}
		if err := runStep("iptables", "-t", "nat", "-N", ChainDNS); err != nil {
			_ = e.Teardown(ctx)
			return rep, err
		}
		for _, args := range outRules {
			if err := runStep("iptables", args...); err != nil {
				_ = e.Teardown(ctx)
				return rep, err
			}
		}
		for _, args := range dnsRules {
			if err := runStep("iptables", args...); err != nil {
				_ = e.Teardown(ctx)
				return rep, err
			}
		}
		// Attach OUTPUT jumps last so chains are already complete before traffic enters.
		if err := runStep("iptables", "-t", "nat", "-A", "OUTPUT", "-p", "tcp", "-j", ChainOut); err != nil {
			_ = e.Teardown(ctx)
			return rep, err
		}
		if err := runStep("iptables", "-t", "nat", "-A", "OUTPUT", "-p", "udp", "--dport", "53", "-j", ChainDNS); err != nil {
			_ = e.Teardown(ctx)
			return rep, err
		}
		if err := runStep("iptables", "-t", "nat", "-A", "OUTPUT", "-p", "tcp", "--dport", "53", "-j", ChainDNS); err != nil {
			_ = e.Teardown(ctx)
			return rep, err
		}
		return rep, nil

	case config.EngineTProxy:
		_, dnsRules, _ := BuildRedirectRules(p)
		mangleOut, manglePre, warns := BuildTProxyRules(p)
		rep.Warnings = append(rep.Warnings, warns...)

		if err := runStep("ip", "rule", "add", "fwmark", DefaultTProxyMark, "table", DefaultTProxyTable); err != nil {
			_ = e.Teardown(ctx)
			return rep, err
		}
		if err := runStep("ip", "route", "replace", "local", "default", "dev", "lo", "table", DefaultTProxyTable); err != nil {
			_ = e.Teardown(ctx)
			return rep, err
		}
		if err := runStep("iptables", "-t", "mangle", "-N", ChainMangleOut); err != nil {
			_ = e.Teardown(ctx)
			return rep, err
		}
		if err := runStep("iptables", "-t", "mangle", "-N", ChainManglePre); err != nil {
			_ = e.Teardown(ctx)
			return rep, err
		}
		for _, args := range mangleOut {
			if err := runStep("iptables", args...); err != nil {
				_ = e.Teardown(ctx)
				return rep, err
			}
		}
		for _, args := range manglePre {
			if err := runStep("iptables", args...); err != nil {
				_ = e.Teardown(ctx)
				return rep, err
			}
		}
		if err := runStep("iptables", "-t", "mangle", "-A", "OUTPUT", "-j", ChainMangleOut); err != nil {
			_ = e.Teardown(ctx)
			return rep, err
		}
		if err := runStep("iptables", "-t", "mangle", "-A", "PREROUTING", "-j", ChainManglePre); err != nil {
			_ = e.Teardown(ctx)
			return rep, err
		}
		// Keep DNS redirect active so fake-ip works uniformly.
		if err := runStep("iptables", "-t", "nat", "-N", ChainDNS); err != nil {
			_ = e.Teardown(ctx)
			return rep, err
		}
		for _, args := range dnsRules {
			if err := runStep("iptables", args...); err != nil {
				_ = e.Teardown(ctx)
				return rep, err
			}
		}
		if err := runStep("iptables", "-t", "nat", "-A", "OUTPUT", "-p", "udp", "--dport", "53", "-j", ChainDNS); err != nil {
			_ = e.Teardown(ctx)
			return rep, err
		}
		if err := runStep("iptables", "-t", "nat", "-A", "OUTPUT", "-p", "tcp", "--dport", "53", "-j", ChainDNS); err != nil {
			_ = e.Teardown(ctx)
			return rep, err
		}
		return rep, nil

	case config.EngineTUN:
		// TUN routing is managed by Mihomo (`tun.enable: true`, `stack: gvisor`, `auto-redirect: false`).
		// No custom iptables chains are needed; teardown above already cleared any legacy rules.
		return rep, nil

	default:
		return rep, fmt.Errorf("unsupported transparent proxy engine %q", p.Engine)
	}
}

// Teardown removes all DCLASH_* jumps, custom chains, and policy routes idempotently.
// It NEVER flushes built-in OUTPUT/PREROUTING chains.
func (e *Engine) Teardown(ctx context.Context) error {
	if e.runner == nil {
		return nil
	}
	// Remove nat OUTPUT jumps (loop defensively in case duplicates existed).
	natDeletes := [][]string{
		{"-t", "nat", "-D", "OUTPUT", "-p", "tcp", "-j", ChainOut},
		{"-t", "nat", "-D", "OUTPUT", "-p", "udp", "--dport", "53", "-j", ChainDNS},
		{"-t", "nat", "-D", "OUTPUT", "-p", "tcp", "--dport", "53", "-j", ChainDNS},
	}
	for _, args := range natDeletes {
		for i := 0; i < 4; i++ {
			if _, err := e.runner.Run(ctx, "iptables", args...); err != nil {
				break
			}
		}
	}
	for _, ch := range []string{ChainOut, ChainDNS} {
		_, _ = e.runner.Run(ctx, "iptables", "-t", "nat", "-F", ch)
		_, _ = e.runner.Run(ctx, "iptables", "-t", "nat", "-X", ch)
	}

	// Clean mangle chains & policy routing (for tproxy mode).
	mangleDeletes := [][]string{
		{"-t", "mangle", "-D", "OUTPUT", "-j", ChainMangleOut},
		{"-t", "mangle", "-D", "PREROUTING", "-j", ChainManglePre},
	}
	for _, args := range mangleDeletes {
		for i := 0; i < 4; i++ {
			if _, err := e.runner.Run(ctx, "iptables", args...); err != nil {
				break
			}
		}
	}
	for _, ch := range []string{ChainMangleOut, ChainManglePre} {
		_, _ = e.runner.Run(ctx, "iptables", "-t", "mangle", "-F", ch)
		_, _ = e.runner.Run(ctx, "iptables", "-t", "mangle", "-X", ch)
	}
	_, _ = e.runner.Run(ctx, "ip", "rule", "del", "fwmark", DefaultTProxyMark, "table", DefaultTProxyTable)
	_, _ = e.runner.Run(ctx, "ip", "route", "flush", "table", DefaultTProxyTable)
	return nil
}

// CheckIntegrity checks whether the expected OUTPUT jump rules are still installed
// (catching drift after e.g. `firewall-cmd --reload`).
func (e *Engine) CheckIntegrity(ctx context.Context, engine string) (bool, string) {
	if e.runner == nil {
		return false, "command runner unavailable"
	}
	switch engine {
	case config.EngineRedirect, "":
		if _, err := e.runner.Run(ctx, "iptables", "-t", "nat", "-C", "OUTPUT", "-p", "tcp", "-j", ChainOut); err != nil {
			return false, "nat OUTPUT jump to DCLASH_OUT missing"
		}
		if _, err := e.runner.Run(ctx, "iptables", "-t", "nat", "-C", "OUTPUT", "-p", "udp", "--dport", "53", "-j", ChainDNS); err != nil {
			return false, "nat OUTPUT jump to DCLASH_DNS (udp/53) missing"
		}
		return true, "ok"
	case config.EngineTProxy:
		if _, err := e.runner.Run(ctx, "iptables", "-t", "mangle", "-C", "OUTPUT", "-j", ChainMangleOut); err != nil {
			return false, "mangle OUTPUT jump to DCLASH_MANGLE_OUT missing"
		}
		if _, err := e.runner.Run(ctx, "iptables", "-t", "mangle", "-C", "PREROUTING", "-j", ChainManglePre); err != nil {
			return false, "mangle PREROUTING jump to DCLASH_MANGLE_PRE missing"
		}
		return true, "ok"
	case config.EngineTUN:
		return true, "tun managed by mihomo"
	default:
		return false, fmt.Sprintf("unknown engine %q", engine)
	}
}

// SnapshotRules returns human-readable live rules from DCLASH_* chains.
func (e *Engine) SnapshotRules(ctx context.Context) ([]string, error) {
	if e.runner == nil {
		return nil, nil
	}
	var lines []string
	queries := [][]string{
		{"-t", "nat", "-S", ChainOut},
		{"-t", "nat", "-S", ChainDNS},
		{"-t", "mangle", "-S", ChainMangleOut},
		{"-t", "mangle", "-S", ChainManglePre},
	}
	for _, args := range queries {
		res, err := e.runner.Run(ctx, "iptables", args...)
		if err != nil {
			continue
		}
		for _, line := range strings.Split(strings.TrimSpace(res.Stdout), "\n") {
			if strings.TrimSpace(line) != "" {
				lines = append(lines, line)
			}
		}
	}
	return lines, nil
}
