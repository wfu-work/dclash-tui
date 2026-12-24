package config

import (
	"fmt"
	"strings"
)

// ValidateNoProxyEntry ensures an entry is safe for POSIX shell exports,
// systemd Environment directives, and Clash rule generation.
func ValidateNoProxyEntry(entry string) error {
	e := strings.TrimSpace(entry)
	if e == "" {
		return fmt.Errorf("no_proxy entry cannot be empty")
	}
	if len(e) > 255 {
		return fmt.Errorf("no_proxy entry too long: %q", e)
	}
	for _, r := range e {
		if r <= 0x20 || r == 0x7f {
			return fmt.Errorf("no_proxy entry %q contains whitespace or control characters", e)
		}
		switch r {
		case ';', '$', '`', '\'', '"', '\\', '|', '&', '(', ')', '<', '>', '\n', '\r', ',':
			return fmt.Errorf("no_proxy entry %q contains forbidden shell character %q", e, r)
		}
	}
	return nil
}

// NormalizeNoProxy trims whitespace, drops empty entries, and deduplicates
// case-insensitively while preserving original order.
func NormalizeNoProxy(entries []string) []string {
	seen := make(map[string]struct{}, len(entries))
	out := make([]string, 0, len(entries))
	for _, raw := range entries {
		s := strings.TrimSpace(raw)
		if s == "" {
			continue
		}
		key := strings.ToLower(s)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, s)
	}
	return out
}

// ValidateMode checks whether mode is one of rule/global/direct.
func ValidateMode(mode string) error {
	switch mode {
	case ModeRule, ModeGlobal, ModeDirect:
		return nil
	default:
		return fmt.Errorf("invalid routing mode %q (want %q, %q, or %q)", mode, ModeRule, ModeGlobal, ModeDirect)
	}
}

// ValidateEngine checks whether engine is one of redirect/tproxy/tun.
func ValidateEngine(engine string) error {
	switch engine {
	case EngineRedirect, EngineTProxy, EngineTUN:
		return nil
	default:
		return fmt.Errorf("invalid transparent proxy engine %q (want %q, %q, or %q)", engine, EngineRedirect, EngineTProxy, EngineTUN)
	}
}

// ValidateConfig validates ports, routing mode, engine, and no_proxy lists.
func ValidateConfig(c Config) error {
	ports := map[string]int{
		"mixed":      c.Ports.Mixed,
		"redir":      c.Ports.Redir,
		"tproxy":     c.Ports.TProxy,
		"dns":        c.Ports.DNS,
		"controller": c.Ports.Controller,
	}
	used := make(map[int]string, len(ports))
	for name, p := range ports {
		if p < 1 || p > 65535 {
			return fmt.Errorf("port %s=%d out of range [1,65535]", name, p)
		}
		if prev, exists := used[p]; exists {
			return fmt.Errorf("duplicate port %d assigned to %s and %s", p, prev, name)
		}
		used[p] = name
	}

	if err := ValidateMode(c.Mode); err != nil {
		return err
	}
	if err := ValidateEngine(c.TProxy.Engine); err != nil {
		return err
	}
	if c.TProxy.ConfirmTimeoutSec < 5 || c.TProxy.ConfirmTimeoutSec > 300 {
		return fmt.Errorf("tproxy.confirm_timeout_sec=%d out of range [5,300]", c.TProxy.ConfirmTimeoutSec)
	}
	if c.AutoUpdateMinutes < 0 {
		return fmt.Errorf("auto_update_minutes=%d cannot be negative", c.AutoUpdateMinutes)
	}
	for _, p := range c.TProxy.SSHPorts {
		if p < 1 || p > 65535 {
			return fmt.Errorf("invalid ssh port %d", p)
		}
	}
	for _, e := range c.Env.NoProxy {
		if err := ValidateNoProxyEntry(e); err != nil {
			return fmt.Errorf("env.no_proxy: %w", err)
		}
	}
	for _, e := range c.Docker.NoProxy {
		if err := ValidateNoProxyEntry(e); err != nil {
			return fmt.Errorf("docker.no_proxy: %w", err)
		}
	}
	for _, e := range c.TProxy.BypassCIDRs {
		if err := ValidateNoProxyEntry(e); err != nil {
			return fmt.Errorf("tproxy.bypass_cidrs: %w", err)
		}
	}
	return nil
}
