package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDefaultConfigValues(t *testing.T) {
	cfg := DefaultConfig()

	if cfg.SchemaVersion != CurrentConfigSchemaVersion {
		t.Fatalf("SchemaVersion = %d, want %d", cfg.SchemaVersion, CurrentConfigSchemaVersion)
	}
	if cfg.Ports.Mixed != 7890 {
		t.Fatalf("Ports.Mixed = %d, want 7890", cfg.Ports.Mixed)
	}
	if cfg.Ports.Redir != 7893 {
		t.Fatalf("Ports.Redir = %d, want 7893", cfg.Ports.Redir)
	}
	if cfg.Ports.TProxy != 7894 {
		t.Fatalf("Ports.TProxy = %d, want 7894", cfg.Ports.TProxy)
	}
	if cfg.Ports.DNS != 1053 {
		t.Fatalf("Ports.DNS = %d, want 1053", cfg.Ports.DNS)
	}
	if cfg.Ports.Controller != 19090 {
		t.Fatalf("Ports.Controller = %d, want 19090", cfg.Ports.Controller)
	}
	if cfg.Mode != ModeRule {
		t.Fatalf("Mode = %q, want %q", cfg.Mode, ModeRule)
	}
	if cfg.TProxy.Engine != EngineRedirect {
		t.Fatalf("TProxy.Engine = %q, want %q", cfg.TProxy.Engine, EngineRedirect)
	}
	if cfg.TProxy.ConfirmTimeoutSec != 30 {
		t.Fatalf("TProxy.ConfirmTimeoutSec = %d, want 30", cfg.TProxy.ConfirmTimeoutSec)
	}
	if !cfg.TProxy.FailOpen {
		t.Fatalf("TProxy.FailOpen = false, want true")
	}
	if !cfg.TProxy.AutoRestoreOnBoot {
		t.Fatalf("TProxy.AutoRestoreOnBoot = false, want true")
	}
	if !cfg.TProxy.BypassOutboundSSH {
		t.Fatalf("TProxy.BypassOutboundSSH = false, want true")
	}
	if err := ValidateConfig(cfg); err != nil {
		t.Fatalf("DefaultConfig failed validation: %v", err)
	}
}

func TestLoadSaveConfigMigrationAndAtomic(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")

	legacyYAML := []byte("schema_version: 0\nmode: global\nports:\n  mixed: 7891\n")
	if err := os.WriteFile(cfgPath, legacyYAML, 0o640); err != nil {
		t.Fatalf("write legacy yaml: %v", err)
	}

	cfg, err := LoadConfig(cfgPath)
	if err != nil {
		t.Fatalf("LoadConfig failed: %v", err)
	}
	if cfg.SchemaVersion != CurrentConfigSchemaVersion {
		t.Fatalf("migrated SchemaVersion = %d, want %d", cfg.SchemaVersion, CurrentConfigSchemaVersion)
	}
	if cfg.Mode != ModeGlobal {
		t.Fatalf("Mode = %q, want %q", cfg.Mode, ModeGlobal)
	}
	if cfg.Ports.Mixed != 7891 {
		t.Fatalf("Ports.Mixed = %d, want 7891", cfg.Ports.Mixed)
	}
	if cfg.Ports.Redir != 7893 {
		t.Fatalf("backfilled Ports.Redir = %d, want 7893", cfg.Ports.Redir)
	}
	if cfg.TProxy.ConfirmTimeoutSec != 30 {
		t.Fatalf("backfilled TProxy.ConfirmTimeoutSec = %d, want 30", cfg.TProxy.ConfirmTimeoutSec)
	}

	if err := SaveConfig(cfgPath, cfg); err != nil {
		t.Fatalf("SaveConfig failed: %v", err)
	}
	info, err := os.Stat(cfgPath)
	if err != nil {
		t.Fatalf("stat saved config: %v", err)
	}
	if info.Mode().Perm() != 0o640 {
		t.Fatalf("saved config perm = %o, want 0640", info.Mode().Perm())
	}

	reloaded, err := LoadConfig(cfgPath)
	if err != nil {
		t.Fatalf("reload saved config: %v", err)
	}
	if reloaded.Ports.Mixed != 7891 || reloaded.Mode != ModeGlobal {
		t.Fatalf("round-trip mismatch: %+v", reloaded)
	}
}

func TestValidateConfigRejectsInvalidPortAndMode(t *testing.T) {
	dup := DefaultConfig()
	dup.Ports.Redir = dup.Ports.Mixed
	if err := ValidateConfig(dup); err == nil {
		t.Fatalf("expected error for duplicate ports")
	}

	oob := DefaultConfig()
	oob.Ports.DNS = 70000
	if err := ValidateConfig(oob); err == nil {
		t.Fatalf("expected error for out-of-range port")
	}

	badMode := DefaultConfig()
	badMode.Mode = "auto"
	if err := ValidateConfig(badMode); err == nil {
		t.Fatalf("expected error for invalid mode")
	}

	badEntries := []string{";rm -rf /", "foo$bar", "a b", "bad'quote", "bad\"quote", "foo`id`", "a\nb"}
	for _, entry := range badEntries {
		if err := ValidateNoProxyEntry(entry); err == nil {
			t.Fatalf("ValidateNoProxyEntry(%q) = nil, want error", entry)
		}
		c := DefaultConfig()
		c.Env.NoProxy = append(c.Env.NoProxy, entry)
		if err := ValidateConfig(c); err == nil {
			t.Fatalf("ValidateConfig accepted bad no_proxy %q", entry)
		}
	}
}

func TestNormalizeNoProxyDedupAndTrim(t *testing.T) {
	got := NormalizeNoProxy([]string{" Localhost ", "127.0.0.1", "LOCALHOST", "", "  ", "harbor.Internal.com", "HARBOR.internal.com"})
	want := []string{"Localhost", "127.0.0.1", "harbor.Internal.com"}
	if len(got) != len(want) {
		t.Fatalf("len = %d (%v), want %d (%v)", len(got), got, len(want), want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got[%d] = %q, want %q", i, got[i], want[i])
		}
	}
}

func TestLoadSaveStateRoundTrip(t *testing.T) {
	dir := t.TempDir()
	statePath := filepath.Join(dir, "state.json")

	st := DefaultState()
	st.ActiveSubID = "sub-1"
	st.GitProxyOwned = true
	st.Subscriptions = []SubscriptionMeta{
		{ID: "sub-1", Name: "VPNSH", URL: "https://example.com/sub/abc"},
	}

	if err := SaveState(statePath, st); err != nil {
		t.Fatalf("SaveState failed: %v", err)
	}
	loaded, err := LoadState(statePath)
	if err != nil {
		t.Fatalf("LoadState failed: %v", err)
	}
	if loaded.SchemaVersion != CurrentStateSchemaVersion || loaded.ActiveSubID != "sub-1" || !loaded.GitProxyOwned {
		t.Fatalf("unexpected loaded state: %+v", loaded)
	}
}
