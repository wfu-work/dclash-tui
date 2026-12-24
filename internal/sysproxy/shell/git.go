package shell

import (
	"context"
	"fmt"
	"strings"
)

// ApplyGit manages system-level git http.proxy / https.proxy while respecting ownership.
// Refuses to overwrite pre-existing user system git proxy values when owned=false, and
// never unsets non-owned settings on disable.
func (m *Manager) ApplyGit(ctx context.Context, enabled bool, mixedPort int, owned bool) (bool, error) {
	if !enabled {
		if !owned {
			return false, nil
		}
		if m.runner == nil {
			return false, nil
		}
		if _, err := m.runner.LookPath("git"); err != nil {
			return false, nil
		}
		_, _ = m.runner.Run(ctx, "git", "config", "--system", "--unset-all", "http.proxy")
		_, _ = m.runner.Run(ctx, "git", "config", "--system", "--unset-all", "https.proxy")
		return false, nil
	}

	if mixedPort < 1 || mixedPort > 65535 {
		return owned, fmt.Errorf("invalid mixed port %d", mixedPort)
	}
	if m.runner == nil {
		return owned, fmt.Errorf("runner not configured")
	}
	if _, err := m.runner.LookPath("git"); err != nil {
		return owned, fmt.Errorf("git not installed: %w", err)
	}
	proxyURL := fmt.Sprintf("http://127.0.0.1:%d", mixedPort)

	if !owned {
		for _, key := range []string{"http.proxy", "https.proxy"} {
			if res, err := m.runner.Run(ctx, "git", "config", "--system", "--get", key); err == nil {
				existing := strings.TrimSpace(res.Stdout)
				if existing != "" && existing != proxyURL {
					return false, fmt.Errorf("pre-existing git --system %s=%q found; refusing to overwrite (unset it manually first)", key, existing)
				}
			}
		}
	}

	if res, err := m.runner.Run(ctx, "git", "config", "--system", "http.proxy", proxyURL); err != nil {
		return owned, fmt.Errorf("set git http.proxy: %w (%s)", err, res.Stderr)
	}
	if res, err := m.runner.Run(ctx, "git", "config", "--system", "https.proxy", proxyURL); err != nil {
		return owned, fmt.Errorf("set git https.proxy: %w (%s)", err, res.Stderr)
	}
	return true, nil
}
