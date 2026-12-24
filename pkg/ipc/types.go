package ipc

import (
	"fmt"
	"time"

	"dclash-tui/internal/config"
)

// Role indicates the peer's authorization tier over the Unix socket.
type Role string

const (
	RoleOperator Role = "operator"
	RoleAdmin    Role = "admin"
)

// APIError is the structured error returned by the daemon HTTP API.
type APIError struct {
	StatusCode   int    `json:"status_code"`
	Code         string `json:"code"`
	Message      string `json:"message"`
	RequiredRole Role   `json:"required_role,omitempty"`
}

func (e *APIError) Error() string {
	if e.RequiredRole != "" {
		return fmt.Sprintf("%s (%s, requires %s)", e.Message, e.Code, e.RequiredRole)
	}
	return fmt.Sprintf("%s (%s)", e.Message, e.Code)
}

// EnvStatus reports shell/yum/git proxy integration state.
type EnvStatus struct {
	Enabled             bool     `json:"enabled"`
	ProfileActive       bool     `json:"profile_active"`
	YumEnabled          bool     `json:"yum_enabled"`
	YumActive           bool     `json:"yum_active"`
	YumExternalConflict bool     `json:"yum_external_conflict"`
	GitEnabled          bool     `json:"git_enabled"`
	GitOwned            bool     `json:"git_owned"`
	MixedPort           int      `json:"mixed_port"`
	NoProxy             []string `json:"no_proxy"`
	Warnings            []string `json:"warnings,omitempty"`
}

// DockerStatus reports dockerd systemd drop-in state.
type DockerStatus struct {
	Installed         bool     `json:"installed"`
	ServiceActive     bool     `json:"service_active"`
	Enabled           bool     `json:"enabled"`
	DropInExists      bool     `json:"drop_in_exists"`
	DropInContent     string   `json:"drop_in_content,omitempty"`
	EffectiveInDaemon bool     `json:"effective_in_daemon"`
	RestartRequired   bool     `json:"restart_required"`
	RunningContainers int      `json:"running_containers"`
	LiveRestore       bool     `json:"live_restore"`
	NoProxy           []string `json:"no_proxy"`
}

// TProxyStatus reports host-local transparent proxy state machine details.
type TProxyStatus struct {
	State             string    `json:"state"` // off, pending_confirm, active, suspended_fail_open
	PersistedEnabled  bool      `json:"persisted_enabled"`
	Engine            string    `json:"engine"`
	TxnID             string    `json:"txn_id,omitempty"`
	ConfirmDeadline   time.Time `json:"confirm_deadline,omitempty"`
	RemainingSec      int       `json:"remaining_sec,omitempty"`
	SSHPorts          []int     `json:"ssh_ports"`
	BypassOutboundSSH bool      `json:"bypass_outbound_ssh"`
	BypassCIDRs       []string  `json:"bypass_cidrs"`
	Warnings          []string  `json:"warnings,omitempty"`
	LastError         string    `json:"last_error,omitempty"`
}

// StatusResponse is returned by GET /api/v1/status.
type StatusResponse struct {
	Role           Role                     `json:"role"`
	PeerUID        int                      `json:"peer_uid"`
	DaemonVersion  string                   `json:"daemon_version"`
	OSPretty       string                   `json:"os_pretty"`
	KernelRelease  string                   `json:"kernel_release"`
	Mode           string                   `json:"mode"`
	Standby        bool                     `json:"standby"`
	MihomoRunning  bool                     `json:"mihomo_running"`
	MihomoVersion  string                   `json:"mihomo_version"`
	MihomoError    string                   `json:"mihomo_error,omitempty"`
	MixedPort      int                      `json:"mixed_port"`
	RedirPort      int                      `json:"redir_port"`
	TProxyPort     int                      `json:"tproxy_port"`
	DNSPort        int                      `json:"dns_port"`
	ControllerPort int                      `json:"controller_port"`
	AllowLAN       bool                     `json:"allow_lan"`
	MirrorURL      string                   `json:"mirror_url"`
	AutoUpdateMin  int                      `json:"auto_update_minutes"`
	ActiveSub      *config.SubscriptionMeta `json:"active_sub,omitempty"`
	Env            EnvStatus                `json:"env"`
	Docker         DockerStatus             `json:"docker"`
	TProxy         TProxyStatus             `json:"tproxy"`
	GeoData        GeoDataStatus            `json:"geodata"`
	Warnings       []string                 `json:"warnings,omitempty"`
}

