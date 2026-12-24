package install

import (
	"context"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"
)

const OperatorGroupName = "dclash-ops"

var validLinuxUsernameRe = regexp.MustCompile(`^[a-z_][a-z0-9_-]{0,31}$`)

// ListOperators reads /etc/group and returns usernames belonging to dclash-ops.
func (m *Manager) ListOperators() ([]string, error) {
	data, err := os.ReadFile(m.paths.GroupFile)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return []string{}, nil
		}
		return nil, err
	}
	for _, line := range strings.Split(string(data), "\n") {
		parts := strings.Split(strings.TrimSpace(line), ":")
		if len(parts) < 4 || parts[0] != OperatorGroupName {
			continue
		}
		if strings.TrimSpace(parts[3]) == "" {
			return []string{}, nil
		}
		var out []string
		for _, member := range strings.Split(parts[3], ",") {
			if u := strings.TrimSpace(member); u != "" {
				out = append(out, u)
			}
		}
		return out, nil
	}
	return []string{}, nil
}

// GrantOperator adds a Linux user to the dclash-ops operator group.
func (m *Manager) GrantOperator(ctx context.Context, username string) error {
	u := strings.TrimSpace(username)
	if !validLinuxUsernameRe.MatchString(u) {
		return fmt.Errorf("invalid Linux username %q", username)
	}
	if m.runner == nil {
		return errors.New("runner not configured")
	}
	if res, err := m.runner.Run(ctx, "usermod", "-aG", OperatorGroupName, u); err != nil {
		return fmt.Errorf("usermod -aG %s %s: %w (%s)", OperatorGroupName, u, err, strings.TrimSpace(res.Stderr))
	}
	return nil
}

// RevokeOperator removes a Linux user from the dclash-ops operator group.
func (m *Manager) RevokeOperator(ctx context.Context, username string) error {
	u := strings.TrimSpace(username)
	if !validLinuxUsernameRe.MatchString(u) {
		return fmt.Errorf("invalid Linux username %q", username)
	}
	if m.runner == nil {
		return errors.New("runner not configured")
	}
	if res, err := m.runner.Run(ctx, "gpasswd", "-d", u, OperatorGroupName); err != nil {
		return fmt.Errorf("gpasswd -d %s %s: %w (%s)", u, OperatorGroupName, err, strings.TrimSpace(res.Stderr))
	}
	return nil
}
