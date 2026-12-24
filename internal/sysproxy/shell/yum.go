package shell

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"dclash-tui/internal/sysproxy/execx"
)

const (
	YumMarkerBegin = "# >>> dclash-proxy >>>"
	YumMarkerEnd   = "# <<< dclash-proxy <<<"
)

func parseINISectionHeader(line string) (string, bool) {
	s := strings.TrimSpace(line)
	if idx := strings.IndexAny(s, "#;"); idx >= 0 {
		s = strings.TrimSpace(s[:idx])
	}
	if len(s) >= 2 && strings.HasPrefix(s, "[") && strings.HasSuffix(s, "]") {
		return strings.TrimSpace(s[1 : len(s)-1]), true
	}
	return "", false
}

// InspectYum checks /etc/yum.conf for our managed marker block and any external proxy= lines.
func (m *Manager) InspectYum() (YumStatus, error) {
	data, err := os.ReadFile(m.opts.YumConfFile)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return YumStatus{FileExists: false}, nil
		}
		return YumStatus{}, err
	}
	st := YumStatus{FileExists: true}
	lines := splitLinesNormalized(string(data))
	inManaged := false
	for _, raw := range lines {
		trim := strings.TrimSpace(raw)
		if trim == YumMarkerBegin {
			inManaged = true
			st.ManagedBlockActive = true
			continue
		}
		if trim == YumMarkerEnd {
			inManaged = false
			continue
		}
		if _, isSec := parseINISectionHeader(trim); isSec {
			continue
		}
		if inManaged || trim == "" || strings.HasPrefix(trim, "#") || strings.HasPrefix(trim, ";") {
			continue
		}
		if key, _, ok := strings.Cut(trim, "="); ok {
			if strings.EqualFold(strings.TrimSpace(key), "proxy") {
				st.ExternalProxyConflict = true
			}
		}
	}
	return st, nil
}

// ApplyYum idempotently inserts, updates, or removes the bounded proxy block inside [main] of /etc/yum.conf.
func (m *Manager) ApplyYum(_ context.Context, enabled bool, mixedPort int) error {
	info, err := os.Stat(m.opts.YumConfFile)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			if !enabled {
				return nil
			}
			return fmt.Errorf("yum config %s not found", m.opts.YumConfFile)
		}
		return err
	}
	origPerm := info.Mode().Perm()
	if origPerm == 0 {
		origPerm = 0o644
	}

	data, err := os.ReadFile(m.opts.YumConfFile)
	if err != nil {
		return err
	}

	if enabled {
		if mixedPort < 1 || mixedPort > 65535 {
			return fmt.Errorf("invalid mixed port %d", mixedPort)
		}
		backupPath := filepath.Join(m.opts.BackupDir, "yum.conf.orig")
		if err := execx.BackupOnce(m.opts.YumConfFile, backupPath, 0o600); err != nil {
			return fmt.Errorf("backup %s: %w", m.opts.YumConfFile, err)
		}
	}

	origLines := splitLinesNormalized(string(data))
	// Validate marker balance first so an unclosed block NEVER deletes subsequent yum.conf lines.
	cleaned := make([]string, 0, len(origLines))
	inManaged := false
	for _, line := range origLines {
		trim := strings.TrimSpace(line)
		if trim == YumMarkerBegin {
			if inManaged {
				return fmt.Errorf("malformed %s: nested %s marker", m.opts.YumConfFile, YumMarkerBegin)
			}
			inManaged = true
			continue
		}
		if trim == YumMarkerEnd {
			if !inManaged {
				return fmt.Errorf("malformed %s: unexpected %s without opening marker", m.opts.YumConfFile, YumMarkerEnd)
			}
			inManaged = false
			continue
		}
		if !inManaged {
			cleaned = append(cleaned, line)
		}
	}
	if inManaged {
		return fmt.Errorf("malformed %s: unclosed %s marker (missing %s); refusing to modify file", m.opts.YumConfFile, YumMarkerBegin, YumMarkerEnd)
	}

	var outLines []string
	if !enabled {
		outLines = cleaned
	} else {
		block := []string{
			YumMarkerBegin,
			fmt.Sprintf("proxy=http://127.0.0.1:%d", mixedPort),
			YumMarkerEnd,
		}
		mainIdx := -1
		insertAt := -1
		for i, line := range cleaned {
			if sec, ok := parseINISectionHeader(line); ok {
				if strings.EqualFold(sec, "main") {
					mainIdx = i
					continue
				}
				if mainIdx >= 0 && insertAt < 0 {
					insertAt = i
					break
				}
			}
		}
		if mainIdx < 0 {
			outLines = append(outLines, "[main]")
			outLines = append(outLines, block...)
			outLines = append(outLines, cleaned...)
		} else {
			if insertAt < 0 {
				insertAt = len(cleaned)
			}
			outLines = append(outLines, cleaned[:insertAt]...)
			outLines = append(outLines, block...)
			outLines = append(outLines, cleaned[insertAt:]...)
		}
	}

	rendered := strings.Join(outLines, "\n") + "\n"
	return execx.AtomicWriteFile(m.opts.YumConfFile, []byte(rendered), origPerm, m.runner, true)
}

func splitLinesNormalized(s string) []string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	s = strings.TrimSuffix(s, "\n")
	if s == "" {
		return nil
	}
	return strings.Split(s, "\n")
}
