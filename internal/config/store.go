package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"strconv"

	"gopkg.in/yaml.v3"
)

// LoadConfig loads /etc/dclash/config.yaml, applying forward schema migrations
// and backfilling omitted fields from DefaultConfig.
func LoadConfig(path string) (Config, error) {
	cfg := DefaultConfig()
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return cfg, nil
		}
		return Config{}, fmt.Errorf("read config %s: %w", path, err)
	}
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return Config{}, fmt.Errorf("parse config %s: %w", path, err)
	}
	cfg = migrateConfig(cfg)
	cfg.Env.NoProxy = NormalizeNoProxy(cfg.Env.NoProxy)
	cfg.Docker.NoProxy = NormalizeNoProxy(cfg.Docker.NoProxy)
	cfg.TProxy.BypassCIDRs = NormalizeNoProxy(cfg.TProxy.BypassCIDRs)
	if err := ValidateConfig(cfg); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

func migrateConfig(cfg Config) Config {
	def := DefaultConfig()
	if cfg.SchemaVersion < 1 {
		cfg.SchemaVersion = CurrentConfigSchemaVersion
	}
	if cfg.Ports.Mixed == 0 {
		cfg.Ports.Mixed = def.Ports.Mixed
	}
	if cfg.Ports.Redir == 0 {
		cfg.Ports.Redir = def.Ports.Redir
	}
	if cfg.Ports.TProxy == 0 {
		cfg.Ports.TProxy = def.Ports.TProxy
	}
	if cfg.Ports.DNS == 0 {
		cfg.Ports.DNS = def.Ports.DNS
	}
	if cfg.Ports.Controller == 0 {
		cfg.Ports.Controller = def.Ports.Controller
	}
	if cfg.Mode == "" {
		cfg.Mode = def.Mode
	}
	if cfg.LogLevel == "" {
		cfg.LogLevel = def.LogLevel
	}
	if cfg.UserAgent == "" {
		cfg.UserAgent = def.UserAgent
	}
	if cfg.TProxy.Engine == "" {
		cfg.TProxy.Engine = def.TProxy.Engine
	}
	if cfg.TProxy.ConfirmTimeoutSec == 0 {
		cfg.TProxy.ConfirmTimeoutSec = def.TProxy.ConfirmTimeoutSec
	}
	return cfg
}

// SaveConfig validates and atomically writes config.yaml with mode 0640.
func SaveConfig(path string, c Config) error {
	c.SchemaVersion = CurrentConfigSchemaVersion
	c.Env.NoProxy = NormalizeNoProxy(c.Env.NoProxy)
	c.Docker.NoProxy = NormalizeNoProxy(c.Docker.NoProxy)
	c.TProxy.BypassCIDRs = NormalizeNoProxy(c.TProxy.BypassCIDRs)
	if err := ValidateConfig(c); err != nil {
		return err
	}
	data, err := yaml.Marshal(&c)
	if err != nil {
		return fmt.Errorf("marshal config: %w", err)
	}
	return atomicWrite(path, data, 0o640)
}

// LoadState reads /var/lib/dclash/state.json, returning DefaultState if absent.
func LoadState(path string) (State, error) {
	st := DefaultState()
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return st, nil
		}
		return State{}, fmt.Errorf("read state %s: %w", path, err)
	}
	if err := json.Unmarshal(data, &st); err != nil {
		return State{}, fmt.Errorf("parse state %s: %w", path, err)
	}
	if st.SchemaVersion < 1 {
		st.SchemaVersion = CurrentStateSchemaVersion
	}
	if st.Subscriptions == nil {
		st.Subscriptions = []SubscriptionMeta{}
	}
	if st.TProxyState == "" {
		st.TProxyState = "off"
	}
	return st, nil
}

// SaveState atomically persists state.json with mode 0640.
func SaveState(path string, s State) error {
	s.SchemaVersion = CurrentStateSchemaVersion
	if s.Subscriptions == nil {
		s.Subscriptions = []SubscriptionMeta{}
	}
	data, err := json.MarshalIndent(&s, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal state: %w", err)
	}
	data = append(data, '\n')
	return atomicWrite(path, data, 0o640)
}

func atomicWrite(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("mkdir %s: %w", dir, err)
	}
	tmp, err := os.CreateTemp(dir, ".dclash-tmp-*")
	if err != nil {
		return fmt.Errorf("create temp in %s: %w", dir, err)
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	cleanup = false
	if os.Geteuid() == 0 {
		if g, err := user.LookupGroup("dclash-ops"); err == nil {
			if gid, err := strconv.Atoi(g.Gid); err == nil {
				_ = os.Chown(path, 0, gid)
			}
		}
	}
	return nil
}
