package profile

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"dclash-tui/internal/config"
	"dclash-tui/internal/sysproxy/execx"
	"gopkg.in/yaml.v3"
)

// ValidatorFunc validates a candidate Mihomo runtime YAML (typically via `mihomo -t`).
type ValidatorFunc func(ctx context.Context, candidatePath string) error

// ReloadFunc reloads Mihomo with runtimePath and performs a post-reload health check.
type ReloadFunc func(ctx context.Context, runtimePath string) error

// Manager manages the subscription pool, runtime YAML rendering, validation, and LKG rollback.
type Manager struct {
	paths      config.Paths
	resolvPath string
	validate   ValidatorFunc
}

// NewManager creates a subscription & profile manager.
func NewManager(paths config.Paths, resolvPath string, validate ValidatorFunc) *Manager {
	if resolvPath == "" {
		resolvPath = paths.ResolvConfFile
	}
	return &Manager{
		paths:      paths,
		resolvPath: resolvPath,
		validate:   validate,
	}
}

func (m *Manager) subYAMLPath(id string) string {
	return filepath.Join(m.paths.SubscriptionsDir, id+".yaml")
}

func (m *Manager) subBackupPath(id string) string {
	return filepath.Join(m.paths.SubscriptionsDir, id+".prev.yaml")
}

// AddFromURL fetches a subscription URL, validates it as Clash YAML, stores it, and returns its metadata.
func (m *Manager) AddFromURL(ctx context.Context, name, rawURL string, proxyPort int, userAgent string) (config.SubscriptionMeta, error) {
	body, info, err := FetchURL(ctx, rawURL, proxyPort, userAgent)
	if err != nil {
		return config.SubscriptionMeta{}, err
	}
	nodeCount, err := ValidateSubscriptionYAML(body)
	if err != nil {
		return config.SubscriptionMeta{}, err
	}
	id := newShortID()
	if strings.TrimSpace(name) == "" {
		name = "sub-" + id[:6]
	}
	if err := execx.AtomicWriteFile(m.subYAMLPath(id), body, 0o640, nil, false); err != nil {
		return config.SubscriptionMeta{}, err
	}
	meta := config.SubscriptionMeta{
		ID:        id,
		Name:      strings.TrimSpace(name),
		URL:       strings.TrimSpace(rawURL),
		Source:    "url",
		NodeCount: nodeCount,
		UpdatedAt: time.Now().UTC(),
		Userinfo:  info,
	}
	st, err := config.LoadState(m.paths.StateFile)
	if err != nil {
		return config.SubscriptionMeta{}, err
	}
	st.Subscriptions = append(st.Subscriptions, meta)
	if err := config.SaveState(m.paths.StateFile, st); err != nil {
		return config.SubscriptionMeta{}, err
	}
	return meta, nil
}

// ImportFromBytes imports a Clash/Mihomo YAML subscription from raw bytes (file or stdin).
func (m *Manager) ImportFromBytes(name string, raw []byte) (config.SubscriptionMeta, error) {
	nodeCount, err := ValidateSubscriptionYAML(raw)
	if err != nil {
		return config.SubscriptionMeta{}, err
	}
	id := newShortID()
	if strings.TrimSpace(name) == "" {
		name = "local-" + id[:6]
	}
	if err := execx.AtomicWriteFile(m.subYAMLPath(id), raw, 0o640, nil, false); err != nil {
		return config.SubscriptionMeta{}, err
	}
	meta := config.SubscriptionMeta{
		ID:        id,
		Name:      strings.TrimSpace(name),
		Source:    "file",
		NodeCount: nodeCount,
		UpdatedAt: time.Now().UTC(),
	}
	st, err := config.LoadState(m.paths.StateFile)
	if err != nil {
		return config.SubscriptionMeta{}, err
	}
	st.Subscriptions = append(st.Subscriptions, meta)
	if err := config.SaveState(m.paths.StateFile, st); err != nil {
		return config.SubscriptionMeta{}, err
	}
	return meta, nil
}

