package config

import (
	"path/filepath"
	"time"
)

const (
	CurrentConfigSchemaVersion = 1
	CurrentStateSchemaVersion  = 1

	ModeRule   = "rule"
	ModeGlobal = "global"
	ModeDirect = "direct"

	EngineRedirect = "redirect"
	EngineTProxy   = "tproxy"
	EngineTUN      = "tun"

	DefaultSocketPath = "/run/dclash/dclash.sock"
	DefaultUserAgent  = "clash-verge/v2.0.0"
)

// DefaultNoProxy holds safe default intranet bypass entries.
var DefaultNoProxy = []string{
	"localhost",
	"127.0.0.1",
	"::1",
	"10.0.0.0/8",
	"172.16.0.0/12",
	"192.168.0.0/16",
	"100.64.0.0/10",
	".local",
}

// Paths holds all FHS paths managed by dclash-tui.
type Paths struct {
	RootDir           string
	ConfigFile        string
	OverrideFile      string
	StateFile         string
	SubscriptionsDir  string
	KernelsDir        string
	MihomoDir         string
	RuntimeConfig     string
	LastGoodConfig    string
	SecretFile        string
	BackupsDir        string
	SocketPath        string
	SystemdUnit       string
	ProfileProxyFile  string
	ProfileHelperFile string
	YumConfFile       string
	DockerDropInFile  string
	DockerDaemonJSON  string
	SSHDConfigFile    string
	ResolvConfFile    string
	GroupFile         string
}

// DefaultPaths returns the production CentOS 7 / Linux FHS path layout.
func DefaultPaths() Paths {
	return PathsWithRoot("/")
}

// PathsWithRoot builds a complete FHS layout rooted at root (useful for tests).
func PathsWithRoot(root string) Paths {
	j := func(elem ...string) string {
		parts := append([]string{root}, elem...)
		return filepath.Join(parts...)
	}
	return Paths{
		RootDir:           root,
		ConfigFile:        j("etc", "dclash", "config.yaml"),
		OverrideFile:      j("etc", "dclash", "override.yaml"),
		StateFile:         j("var", "lib", "dclash", "state.json"),
		SubscriptionsDir:  j("var", "lib", "dclash", "subscriptions"),
		KernelsDir:        j("var", "lib", "dclash", "kernels"),
		MihomoDir:         j("var", "lib", "dclash", "mihomo"),
		RuntimeConfig:     j("var", "lib", "dclash", "mihomo", "config.yaml"),
		LastGoodConfig:    j("var", "lib", "dclash", "mihomo", "config.last-good.yaml"),
		SecretFile:        j("var", "lib", "dclash", "mihomo", "secret"),
		BackupsDir:        j("var", "lib", "dclash", "backups"),
		SocketPath:        j("run", "dclash", "dclash.sock"),
		SystemdUnit:       j("etc", "systemd", "system", "dclashd.service"),
		ProfileProxyFile:  j("etc", "profile.d", "dclash-proxy.sh"),
		ProfileHelperFile: j("etc", "profile.d", "dclash-helpers.sh"),
		YumConfFile:       j("etc", "yum.conf"),
		DockerDropInFile:  j("etc", "systemd", "system", "docker.service.d", "dclash-proxy.conf"),
		DockerDaemonJSON:  j("etc", "docker", "daemon.json"),
		SSHDConfigFile:    j("etc", "ssh", "sshd_config"),
		ResolvConfFile:    j("etc", "resolv.conf"),
		GroupFile:         j("etc", "group"),
	}
}

// Ports defines Mihomo listener ports managed by dclash.
type Ports struct {
	Mixed      int `yaml:"mixed" json:"mixed"`
	Redir      int `yaml:"redir" json:"redir"`
	TProxy     int `yaml:"tproxy" json:"tproxy"`
	DNS        int `yaml:"dns" json:"dns"`
	Controller int `yaml:"controller" json:"controller"`
}

// EnvConfig controls CLI / Shell / yum / git proxy integration.
type EnvConfig struct {
	Enabled    bool     `yaml:"enabled" json:"enabled"`
	YumEnabled bool     `yaml:"yum_enabled" json:"yum_enabled"`
	GitEnabled bool     `yaml:"git_enabled" json:"git_enabled"`
	NoProxy    []string `yaml:"no_proxy" json:"no_proxy"`
}

// DockerConfig controls Docker daemon (docker pull) proxy integration.
type DockerConfig struct {
	Enabled bool     `yaml:"enabled" json:"enabled"`
	NoProxy []string `yaml:"no_proxy" json:"no_proxy"`
}