// ModeRequest switches routing mode (rule / global / direct).
type ModeRequest struct {
	Mode string `json:"mode"`
}

// SubAddRequest adds a subscription by URL.
type SubAddRequest struct {
	Name     string `json:"name"`
	URL      string `json:"url"`
	Activate bool   `json:"activate"`
}

// SubImportRequest imports a subscription from raw YAML content.
type SubImportRequest struct {
	Name     string `json:"name"`
	Content  string `json:"content"`
	Activate bool   `json:"activate"`
}

// SubUseRequest activates a subscription by ID.
type SubUseRequest struct {
	ID string `json:"id"`
}

// EnvUpdateRequest toggles shell/yum/git proxies.
type EnvUpdateRequest struct {
	Enabled    *bool `json:"enabled,omitempty"`
	YumEnabled *bool `json:"yum_enabled,omitempty"`
	GitEnabled *bool `json:"git_enabled,omitempty"`
}

// NoProxyMutateRequest adds or removes a no_proxy entry.
type NoProxyMutateRequest struct {
	Action string `json:"action"` // "add" or "rm"
	Entry  string `json:"entry"`
}

// DockerToggleRequest enables or disables docker pull proxy.
type DockerToggleRequest struct {
	Enabled bool `json:"enabled"`
}

// DockerToggleResponse returns the updated Docker status after drop-in write + reload.
type DockerToggleResponse struct {
	Status   DockerStatus `json:"status"`
	Warnings []string     `json:"warnings,omitempty"`
}

// TProxyEnableRequest enables transparent proxy.
type TProxyEnableRequest struct {
	Engine            string   `json:"engine,omitempty"`
	CallerSSHIP       string   `json:"caller_ssh_ip,omitempty"`
	SkipConfirm       bool     `json:"skip_confirm,omitempty"`
	BypassOutboundSSH *bool    `json:"bypass_outbound_ssh,omitempty"`
	BypassCIDRs       []string `json:"bypass_cidrs,omitempty"`
}

// TProxyEnableResponse returns the pending or active transaction details.
type TProxyEnableResponse struct {
	Status   TProxyStatus `json:"status"`
	Warnings []string     `json:"warnings,omitempty"`
}

// TProxyConfirmRequest confirms a pending transparent proxy transaction.
type TProxyConfirmRequest struct {
	TxnID string `json:"txn_id"`
}

// TProxyRulesResponse holds live iptables rule lines for inspection.
type TProxyRulesResponse struct {
	Engine string   `json:"engine"`
	Rules  []string `json:"rules"`
}

// KernelInfo describes an installed Mihomo binary.
type KernelInfo struct {
	Version   string `json:"version"`
	Path      string `json:"path"`
	Active    bool   `json:"active"`
	SizeBytes int64  `json:"size_bytes"`
}

// KernelImportRequest imports a local Mihomo binary or .gz archive.
type KernelImportRequest struct {
	Path        string `json:"path"`
	VersionHint string `json:"version_hint,omitempty"`
	Activate    bool   `json:"activate"`
}

// KernelDownloadRequest triggers online kernel download/install.
type KernelDownloadRequest struct {
	Version     string `json:"version,omitempty"`
	MirrorURL   string `json:"mirror_url,omitempty"`
	Activate    bool   `json:"activate"`
	WithGeoData bool   `json:"with_geodata,omitempty"`
}