// Update refreshes an existing URL subscription in place, keeping a `.prev.yaml` backup.
func (m *Manager) Update(ctx context.Context, id string, proxyPort int, userAgent string) (config.SubscriptionMeta, error) {
	st, err := config.LoadState(m.paths.StateFile)
	if err != nil {
		return config.SubscriptionMeta{}, err
	}
	idx := -1
	for i := range st.Subscriptions {
		if st.Subscriptions[i].ID == id {
			idx = i
			break
		}
	}
	if idx < 0 {
		return config.SubscriptionMeta{}, fmt.Errorf("subscription %q not found", id)
	}
	sub := st.Subscriptions[idx]
	if sub.URL == "" {
		return config.SubscriptionMeta{}, fmt.Errorf("subscription %q is a local file import with no URL", sub.Name)
	}

	body, info, err := FetchURL(ctx, sub.URL, proxyPort, userAgent)
	if err != nil {
		st.Subscriptions[idx].LastError = err.Error()
		_ = config.SaveState(m.paths.StateFile, st)
		return st.Subscriptions[idx], err
	}
	nodeCount, err := ValidateSubscriptionYAML(body)
	if err != nil {
		st.Subscriptions[idx].LastError = err.Error()
		_ = config.SaveState(m.paths.StateFile, st)
		return st.Subscriptions[idx], err
	}

	if old, readErr := os.ReadFile(m.subYAMLPath(id)); readErr == nil && len(old) > 0 {
		_ = execx.AtomicWriteFile(m.subBackupPath(id), old, 0o640, nil, false)
		sub.HasBackup = true
	}
	if err := execx.AtomicWriteFile(m.subYAMLPath(id), body, 0o640, nil, false); err != nil {
		return config.SubscriptionMeta{}, err
	}
	sub.NodeCount = nodeCount
	sub.UpdatedAt = time.Now().UTC()
	if info != nil {
		sub.Userinfo = info
	}
	sub.LastError = ""
	st.Subscriptions[idx] = sub
	if err := config.SaveState(m.paths.StateFile, st); err != nil {
		return config.SubscriptionMeta{}, err
	}
	return sub, nil
}

// Activate renders, validates (`mihomo -t`), atomically swaps with LKG backup, and reloads Mihomo.
// If reload/health check fails, it automatically restores config.last-good.yaml and reloads it.
func (m *Manager) Activate(ctx context.Context, subID string, cfg config.Config, secret string, reload ReloadFunc) error {
	st, err := config.LoadState(m.paths.StateFile)
	if err != nil {
		return err
	}
	found := false
	for _, s := range st.Subscriptions {
		if s.ID == subID {
			found = true
			break
		}
	}
	if !found {
		return fmt.Errorf("subscription %q not found", subID)
	}

	subYAML, err := os.ReadFile(m.subYAMLPath(subID))
	if err != nil {
		return fmt.Errorf("read subscription %s: %w", subID, err)
	}
	if err := m.applyYAMLWithRollback(ctx, subYAML, cfg, secret, reload); err != nil {
		return err
	}
	st.ActiveSubID = subID
	return config.SaveState(m.paths.StateFile, st)
}

// RenderAndApply re-renders the currently active subscription (e.g. after no_proxy/override/mode/port edits).
func (m *Manager) RenderAndApply(ctx context.Context, cfg config.Config, secret string, reload ReloadFunc) error {
	st, err := config.LoadState(m.paths.StateFile)
	if err != nil {
		return err
	}
	if st.ActiveSubID == "" {
		return nil
	}
	subYAML, err := os.ReadFile(m.subYAMLPath(st.ActiveSubID))
	if err != nil {
		return fmt.Errorf("read active subscription %s: %w", st.ActiveSubID, err)
	}
	return m.applyYAMLWithRollback(ctx, subYAML, cfg, secret, reload)
}

// Rollback restores config.last-good.yaml into runtime config.yaml and invokes reload.
func (m *Manager) Rollback(ctx context.Context, reload ReloadFunc) error {
	lkg, err := os.ReadFile(m.paths.LastGoodConfig)
	if err != nil {
		return fmt.Errorf("no last-known-good config available: %w", err)
	}
	if err := execx.AtomicWriteFile(m.paths.RuntimeConfig, lkg, 0o640, nil, false); err != nil {
		return err
	}
	_ = execx.ChownFile(m.paths.RuntimeConfig, "dclash", "dclash")
	if reload != nil {
		return reload(ctx, m.paths.RuntimeConfig)
	}
	return nil
}