// TProxyConfig controls host-local transparent proxy behavior.
type TProxyConfig struct {
	Enabled           bool     `yaml:"enabled" json:"enabled"`
	Engine            string   `yaml:"engine" json:"engine"`
	ConfirmTimeoutSec int      `yaml:"confirm_timeout_sec" json:"confirm_timeout_sec"`
	FailOpen          bool     `yaml:"fail_open" json:"fail_open"`
	AutoRestoreOnBoot bool     `yaml:"auto_restore_on_boot" json:"auto_restore_on_boot"`
	BypassOutboundSSH bool     `yaml:"bypass_outbound_ssh" json:"bypass_outbound_ssh"`
	SSHPorts          []int    `yaml:"ssh_ports,omitempty" json:"ssh_ports,omitempty"`
	BypassCIDRs       []string `yaml:"bypass_cidrs,omitempty" json:"bypass_cidrs,omitempty"`
}

// Config is persisted in /etc/dclash/config.yaml.
type Config struct {
	SchemaVersion     int          `yaml:"schema_version" json:"schema_version"`
	Ports             Ports        `yaml:"ports" json:"ports"`
	AllowLAN          bool         `yaml:"allow_lan" json:"allow_lan"`
	Mode              string       `yaml:"mode" json:"mode"`
	LogLevel          string       `yaml:"log_level" json:"log_level"`
	UserAgent         string       `yaml:"user_agent" json:"user_agent"`
	MirrorURL         string       `yaml:"mirror_url" json:"mirror_url"`
	AutoUpdateMinutes int          `yaml:"auto_update_minutes" json:"auto_update_minutes"`
	Env               EnvConfig    `yaml:"env" json:"env"`
	Docker            DockerConfig `yaml:"docker" json:"docker"`
	TProxy            TProxyConfig `yaml:"tproxy" json:"tproxy"`
}

// Userinfo represents parsed Subscription-Userinfo traffic and expiry metadata.
type Userinfo struct {
	Upload   int64 `json:"upload" yaml:"upload"`
	Download int64 `json:"download" yaml:"download"`
	Total    int64 `json:"total" yaml:"total"`
	Expire   int64 `json:"expire" yaml:"expire"`
}

// SubscriptionMeta tracks a stored Clash/Mihomo YAML subscription.
type SubscriptionMeta struct {
	ID         string    `json:"id"`
	Name       string    `json:"name"`
	URL        string    `json:"url,omitempty"`
	Source     string    `json:"source"` // "url" or "file"
	NodeCount  int       `json:"node_count"`
	UpdatedAt  time.Time `json:"updated_at"`
	Userinfo   *Userinfo `json:"userinfo,omitempty"`
	LastError  string    `json:"last_error,omitempty"`
	HasBackup  bool      `json:"has_backup"`
}

// State is persisted in /var/lib/dclash/state.json.
type State struct {
	SchemaVersion int                `json:"schema_version"`
	ActiveSubID   string             `json:"active_sub_id"`
	Subscriptions []SubscriptionMeta `json:"subscriptions"`
	ActiveKernel  string             `json:"active_kernel"`
	PrevKernel    string             `json:"prev_kernel,omitempty"`
	TProxyState   string             `json:"tproxy_state"`
	GitProxyOwned bool               `json:"git_proxy_owned"`
}

// DefaultConfig returns the CentOS 7 safe baseline configuration.
func DefaultConfig() Config {
	envNoProxy := make([]string, len(DefaultNoProxy))
	copy(envNoProxy, DefaultNoProxy)
	dockerNoProxy := make([]string, len(DefaultNoProxy))
	copy(dockerNoProxy, DefaultNoProxy)
	return Config{
		SchemaVersion: CurrentConfigSchemaVersion,
		Ports: Ports{
			Mixed:      7890,
			Redir:      7893,
			TProxy:     7894,
			DNS:        1053,
			Controller: 19090,
		},
		AllowLAN:          false,
		Mode:              ModeRule,
		LogLevel:          "info",
		UserAgent:         DefaultUserAgent,
		MirrorURL:         "",
		AutoUpdateMinutes: 360,
		Env: EnvConfig{
			Enabled:    false,
			YumEnabled: false,
			GitEnabled: false,
			NoProxy:    envNoProxy,
		},
		Docker: DockerConfig{
			Enabled: false,
			NoProxy: dockerNoProxy,
		},
		TProxy: TProxyConfig{
			Enabled:           false,
			Engine:            EngineRedirect,
			ConfirmTimeoutSec: 30,
			FailOpen:          true,
			AutoRestoreOnBoot: true,
			BypassOutboundSSH: true,
		},
	}
}

// DefaultState returns an empty initial daemon state.
func DefaultState() State {
	return State{
		SchemaVersion: CurrentStateSchemaVersion,
		Subscriptions: []SubscriptionMeta{},
		TProxyState:   "off",
	}
}