// KernelCheckResponse compares the active installed kernel against the latest upstream release.
type KernelCheckResponse struct {
	CurrentVersion  string `json:"current_version"`
	LatestVersion   string `json:"latest_version"`
	UpdateAvailable bool   `json:"update_available"`
	ReleaseURL      string `json:"release_url,omitempty"`
}

// KernelUpgradeRequest requests upgrading the active Mihomo kernel to the latest upstream release.
type KernelUpgradeRequest struct {
	MirrorURL   string `json:"mirror_url,omitempty"`
	Force       bool   `json:"force,omitempty"`
	WithGeoData bool   `json:"with_geodata,omitempty"`
}

// KernelUpgradeResponse reports the outcome of a kernel upgrade.
type KernelUpgradeResponse struct {
	PreviousVersion string `json:"previous_version"`
	CurrentVersion  string `json:"current_version"`
	Upgraded        bool   `json:"upgraded"`
	GeoDataUpdated  bool   `json:"geodata_updated,omitempty"`
	Message         string `json:"message,omitempty"`
}

// KernelUseRequest switches active Mihomo version.
type KernelUseRequest struct {
	Version string `json:"version"`
}

// GeoDataStatus describes local GeoIP/GeoSite files in Mihomo homedir.
type GeoDataStatus struct {
	GeoIPPresent   bool   `json:"geoip_present"`
	GeoIPPath      string `json:"geoip_path"`
	GeoIPSize      int64  `json:"geoip_size"`
	GeoSitePresent bool   `json:"geosite_present"`
	GeoSitePath    string `json:"geosite_path"`
	GeoSiteSize    int64  `json:"geosite_size"`
}

// GeoDataImportRequest imports GeoIP/GeoSite files or a .tar.gz offline bundle.
type GeoDataImportRequest struct {
	GeoIPPath   string `json:"geoip_path,omitempty"`
	GeoSitePath string `json:"geosite_path,omitempty"`
	BundlePath  string `json:"bundle_path,omitempty"`
}

// OverrideResponse returns /etc/dclash/override.yaml content.
type OverrideResponse struct {
	Path    string `json:"path"`
	Content string `json:"content"`
}

// OverrideSaveRequest saves and validates /etc/dclash/override.yaml.
type OverrideSaveRequest struct {
	Content string `json:"content"`
}

// SettingsUpdateRequest updates editable global daemon settings.
type SettingsUpdateRequest struct {
	Ports             *config.Ports `json:"ports,omitempty"`
	AllowLAN          *bool         `json:"allow_lan,omitempty"`
	MirrorURL         *string       `json:"mirror_url,omitempty"`
	AutoUpdateMinutes *int          `json:"auto_update_minutes,omitempty"`
	LogLevel          *string       `json:"log_level,omitempty"`
}

// DoctorCheck represents a single diagnostic item.
type DoctorCheck struct {
	Category    string `json:"category"` // System, Kernel, DNS, ProxyModes, Connectivity
	Name        string `json:"name"`
	Status      string `json:"status"` // OK, WARN, FAIL
	Detail      string `json:"detail"`
	Remediation string `json:"remediation,omitempty"`
	LatencyMs   int64  `json:"latency_ms,omitempty"`
}

// DoctorReport aggregates all doctor checks.
type DoctorReport struct {
	GeneratedAt time.Time     `json:"generated_at"`
	OKCount     int           `json:"ok_count"`
	WarnCount   int           `json:"warn_count"`
	FailCount   int           `json:"fail_count"`
	Checks      []DoctorCheck `json:"checks"`
}

// OperatorRequest grants or revokes dclash-ops membership.
type OperatorRequest struct {
	Username string `json:"username"`
}

// TrafficSample holds instant up/down bytes per second.
type TrafficSample struct {
	Up   int64 `json:"up"`
	Down int64 `json:"down"`
}

// LogEntry holds a single log line from daemon or Mihomo.
type LogEntry struct {
	Time    time.Time `json:"time"`
	Source  string    `json:"source"` // "daemon" or "mihomo"
	Level   string    `json:"level"`
	Message string    `json:"message"`
}