// Delete removes a subscription from disk and state (refuses to delete the currently active one unless it's the only one? Refuse active to prevent silent breakage).
func (m *Manager) Delete(id string) error {
	st, err := config.LoadState(m.paths.StateFile)
	if err != nil {
		return err
	}
	if st.ActiveSubID == id {
		return fmt.Errorf("cannot delete active subscription %q; switch to another subscription first", id)
	}
	next := make([]config.SubscriptionMeta, 0, len(st.Subscriptions))
	removed := false
	for _, s := range st.Subscriptions {
		if s.ID == id {
			removed = true
			continue
		}
		next = append(next, s)
	}
	if !removed {
		return fmt.Errorf("subscription %q not found", id)
	}
	_ = os.Remove(m.subYAMLPath(id))
	_ = os.Remove(m.subBackupPath(id))
	st.Subscriptions = next
	return config.SaveState(m.paths.StateFile, st)
}

func (m *Manager) applyYAMLWithRollback(ctx context.Context, subYAML []byte, cfg config.Config, secret string, reload ReloadFunc) error {
	overrideYAML, _ := os.ReadFile(m.paths.OverrideFile)
	hostDNS, _ := ParseHostResolvConf(m.resolvPath)

	rendered, _, err := RenderRuntimeYAML(subYAML, cfg, overrideYAML, hostDNS, secret)
	if err != nil {
		return err
	}

	candidatePath := filepath.Join(m.paths.MihomoDir, "config.candidate.yaml")
	if err := execx.AtomicWriteFile(candidatePath, rendered, 0o640, nil, false); err != nil {
		return fmt.Errorf("write candidate config: %w", err)
	}
	_ = execx.ChownFile(candidatePath, "dclash", "dclash")
	defer func() { _ = os.Remove(candidatePath) }()

	if m.validate != nil {
		if err := m.validate(ctx, candidatePath); err != nil {
			return fmt.Errorf("config validation failed: %w", err)
		}
	}

	// Backup current runtime config as LKG before swapping.
	hadPrev := false
	if prevBytes, readErr := os.ReadFile(m.paths.RuntimeConfig); readErr == nil && len(prevBytes) > 0 {
		if err := execx.AtomicWriteFile(m.paths.LastGoodConfig, prevBytes, 0o640, nil, false); err != nil {
			return fmt.Errorf("save last-good config: %w", err)
		}
		_ = execx.ChownFile(m.paths.LastGoodConfig, "dclash", "dclash")
		hadPrev = true
	}

	if err := execx.AtomicWriteFile(m.paths.RuntimeConfig, rendered, 0o640, nil, false); err != nil {
		return fmt.Errorf("activate runtime config: %w", err)
	}
	_ = execx.ChownFile(m.paths.RuntimeConfig, "dclash", "dclash")

	if reload != nil {
		if err := reload(ctx, m.paths.RuntimeConfig); err != nil {
			if hadPrev {
				if lkgBytes, rerr := os.ReadFile(m.paths.LastGoodConfig); rerr == nil {
					_ = execx.AtomicWriteFile(m.paths.RuntimeConfig, lkgBytes, 0o640, nil, false)
					_ = execx.ChownFile(m.paths.RuntimeConfig, "dclash", "dclash")
					_ = reload(ctx, m.paths.RuntimeConfig)
				}
			}
			return fmt.Errorf("reload failed (rolled back to last-good config): %w", err)
		}
	}
	return nil
}

func newShortID() string {
	var b [6]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// CheckOverrideValid validates raw override YAML syntax.
func CheckOverrideValid(raw []byte) error {
	if len(bytesTrimSpace(raw)) == 0 {
		return nil
	}
	var doc map[string]any
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		return fmt.Errorf("invalid override.yaml: %w", err)
	}
	if doc == nil {
		return errors.New("override.yaml must be a YAML mapping")
	}
	return nil
}
