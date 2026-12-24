package daemon

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/user"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"dclash-tui/internal/config"
	"dclash-tui/internal/doctor"
	"dclash-tui/internal/mihomo"
	"dclash-tui/internal/profile"
	"dclash-tui/internal/sysproxy/docker"
	"dclash-tui/internal/sysproxy/execx"
	"dclash-tui/internal/sysproxy/shell"
	"dclash-tui/internal/sysproxy/tproxy"
	"dclash-tui/internal/version"
	"dclash-tui/pkg/ipc"
)

// OperatorManager manages Linux dclash-ops group membership (satisfied by internal/install.Manager).
type OperatorManager interface {
	ListOperators() ([]string, error)
	GrantOperator(ctx context.Context, username string) error
	RevokeOperator(ctx context.Context, username string) error
}

// Deps configures the daemon server and allows dependency injection in tests.
type Deps struct {
	Paths           config.Paths
	Runner          execx.Runner
	ShellMgr        *shell.Manager
	DockerMgr       *docker.Manager
	TProxyEng       *tproxy.Engine
	ProfileMgr      *profile.Manager
	KernelMgr       *mihomo.KernelManager
	GeoMgr          *mihomo.GeoDataManager
	MihomoAPI       *mihomo.APIClient
	Supervisor      *mihomo.Supervisor
	OperatorMgr     OperatorManager
	Secret          string
	PeerUIDOverride func() int
	MihomoUID       int
	SkipMihomoBoot  bool
	DoctorProbes    []doctor.ProbeTarget
}

// Server is the root dclashd daemon exposing HTTP+WS over Unix Domain Socket.
type Server struct {
	paths       config.Paths
	runner      execx.Runner
	shellMgr    *shell.Manager
	dockerMgr   *docker.Manager
	tproxyEng   *tproxy.Engine
	profileMgr  *profile.Manager
	kernelMgr   *mihomo.KernelManager
	geoMgr      *mihomo.GeoDataManager
	mihomoAPI   *mihomo.APIClient
	supervisor  *mihomo.Supervisor
	operatorMgr OperatorManager
	watchdog    *Watchdog

	peerUIDOverride func() int
	mihomoUID       int
	skipMihomoBoot  bool
	doctorProbes    []doctor.ProbeTarget

	mu         sync.Mutex
	stateMu    sync.Mutex
	cfg        config.Config
	secret     string
	logs       []ipc.LogEntry
	httpServer *http.Server
	listener   net.Listener
	cancelBg   context.CancelFunc
}

// CleanupNet is invoked by `dclash daemon cleanup-net` (systemd ExecStopPost) to guarantee
// DCLASH_* iptables chains are always cleaned up on daemon stop/crash.
func CleanupNet(ctx context.Context, runner execx.Runner) error {
	if runner == nil {
		runner = execx.NewRealRunner()
	}
	eng := tproxy.NewEngine(runner, "")
	return eng.Teardown(ctx)
}

// NewServer constructs a fully wired dclash daemon.
func NewServer(deps Deps) (*Server, error) {
	paths := deps.Paths
	if paths.SocketPath == "" {
		paths = config.DefaultPaths()
	}
	runner := deps.Runner
	if runner == nil {
		runner = execx.NewRealRunner()
	}
	cfg, err := config.LoadConfig(paths.ConfigFile)
	if err != nil {
		return nil, fmt.Errorf("load config: %w", err)
	}
	if _, err := config.LoadState(paths.StateFile); err != nil {
		return nil, fmt.Errorf("load state: %w", err)
	}

	secret := deps.Secret
	if secret == "" {
		secret = loadOrCreateSecret(paths.SecretFile)
	}

	shellMgr := deps.ShellMgr
	if shellMgr == nil {
		shellMgr = shell.NewManager(runner, shell.Options{
			ProfileProxyFile:  paths.ProfileProxyFile,
			ProfileHelperFile: paths.ProfileHelperFile,
			YumConfFile:       paths.YumConfFile,
			BackupDir:         paths.BackupsDir,
		})
	}
	dockerMgr := deps.DockerMgr
	if dockerMgr == nil {
		dockerMgr = docker.NewManager(runner, docker.Options{
			DropInPath:     paths.DockerDropInFile,
			DaemonJSONPath: paths.DockerDaemonJSON,
		})
	}
	tproxyEng := deps.TProxyEng
	if tproxyEng == nil {
		tproxyEng = tproxy.NewEngine(runner, paths.SSHDConfigFile)
	}
	kernelMgr := deps.KernelMgr
	if kernelMgr == nil {
		kernelMgr = mihomo.NewKernelManager(paths.KernelsDir, runner)
	}
	geoMgr := deps.GeoMgr
	if geoMgr == nil {
		geoMgr = mihomo.NewGeoDataManager(paths.MihomoDir)
	}
	mihomoAPI := deps.MihomoAPI
	if mihomoAPI == nil {
		mihomoAPI = mihomo.NewAPIClient(fmt.Sprintf("http://127.0.0.1:%d", cfg.Ports.Controller), secret)
	}

	s := &Server{
		paths:           paths,
		runner:          runner,
		shellMgr:        shellMgr,
		dockerMgr:       dockerMgr,
		tproxyEng:       tproxyEng,
		kernelMgr:       kernelMgr,
		geoMgr:          geoMgr,
		mihomoAPI:       mihomoAPI,
		operatorMgr:     deps.OperatorMgr,
		peerUIDOverride: deps.PeerUIDOverride,
		mihomoUID:       deps.MihomoUID,
		skipMihomoBoot:  deps.SkipMihomoBoot,
		doctorProbes:    deps.DoctorProbes,
		cfg:             cfg,
		secret:          secret,
	}

	s.watchdog = NewWatchdog(tproxyEng, time.Duration(cfg.TProxy.ConfirmTimeoutSec)*time.Second, func(state TProxyState, persisted bool, detail string) {
		s.appendLog("info", "[tproxy] "+detail)
		s.mu.Lock()
		s.cfg.TProxy.Enabled = persisted
		cfgCopy := s.cfg
		s.mu.Unlock()
		_ = config.SaveConfig(s.paths.ConfigFile, cfgCopy)

		// Always reload fresh state.json under stateMu so subscriptions & git_proxy_owned
		// added after daemon startup are NEVER overwritten by stale in-memory state.
		s.stateMu.Lock()
		if freshSt, err := config.LoadState(s.paths.StateFile); err == nil {
			freshSt.TProxyState = string(state)
			_ = config.SaveState(s.paths.StateFile, freshSt)
		}
		s.stateMu.Unlock()
	})

	if deps.Supervisor != nil {
		s.supervisor = deps.Supervisor
	} else {
		s.supervisor = mihomo.NewSupervisor(mihomo.SupervisorOptions{
			MihomoDir:    paths.MihomoDir,
			RunAsUser:    "dclash",
			KernelPathFn: kernelMgr.CurrentPath,
			APIClient:    mihomoAPI,
			OnCrash: func(err error) {
				s.appendLog("error", fmt.Sprintf("mihomo crashed: %v", err))
				s.mu.Lock()
				failOpen := s.cfg.TProxy.FailOpen
				s.mu.Unlock()
				if failOpen {
					s.watchdog.OnMihomoCrash(context.Background())
				}
			},
			OnReady: func() {
				s.appendLog("info", "mihomo controller ready")
				s.watchdog.OnMihomoReady(context.Background(), s.buildTProxyParams("", ""))
			},
		})
	}

	if deps.ProfileMgr != nil {
		s.profileMgr = deps.ProfileMgr
	} else {
		s.profileMgr = profile.NewManager(paths, paths.ResolvConfFile, s.supervisor.ValidateConfig)
	}

	return s, nil
}

// Start binds the Unix socket, starts Mihomo supervision (unless skipped), runs boot recovery, and spawns schedulers.
func (s *Server) Start(ctx context.Context) error {
	sockDir := filepath.Dir(s.paths.SocketPath)
	if err := os.MkdirAll(sockDir, 0o755); err != nil {
		return fmt.Errorf("mkdir socket dir: %w", err)
	}
	_ = os.Remove(s.paths.SocketPath)

	ln, err := net.Listen("unix", s.paths.SocketPath)
	if err != nil {
		return fmt.Errorf("listen unix %s: %w", s.paths.SocketPath, err)
	}
	_ = os.Chmod(s.paths.SocketPath, 0o660)
	chownSocketGroup(s.paths.SocketPath, "dclash-ops")

	srv := &http.Server{
		Handler: s.Handler(),
		ConnContext: func(c context.Context, conn net.Conn) context.Context {
			if s.peerUIDOverride != nil {
				return withPeerUID(c, s.peerUIDOverride())
			}
			return withPeerUID(c, extractPeerUID(conn))
		},
	}

	bgCtx, cancelBg := context.WithCancel(ctx)
	s.mu.Lock()
	s.listener = ln
	s.httpServer = srv
	s.cancelBg = cancelBg
	s.mu.Unlock()

	go func() {
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			s.appendLog("error", "UDS server exited: "+err.Error())
		}
	}()

	if !s.skipMihomoBoot {
		// Ensure runtime config exists if an active subscription is stored.
		_ = s.profileMgr.RenderAndApply(bgCtx, s.snapshotConfig(), s.secret, nil)
		_ = s.supervisor.Start(bgCtx, s.paths.RuntimeConfig)

		s.mu.Lock()
		restore := s.cfg.TProxy.Enabled && s.cfg.TProxy.AutoRestoreOnBoot
		s.mu.Unlock()
		if restore {
			go func() {
				bootCtx, cancel := context.WithTimeout(bgCtx, 15*time.Second)
				defer cancel()
				_ = s.watchdog.BootRestore(bootCtx, true, func(c context.Context) error {
					return s.supervisor.WaitReady(c, 15*time.Second)
				}, s.buildTProxyParams("", ""))
			}()
		}
	}

	go s.runBackgroundLoops(bgCtx)
	s.appendLog("info", "dclash daemon listening on "+s.paths.SocketPath)
	return nil
}

// Shutdown cleanly stops background loops, HTTP server, Mihomo, and tears down transparent proxy rules.
func (s *Server) Shutdown(ctx context.Context) error {
	s.mu.Lock()
	cancel := s.cancelBg
	srv := s.httpServer
	s.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	if srv != nil {
		_ = srv.Shutdown(ctx)
	}
	_ = s.tproxyEng.Teardown(ctx)
	if !s.skipMihomoBoot && s.supervisor != nil {
		_ = s.supervisor.Stop(ctx)
	}
	_ = os.Remove(s.paths.SocketPath)
	return nil
}

// Handler builds the HTTP router for all /api/v1/* endpoints.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/status", s.handleStatus)
	mux.HandleFunc("/api/v1/mode", s.handleMode)
	mux.HandleFunc("/api/v1/subscriptions", s.handleSubscriptions)
	mux.HandleFunc("/api/v1/subscriptions/import", s.handleSubImport)
	mux.HandleFunc("/api/v1/subscriptions/use", s.handleSubUse)
	mux.HandleFunc("/api/v1/subscriptions/rollback", s.handleSubRollback)
	mux.HandleFunc("/api/v1/subscriptions/", s.handleSubByID)
	mux.HandleFunc("/api/v1/env", s.handleEnv)
	mux.HandleFunc("/api/v1/env/no-proxy", s.handleEnvNoProxy)
	mux.HandleFunc("/api/v1/docker", s.handleDockerStatus)
	mux.HandleFunc("/api/v1/docker/toggle", s.handleDockerToggle)
	mux.HandleFunc("/api/v1/docker/restart", s.handleDockerRestart)
	mux.HandleFunc("/api/v1/docker/no-proxy", s.handleDockerNoProxy)
	mux.HandleFunc("/api/v1/tproxy", s.handleTProxyStatus)
	mux.HandleFunc("/api/v1/tproxy/enable", s.handleTProxyEnable)
	mux.HandleFunc("/api/v1/tproxy/confirm", s.handleTProxyConfirm)
	mux.HandleFunc("/api/v1/tproxy/disable", s.handleTProxyDisable)
	mux.HandleFunc("/api/v1/tproxy/rules", s.handleTProxyRules)
	mux.HandleFunc("/api/v1/kernel", s.handleKernelList)
	mux.HandleFunc("/api/v1/kernel/check", s.handleKernelCheck)
	mux.HandleFunc("/api/v1/kernel/import", s.handleKernelImport)
	mux.HandleFunc("/api/v1/kernel/download", s.handleKernelDownload)
	mux.HandleFunc("/api/v1/kernel/upgrade", s.handleKernelUpgrade)
	mux.HandleFunc("/api/v1/kernel/use", s.handleKernelUse)
	mux.HandleFunc("/api/v1/kernel/rollback", s.handleKernelRollback)
	mux.HandleFunc("/api/v1/kernel/", s.handleKernelByVersion)
	mux.HandleFunc("/api/v1/geodata", s.handleGeoDataStatus)
	mux.HandleFunc("/api/v1/geodata/import", s.handleGeoDataImport)
	mux.HandleFunc("/api/v1/geodata/update", s.handleGeoDataUpdate)
	mux.HandleFunc("/api/v1/override", s.handleOverride)
	mux.HandleFunc("/api/v1/settings", s.handleSettings)
	mux.HandleFunc("/api/v1/doctor", s.handleDoctor)
	mux.HandleFunc("/api/v1/operators", s.handleOperatorsList)
	mux.HandleFunc("/api/v1/operators/grant", s.handleOperatorGrant)
	mux.HandleFunc("/api/v1/operators/revoke", s.handleOperatorRevoke)
	mux.HandleFunc("/api/v1/logs/daemon", s.handleDaemonLogs)
	mux.HandleFunc("/api/v1/mihomo/", s.handleMihomoProxy)
	return mux
}

func (s *Server) handleStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeAPIError(w, http.StatusMethodNotAllowed, "method_not_allowed", "GET required", "")
		return
	}
	uid := peerUIDFromContext(r.Context())
	cfg := s.snapshotConfig()
	st, _ := config.LoadState(s.paths.StateFile)
	sup := s.supervisor.Status()

	mihomoRunning := sup.Running
	mihomoVer := sup.Version
	if !mihomoRunning && s.mihomoAPI != nil {
		if v, err := s.mihomoAPI.Version(r.Context()); err == nil && v != "" {
			mihomoRunning = true
			mihomoVer = v
		}
	}

	var activeSub *config.SubscriptionMeta
	for i := range st.Subscriptions {
		if st.Subscriptions[i].ID == st.ActiveSubID {
			subCopy := st.Subscriptions[i]
			activeSub = &subCopy
			break
		}
	}

	shellSt, _ := s.shellMgr.Status()
	dockerSt, _ := s.dockerMgr.Inspect(r.Context())
	if len(dockerSt.NoProxy) == 0 {
		dockerSt.NoProxy = cfg.Docker.NoProxy
	}
	tproxySt := s.watchdog.Status()
	if len(tproxySt.SSHPorts) == 0 {
		tproxySt.SSHPorts = s.tproxyEng.DetectedSSHPorts(cfg.TProxy.SSHPorts)
	}
	tproxySt.BypassOutboundSSH = cfg.TProxy.BypassOutboundSSH
	tproxySt.BypassCIDRs = cfg.TProxy.BypassCIDRs

	osPretty, kernelRel := s.detectHostOS(r.Context())

	resp := ipc.StatusResponse{
		Role:           roleForUID(uid),
		PeerUID:        uid,
		DaemonVersion:  version.Version,
		OSPretty:       osPretty,
		KernelRelease:  kernelRel,
		Mode:           cfg.Mode,
		Standby:        sup.Standby && !mihomoRunning,
		MihomoRunning:  mihomoRunning,
		MihomoVersion:  mihomoVer,
		MihomoError:    sup.LastError,
		MixedPort:      cfg.Ports.Mixed,
		RedirPort:      cfg.Ports.Redir,
		TProxyPort:     cfg.Ports.TProxy,
		DNSPort:        cfg.Ports.DNS,
		ControllerPort: cfg.Ports.Controller,
		AllowLAN:       cfg.AllowLAN,
		MirrorURL:      cfg.MirrorURL,
		AutoUpdateMin:  cfg.AutoUpdateMinutes,
		ActiveSub:      activeSub,
		Env: ipc.EnvStatus{
			Enabled:             cfg.Env.Enabled,
			ProfileActive:       shellSt.ProfileActive,
			YumEnabled:          cfg.Env.YumEnabled,
			YumActive:           shellSt.YumActive,
			YumExternalConflict: shellSt.YumExternalConflict,
			GitEnabled:          cfg.Env.GitEnabled,
			GitOwned:            st.GitProxyOwned,
			MixedPort:           cfg.Ports.Mixed,
			NoProxy:             cfg.Env.NoProxy,
		},
		Docker:  dockerSt,
		TProxy:  tproxySt,
		GeoData: s.geoMgr.Status(),
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleMode(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeAPIError(w, http.StatusMethodNotAllowed, "method_not_allowed", "POST required", "")
		return
	}
	var req ipc.ModeRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeAPIError(w, http.StatusBadRequest, "bad_json", err.Error(), "")
		return
	}
	if err := config.ValidateMode(req.Mode); err != nil {
		writeAPIError(w, http.StatusBadRequest, "invalid_mode", err.Error(), "")
		return
	}

	next := s.snapshotConfig()
	next.Mode = req.Mode
	if err := config.SaveConfig(s.paths.ConfigFile, next); err != nil {
		writeAPIError(w, http.StatusInternalServerError, "save_failed", err.Error(), "")
		return
	}
	if s.mihomoAPI != nil {
		if err := s.mihomoAPI.PatchMode(r.Context(), req.Mode); err != nil && s.supervisor.Status().Running {
			writeAPIError(w, http.StatusBadGateway, "mihomo_mode_failed", err.Error(), "")
			return
		}
	}
	s.mu.Lock()
	s.cfg.Mode = req.Mode
	s.mu.Unlock()
	s.appendLog("info", "routing mode switched to "+req.Mode)
	writeJSON(w, http.StatusOK, map[string]string{"mode": req.Mode})
}

func (s *Server) handleSubscriptions(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		st, err := config.LoadState(s.paths.StateFile)
		if err != nil {
			writeAPIError(w, http.StatusInternalServerError, "state_error", err.Error(), "")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"active_id":     st.ActiveSubID,
			"subscriptions": st.Subscriptions,
		})
	case http.MethodPost:
		if !requireAdmin(w, r) {
			return
		}
		var req ipc.SubAddRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeAPIError(w, http.StatusBadRequest, "bad_json", err.Error(), "")
			return
		}
		cfg := s.snapshotConfig()
		meta, err := s.profileMgr.AddFromURL(r.Context(), req.Name, req.URL, cfg.Ports.Mixed, cfg.UserAgent)
		if err != nil {
			writeAPIError(w, http.StatusBadRequest, "sub_fetch_failed", err.Error(), "")
			return
		}
		if req.Activate {
			if err := s.profileMgr.Activate(r.Context(), meta.ID, cfg, s.secret, s.reloadMihomo); err != nil {
				writeAPIError(w, http.StatusBadRequest, "sub_activate_failed", err.Error(), "")
				return
			}
		}
		s.appendLog("info", "added subscription "+meta.Name)
		writeJSON(w, http.StatusOK, meta)
	default:
		writeAPIError(w, http.StatusMethodNotAllowed, "method_not_allowed", "GET or POST required", "")
	}
}

func (s *Server) handleSubImport(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeAPIError(w, http.StatusMethodNotAllowed, "method_not_allowed", "POST required", "")
		return
	}
	if !requireAdmin(w, r) {
		return
	}
	var req ipc.SubImportRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeAPIError(w, http.StatusBadRequest, "bad_json", err.Error(), "")
		return
	}
	meta, err := s.profileMgr.ImportFromBytes(req.Name, []byte(req.Content))
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, "sub_import_failed", err.Error(), "")
		return
	}
	if req.Activate {
		if err := s.profileMgr.Activate(r.Context(), meta.ID, s.snapshotConfig(), s.secret, s.reloadMihomo); err != nil {
			writeAPIError(w, http.StatusBadRequest, "sub_activate_failed", err.Error(), "")
			return
		}
	}
	writeJSON(w, http.StatusOK, meta)
}

func (s *Server) handleSubUse(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeAPIError(w, http.StatusMethodNotAllowed, "method_not_allowed", "POST required", "")
		return
	}
	if !requireAdmin(w, r) {
		return
	}
	var req ipc.SubUseRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeAPIError(w, http.StatusBadRequest, "bad_json", err.Error(), "")
		return
	}
	if err := s.profileMgr.Activate(r.Context(), req.ID, s.snapshotConfig(), s.secret, s.reloadMihomo); err != nil {
		writeAPIError(w, http.StatusBadRequest, "sub_activate_failed", err.Error(), "")
		return
	}
	s.appendLog("info", "activated subscription "+req.ID)
	writeJSON(w, http.StatusOK, map[string]string{"active_id": req.ID})
}

func (s *Server) handleSubRollback(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeAPIError(w, http.StatusMethodNotAllowed, "method_not_allowed", "POST required", "")
		return
	}
	if !requireAdmin(w, r) {
		return
	}
	if err := s.profileMgr.Rollback(r.Context(), s.reloadMihomo); err != nil {
		writeAPIError(w, http.StatusBadRequest, "rollback_failed", err.Error(), "")
		return
	}
	s.appendLog("warn", "rolled back to last-known-good runtime config")
	writeJSON(w, http.StatusOK, map[string]string{"status": "rolled_back"})
}

func (s *Server) handleSubByID(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/api/v1/subscriptions/")
	if strings.HasSuffix(rest, "/update") && r.Method == http.MethodPost {
		// Operators are allowed to refresh existing subscriptions!
		id := strings.TrimSuffix(rest, "/update")
		cfg := s.snapshotConfig()
		meta, err := s.profileMgr.Update(r.Context(), id, cfg.Ports.Mixed, cfg.UserAgent)
		if err != nil {
			writeAPIError(w, http.StatusBadRequest, "sub_update_failed", err.Error(), "")
			return
		}
		st, _ := config.LoadState(s.paths.StateFile)
		if st.ActiveSubID == id {
			if err := s.profileMgr.RenderAndApply(r.Context(), cfg, s.secret, s.reloadMihomo); err != nil {
				writeAPIError(w, http.StatusBadRequest, "sub_reload_failed", err.Error(), "")
				return
			}
		}
		s.appendLog("info", "updated subscription "+meta.Name)
		writeJSON(w, http.StatusOK, meta)
		return
	}

	if r.Method == http.MethodDelete && rest != "" && !strings.Contains(rest, "/") {
		if !requireAdmin(w, r) {
			return
		}
		if err := s.profileMgr.Delete(rest); err != nil {
			writeAPIError(w, http.StatusBadRequest, "sub_delete_failed", err.Error(), "")
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"deleted": rest})
		return
	}
	writeAPIError(w, http.StatusNotFound, "not_found", "unknown subscription endpoint", "")
}

func (s *Server) handleEnv(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		cfg := s.snapshotConfig()
		st, _ := config.LoadState(s.paths.StateFile)
		sh, _ := s.shellMgr.Status()
		writeJSON(w, http.StatusOK, ipc.EnvStatus{
			Enabled:             cfg.Env.Enabled,
			ProfileActive:       sh.ProfileActive,
			YumEnabled:          cfg.Env.YumEnabled,
			YumActive:           sh.YumActive,
			YumExternalConflict: sh.YumExternalConflict,
			GitEnabled:          cfg.Env.GitEnabled,
			GitOwned:            st.GitProxyOwned,
			MixedPort:           cfg.Ports.Mixed,
			NoProxy:             cfg.Env.NoProxy,
		})
	case http.MethodPost:
		if !requireAdmin(w, r) {
			return
		}
		var req ipc.EnvUpdateRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeAPIError(w, http.StatusBadRequest, "bad_json", err.Error(), "")
			return
		}
		next := s.snapshotConfig()
		if req.Enabled != nil {
			next.Env.Enabled = *req.Enabled
		}
		if req.YumEnabled != nil {
			next.Env.YumEnabled = *req.YumEnabled
		}
		if req.GitEnabled != nil {
			next.Env.GitEnabled = *req.GitEnabled
		}

		if err := s.shellMgr.ApplyProfile(r.Context(), next.Env.Enabled, next.Ports.Mixed, next.Env.NoProxy); err != nil {
			writeAPIError(w, http.StatusInternalServerError, "env_profile_failed", err.Error(), "")
			return
		}
		if req.YumEnabled != nil {
			if err := s.shellMgr.ApplyYum(r.Context(), next.Env.YumEnabled, next.Ports.Mixed); err != nil {
				writeAPIError(w, http.StatusInternalServerError, "env_yum_failed", err.Error(), "")
				return
			}
		}
		s.stateMu.Lock()
		st, _ := config.LoadState(s.paths.StateFile)
		if req.GitEnabled != nil {
			nowOwned, err := s.shellMgr.ApplyGit(r.Context(), next.Env.GitEnabled, next.Ports.Mixed, st.GitProxyOwned)
			if err != nil {
				s.stateMu.Unlock()
				writeAPIError(w, http.StatusBadRequest, "env_git_failed", err.Error(), "")
				return
			}
			st.GitProxyOwned = nowOwned
			_ = config.SaveState(s.paths.StateFile, st)
		}
		s.stateMu.Unlock()

		if err := config.SaveConfig(s.paths.ConfigFile, next); err != nil {
			writeAPIError(w, http.StatusInternalServerError, "save_failed", err.Error(), "")
			return
		}
		s.mu.Lock()
		s.cfg.Env = next.Env
		s.mu.Unlock()

		sh, _ := s.shellMgr.Status()
		var warns []string
		if sh.YumExternalConflict {
			warns = append(warns, "检测到 /etc/yum.conf 存在非 dclash 托管的手工 proxy= 配置，可能产生冲突")
		}
		writeJSON(w, http.StatusOK, ipc.EnvStatus{
			Enabled:             next.Env.Enabled,
			ProfileActive:       sh.ProfileActive,
			YumEnabled:          next.Env.YumEnabled,
			YumActive:           sh.YumActive,
			YumExternalConflict: sh.YumExternalConflict,
			GitEnabled:          next.Env.GitEnabled,
			GitOwned:            st.GitProxyOwned,
			MixedPort:           next.Ports.Mixed,
			NoProxy:             next.Env.NoProxy,
			Warnings:            warns,
		})
	default:
		writeAPIError(w, http.StatusMethodNotAllowed, "method_not_allowed", "GET or POST required", "")
	}
}

func (s *Server) handleEnvNoProxy(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeAPIError(w, http.StatusMethodNotAllowed, "method_not_allowed", "POST required", "")
		return
	}
	if !requireAdmin(w, r) {
		return
	}
	var req ipc.NoProxyMutateRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeAPIError(w, http.StatusBadRequest, "bad_json", err.Error(), "")
		return
	}
	if err := config.ValidateNoProxyEntry(req.Entry); err != nil {
		writeAPIError(w, http.StatusBadRequest, "invalid_no_proxy", err.Error(), "")
		return
	}

	nextList, err := mutateNoProxyList(s.snapshotConfig().Env.NoProxy, req.Action, req.Entry)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, "invalid_action", err.Error(), "")
		return
	}
	next := s.snapshotConfig()
	next.Env.NoProxy = nextList
	if err := config.SaveConfig(s.paths.ConfigFile, next); err != nil {
		writeAPIError(w, http.StatusInternalServerError, "save_failed", err.Error(), "")
		return
	}
	s.mu.Lock()
	s.cfg.Env.NoProxy = next.Env.NoProxy
	s.mu.Unlock()

	if next.Env.Enabled {
		_ = s.shellMgr.ApplyProfile(r.Context(), true, next.Ports.Mixed, next.Env.NoProxy)
	}
	warns := s.propagateUnifiedNoProxy(r.Context(), next)

	sh, _ := s.shellMgr.Status()
	st, _ := config.LoadState(s.paths.StateFile)
	writeJSON(w, http.StatusOK, ipc.EnvStatus{
		Enabled:             next.Env.Enabled,
		ProfileActive:       sh.ProfileActive,
		YumEnabled:          next.Env.YumEnabled,
		YumActive:           sh.YumActive,
		YumExternalConflict: sh.YumExternalConflict,
		GitEnabled:          next.Env.GitEnabled,
		GitOwned:            st.GitProxyOwned,
		MixedPort:           next.Ports.Mixed,
		NoProxy:             next.Env.NoProxy,
		Warnings:            warns,
	})
}

func (s *Server) handleDockerStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeAPIError(w, http.StatusMethodNotAllowed, "method_not_allowed", "GET required", "")
		return
	}
	st, err := s.dockerMgr.Inspect(r.Context())
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, "docker_inspect_failed", err.Error(), "")
		return
	}
	if len(st.NoProxy) == 0 {
		st.NoProxy = s.snapshotConfig().Docker.NoProxy
	}
	writeJSON(w, http.StatusOK, st)
}

func (s *Server) handleDockerToggle(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeAPIError(w, http.StatusMethodNotAllowed, "method_not_allowed", "POST required", "")
		return
	}
	if !requireAdmin(w, r) {
		return
	}
	var req ipc.DockerToggleRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeAPIError(w, http.StatusBadRequest, "bad_json", err.Error(), "")
		return
	}

	next := s.snapshotConfig()
	next.Docker.Enabled = req.Enabled

	ds, err := s.dockerMgr.Apply(r.Context(), req.Enabled, next.Ports.Mixed, next.Docker.NoProxy)
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, "docker_apply_failed", err.Error(), "")
		return
	}
	if err := config.SaveConfig(s.paths.ConfigFile, next); err != nil {
		writeAPIError(w, http.StatusInternalServerError, "save_failed", err.Error(), "")
		return
	}
	s.mu.Lock()
	s.cfg.Docker.Enabled = req.Enabled
	s.mu.Unlock()
	writeJSON(w, http.StatusOK, ipc.DockerToggleResponse{Status: ds})
}

func (s *Server) handleDockerRestart(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeAPIError(w, http.StatusMethodNotAllowed, "method_not_allowed", "POST required", "")
		return
	}
	if !requireAdmin(w, r) {
		return
	}
	ds, err := s.dockerMgr.Restart(r.Context())
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, "docker_restart_failed", err.Error(), "")
		return
	}
	s.appendLog("info", "restarted dockerd to apply pull proxy")
	writeJSON(w, http.StatusOK, ds)
}

func (s *Server) handleDockerNoProxy(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeAPIError(w, http.StatusMethodNotAllowed, "method_not_allowed", "POST required", "")
		return
	}
	if !requireAdmin(w, r) {
		return
	}
	var req ipc.NoProxyMutateRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeAPIError(w, http.StatusBadRequest, "bad_json", err.Error(), "")
		return
	}
	if err := config.ValidateNoProxyEntry(req.Entry); err != nil {
		writeAPIError(w, http.StatusBadRequest, "invalid_no_proxy", err.Error(), "")
		return
	}

	nextList, err := mutateNoProxyList(s.snapshotConfig().Docker.NoProxy, req.Action, req.Entry)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, "invalid_action", err.Error(), "")
		return
	}
	next := s.snapshotConfig()
	next.Docker.NoProxy = nextList

	if err := config.SaveConfig(s.paths.ConfigFile, next); err != nil {
		writeAPIError(w, http.StatusInternalServerError, "save_failed", err.Error(), "")
		return
	}
	s.mu.Lock()
	s.cfg.Docker.NoProxy = next.Docker.NoProxy
	s.mu.Unlock()

	var ds ipc.DockerStatus
	if next.Docker.Enabled {
		ds, err = s.dockerMgr.Apply(r.Context(), true, next.Ports.Mixed, next.Docker.NoProxy)
	} else {
		ds, err = s.dockerMgr.Inspect(r.Context())
		ds.NoProxy = next.Docker.NoProxy
	}
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, "docker_noproxy_failed", err.Error(), "")
		return
	}
	// Unified no_proxy propagation to Mihomo DIRECT rules + TProxy bypass CIDRs!
	warns := s.propagateUnifiedNoProxy(r.Context(), next)
	writeJSON(w, http.StatusOK, ipc.DockerToggleResponse{Status: ds, Warnings: warns})
}

func (s *Server) handleTProxyStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeAPIError(w, http.StatusMethodNotAllowed, "method_not_allowed", "GET required", "")
		return
	}
	cfg := s.snapshotConfig()
	st := s.watchdog.Status()
	if len(st.SSHPorts) == 0 {
		st.SSHPorts = s.tproxyEng.DetectedSSHPorts(cfg.TProxy.SSHPorts)
	}
	st.BypassOutboundSSH = cfg.TProxy.BypassOutboundSSH
	st.BypassCIDRs = cfg.TProxy.BypassCIDRs
	writeJSON(w, http.StatusOK, st)
}

func (s *Server) handleTProxyEnable(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeAPIError(w, http.StatusMethodNotAllowed, "method_not_allowed", "POST required", "")
		return
	}
	if !requireAdmin(w, r) {
		return
	}
	var req ipc.TProxyEnableRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeAPIError(w, http.StatusBadRequest, "bad_json", err.Error(), "")
		return
	}

	prevCfg := s.snapshotConfig()
	nextCfg := prevCfg
	if req.Engine != "" {
		if err := config.ValidateEngine(req.Engine); err != nil {
			writeAPIError(w, http.StatusBadRequest, "invalid_engine", err.Error(), "")
			return
		}
		nextCfg.TProxy.Engine = req.Engine
	}
	if req.BypassOutboundSSH != nil {
		nextCfg.TProxy.BypassOutboundSSH = *req.BypassOutboundSSH
	}
	if len(req.BypassCIDRs) > 0 {
		for _, entry := range req.BypassCIDRs {
			if err := config.ValidateNoProxyEntry(entry); err != nil {
				writeAPIError(w, http.StatusBadRequest, "invalid_bypass_cidr", err.Error(), "")
				return
			}
		}
		nextCfg.TProxy.BypassCIDRs = config.NormalizeNoProxy(req.BypassCIDRs)
	}

	engineChanged := nextCfg.TProxy.Engine != prevCfg.TProxy.Engine
	needCap := nextCfg.TProxy.Engine == config.EngineTProxy || nextCfg.TProxy.Engine == config.EngineTUN
	if needCap {
		if err := s.kernelMgr.EnsureCapabilities(r.Context(), true); err != nil {
			writeAPIError(w, http.StatusBadRequest, "tproxy_caps_failed",
				fmt.Sprintf("无法为 %s 引擎设置内核能力（请安装 libcap 或改用默认 redirect 引擎）: %v", nextCfg.TProxy.Engine, err), "")
			return
		}
	}

	// Re-render Mihomo runtime config when switching engines (e.g. injecting tproxy-port: 7894 or tun: gvisor).
	if engineChanged || needCap {
		renderCfg := nextCfg
		renderCfg.TProxy.Enabled = true
		if err := s.profileMgr.RenderAndApply(r.Context(), renderCfg, s.secret, func(ctx context.Context, runtimePath string) error {
			// File capabilities from setcap only take effect on execve, so restart Mihomo on tproxy/tun.
			if needCap && !s.skipMihomoBoot && s.supervisor != nil {
				if err := s.supervisor.Restart(ctx, runtimePath); err != nil {
					return err
				}
				return s.supervisor.WaitReady(ctx, 10*time.Second)
			}
			return s.reloadMihomo(ctx, runtimePath)
		}); err != nil {
			writeAPIError(w, http.StatusInternalServerError, "tproxy_mihomo_prepare_failed", err.Error(), "")
			return
		}
	}

	params := s.buildTProxyParamsFor(nextCfg, nextCfg.TProxy.Engine, req.CallerSSHIP)
	resp, err := s.watchdog.Enable(r.Context(), params, req.SkipConfirm)
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, "tproxy_enable_failed", err.Error(), "")
		return
	}

	// Commit updated engine/bypass settings only after Apply succeeded.
	s.mu.Lock()
	s.cfg.TProxy.Engine = nextCfg.TProxy.Engine
	s.cfg.TProxy.BypassOutboundSSH = nextCfg.TProxy.BypassOutboundSSH
	s.cfg.TProxy.BypassCIDRs = nextCfg.TProxy.BypassCIDRs
	committed := s.cfg
	s.mu.Unlock()
	_ = config.SaveConfig(s.paths.ConfigFile, committed)

	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleTProxyConfirm(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeAPIError(w, http.StatusMethodNotAllowed, "method_not_allowed", "POST required", "")
		return
	}
	if !requireAdmin(w, r) {
		return
	}
	var req ipc.TProxyConfirmRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeAPIError(w, http.StatusBadRequest, "bad_json", err.Error(), "")
		return
	}
	if err := s.watchdog.Confirm(req.TxnID); err != nil {
		writeAPIError(w, http.StatusBadRequest, "tproxy_confirm_failed", err.Error(), "")
		return
	}
	writeJSON(w, http.StatusOK, s.watchdog.Status())
}

func (s *Server) handleTProxyDisable(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeAPIError(w, http.StatusMethodNotAllowed, "method_not_allowed", "POST required", "")
		return
	}
	if !requireAdmin(w, r) {
		return
	}
	if err := s.watchdog.Disable(r.Context()); err != nil {
		writeAPIError(w, http.StatusInternalServerError, "tproxy_disable_failed", err.Error(), "")
		return
	}
	writeJSON(w, http.StatusOK, s.watchdog.Status())
}

func (s *Server) handleTProxyRules(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeAPIError(w, http.StatusMethodNotAllowed, "method_not_allowed", "GET required", "")
		return
	}
	rules, err := s.tproxyEng.SnapshotRules(r.Context())
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, "rules_snapshot_failed", err.Error(), "")
		return
	}
	writeJSON(w, http.StatusOK, ipc.TProxyRulesResponse{
		Engine: s.snapshotConfig().TProxy.Engine,
		Rules:  rules,
	})
}

func (s *Server) handleKernelList(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeAPIError(w, http.StatusMethodNotAllowed, "method_not_allowed", "GET required", "")
		return
	}
	list, err := s.kernelMgr.List()
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, "kernel_list_failed", err.Error(), "")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"kernels": list})
}

func (s *Server) handleKernelImport(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeAPIError(w, http.StatusMethodNotAllowed, "method_not_allowed", "POST required", "")
		return
	}
	if !requireAdmin(w, r) {
		return
	}
	var req ipc.KernelImportRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeAPIError(w, http.StatusBadRequest, "bad_json", err.Error(), "")
		return
	}
	info, err := s.kernelMgr.ImportFile(r.Context(), req.Path, req.VersionHint)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, "kernel_import_failed", err.Error(), "")
		return
	}
	if req.Activate {
		if err := s.kernelMgr.Use(info.Version); err != nil {
			writeAPIError(w, http.StatusInternalServerError, "kernel_use_failed", err.Error(), "")
			return
		}
		info.Active = true
		if !s.skipMihomoBoot {
			_ = s.supervisor.Restart(r.Context(), s.paths.RuntimeConfig)
		}
	}
	writeJSON(w, http.StatusOK, info)
}

func (s *Server) handleKernelCheck(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeAPIError(w, http.StatusMethodNotAllowed, "method_not_allowed", "GET required", "")
		return
	}
	cfg := s.snapshotConfig()
	mirror := strings.TrimSpace(r.URL.Query().Get("mirror"))
	if mirror == "" {
		mirror = cfg.MirrorURL
	}
	proxyPort := 0
	if s.supervisor != nil && s.supervisor.Status().Running {
		proxyPort = cfg.Ports.Mixed
	}
	chk, err := s.kernelMgr.CheckUpdate(r.Context(), mirror, proxyPort)
	if err != nil {
		writeAPIError(w, http.StatusBadGateway, "kernel_check_failed", err.Error(), "")
		return
	}
	writeJSON(w, http.StatusOK, chk)
}

func (s *Server) handleKernelDownload(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeAPIError(w, http.StatusMethodNotAllowed, "method_not_allowed", "POST required", "")
		return
	}
	if !requireAdmin(w, r) {
		return
	}
	var req ipc.KernelDownloadRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeAPIError(w, http.StatusBadRequest, "bad_json", err.Error(), "")
		return
	}
	cfg := s.snapshotConfig()
	mirror := req.MirrorURL
	if mirror == "" {
		mirror = cfg.MirrorURL
	}
	proxyPort := 0
	if s.supervisor != nil && s.supervisor.Status().Running {
		proxyPort = cfg.Ports.Mixed
	}
	info, err := s.kernelMgr.DownloadReleaseWithOptions(r.Context(), mihomo.DownloadOptions{
		Version:   req.Version,
		MirrorURL: mirror,
		Arch:      runtime.GOARCH,
		ProxyPort: proxyPort,
	})
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, "kernel_download_failed", err.Error(), "")
		return
	}
	if req.WithGeoData {
		gs := s.geoMgr.Status()
		if !gs.GeoIPPresent || !gs.GeoSitePresent {
			_ = s.geoMgr.DownloadWithProxy(r.Context(), mirror, proxyPort)
		}
	}
	if req.Activate {
		if err := s.activateKernelWithSafety(r.Context(), cfg, info.Version); err != nil {
			writeAPIError(w, http.StatusInternalServerError, "kernel_activate_failed", err.Error(), "")
			return
		}
		info.Active = true
	}
	s.appendLog("info", "installed mihomo kernel "+info.Version)
	writeJSON(w, http.StatusOK, info)
}

func (s *Server) handleKernelUpgrade(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeAPIError(w, http.StatusMethodNotAllowed, "method_not_allowed", "POST required", "")
		return
	}
	if !requireAdmin(w, r) {
		return
	}
	var req ipc.KernelUpgradeRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil && err.Error() != "EOF" {
		writeAPIError(w, http.StatusBadRequest, "bad_json", err.Error(), "")
		return
	}
	cfg := s.snapshotConfig()
	mirror := strings.TrimSpace(req.MirrorURL)
	if mirror == "" {
		mirror = cfg.MirrorURL
	}
	proxyPort := 0
	if s.supervisor != nil && s.supervisor.Status().Running {
		proxyPort = cfg.Ports.Mixed
	}

	chk, err := s.kernelMgr.CheckUpdate(r.Context(), mirror, proxyPort)
	if err != nil {
		writeAPIError(w, http.StatusBadGateway, "kernel_check_failed", err.Error(), "")
		return
	}
	if !chk.UpdateAvailable && !req.Force {
		geoUpdated := false
		if req.WithGeoData {
			if err := s.geoMgr.DownloadWithProxy(r.Context(), mirror, proxyPort); err == nil {
				geoUpdated = true
			}
		}
		writeJSON(w, http.StatusOK, ipc.KernelUpgradeResponse{
			PreviousVersion: chk.CurrentVersion,
			CurrentVersion:  chk.CurrentVersion,
			Upgraded:        false,
			GeoDataUpdated:  geoUpdated,
			Message:         fmt.Sprintf("当前内核 %s 已是最新版本", chk.CurrentVersion),
		})
		return
	}

	info, err := s.kernelMgr.DownloadReleaseWithOptions(r.Context(), mihomo.DownloadOptions{
		Version:   chk.LatestVersion,
		MirrorURL: mirror,
		Arch:      runtime.GOARCH,
		ProxyPort: proxyPort,
	})
	if err != nil {
		writeAPIError(w, http.StatusBadGateway, "kernel_upgrade_download_failed", err.Error(), "")
		return
	}
	if err := s.activateKernelWithSafety(r.Context(), cfg, info.Version); err != nil {
		writeAPIError(w, http.StatusInternalServerError, "kernel_upgrade_activate_failed", err.Error(), "")
		return
	}

	geoUpdated := false
	if req.WithGeoData {
		if err := s.geoMgr.DownloadWithProxy(r.Context(), mirror, proxyPort); err == nil {
			geoUpdated = true
		}
	}
	s.appendLog("info", fmt.Sprintf("upgraded mihomo kernel %s -> %s", chk.CurrentVersion, info.Version))
	writeJSON(w, http.StatusOK, ipc.KernelUpgradeResponse{
		PreviousVersion: chk.CurrentVersion,
		CurrentVersion:  info.Version,
		Upgraded:        true,
		GeoDataUpdated:  geoUpdated,
		Message:         fmt.Sprintf("内核已升级: %s -> %s", chk.CurrentVersion, info.Version),
	})
}

func (s *Server) handleKernelByVersion(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodDelete {
		writeAPIError(w, http.StatusMethodNotAllowed, "method_not_allowed", "DELETE required", "")
		return
	}
	if !requireAdmin(w, r) {
		return
	}
	ver := strings.TrimPrefix(r.URL.Path, "/api/v1/kernel/")
	if ver == "" || strings.Contains(ver, "/") {
		writeAPIError(w, http.StatusBadRequest, "invalid_version", "kernel version required", "")
		return
	}
	if err := s.kernelMgr.Remove(ver); err != nil {
		writeAPIError(w, http.StatusBadRequest, "kernel_remove_failed", err.Error(), "")
		return
	}
	s.appendLog("info", "removed inactive mihomo kernel "+ver)
	writeJSON(w, http.StatusOK, map[string]string{"removed": ver})
}

func (s *Server) activateKernelWithSafety(ctx context.Context, cfg config.Config, version string) error {
	hadPrev := s.kernelMgr.CurrentVersion() != ""
	if err := s.kernelMgr.Use(version); err != nil {
		return err
	}
	if cfg.TProxy.Engine == config.EngineTProxy || cfg.TProxy.Engine == config.EngineTUN {
		if err := s.kernelMgr.EnsureCapabilities(ctx, true); err != nil {
			if hadPrev {
				_, _ = s.kernelMgr.Rollback()
			}
			return err
		}
	}
	if s.skipMihomoBoot || s.supervisor == nil {
		return nil
	}
	if _, err := os.Stat(s.paths.RuntimeConfig); err != nil {
		// No active subscription yet; standby until user adds a subscription.
		return nil
	}
	if err := s.supervisor.Restart(ctx, s.paths.RuntimeConfig); err != nil {
		if hadPrev {
			_, _ = s.kernelMgr.Rollback()
			_ = s.supervisor.Restart(ctx, s.paths.RuntimeConfig)
		}
		return err
	}
	if err := s.supervisor.WaitReady(ctx, 10*time.Second); err != nil {
		if hadPrev {
			_, _ = s.kernelMgr.Rollback()
			_ = s.supervisor.Restart(ctx, s.paths.RuntimeConfig)
		}
		return fmt.Errorf("new kernel %s failed readiness check (rolled back to previous version): %w", version, err)
	}
	return nil
}

func (s *Server) handleKernelUse(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeAPIError(w, http.StatusMethodNotAllowed, "method_not_allowed", "POST required", "")
		return
	}
	if !requireAdmin(w, r) {
		return
	}
	var req ipc.KernelUseRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeAPIError(w, http.StatusBadRequest, "bad_json", err.Error(), "")
		return
	}
	if err := s.kernelMgr.Use(req.Version); err != nil {
		writeAPIError(w, http.StatusBadRequest, "kernel_use_failed", err.Error(), "")
		return
	}
	if !s.skipMihomoBoot {
		_ = s.supervisor.Restart(r.Context(), s.paths.RuntimeConfig)
	}
	writeJSON(w, http.StatusOK, map[string]string{"version": req.Version})
}

func (s *Server) handleKernelRollback(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeAPIError(w, http.StatusMethodNotAllowed, "method_not_allowed", "POST required", "")
		return
	}
	if !requireAdmin(w, r) {
		return
	}
	ver, err := s.kernelMgr.Rollback()
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, "kernel_rollback_failed", err.Error(), "")
		return
	}
	if !s.skipMihomoBoot {
		_ = s.supervisor.Restart(r.Context(), s.paths.RuntimeConfig)
	}
	writeJSON(w, http.StatusOK, map[string]string{"version": ver})
}

func (s *Server) handleGeoDataStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeAPIError(w, http.StatusMethodNotAllowed, "method_not_allowed", "GET required", "")
		return
	}
	writeJSON(w, http.StatusOK, s.geoMgr.Status())
}

func (s *Server) handleGeoDataImport(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeAPIError(w, http.StatusMethodNotAllowed, "method_not_allowed", "POST required", "")
		return
	}
	if !requireAdmin(w, r) {
		return
	}
	var req ipc.GeoDataImportRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeAPIError(w, http.StatusBadRequest, "bad_json", err.Error(), "")
		return
	}
	var err error
	if req.BundlePath != "" {
		err = s.geoMgr.ImportBundle(req.BundlePath)
	} else {
		err = s.geoMgr.ImportFiles(req.GeoIPPath, req.GeoSitePath)
	}
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, "geodata_import_failed", err.Error(), "")
		return
	}
	writeJSON(w, http.StatusOK, s.geoMgr.Status())
}

func (s *Server) handleGeoDataUpdate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeAPIError(w, http.StatusMethodNotAllowed, "method_not_allowed", "POST required", "")
		return
	}
	if !requireAdmin(w, r) {
		return
	}
	cfg := s.snapshotConfig()
	proxyPort := 0
	if s.supervisor != nil && s.supervisor.Status().Running {
		proxyPort = cfg.Ports.Mixed
	}
	if err := s.geoMgr.DownloadWithProxy(r.Context(), cfg.MirrorURL, proxyPort); err != nil {
		writeAPIError(w, http.StatusBadGateway, "geodata_download_failed", err.Error(), "")
		return
	}
	writeJSON(w, http.StatusOK, s.geoMgr.Status())
}

func (s *Server) handleOverride(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		raw, _ := os.ReadFile(s.paths.OverrideFile)
		writeJSON(w, http.StatusOK, ipc.OverrideResponse{
			Path:    s.paths.OverrideFile,
			Content: string(raw),
		})
	case http.MethodPut:
		if !requireAdmin(w, r) {
			return
		}
		var req ipc.OverrideSaveRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeAPIError(w, http.StatusBadRequest, "bad_json", err.Error(), "")
			return
		}
		if err := profile.CheckOverrideValid([]byte(req.Content)); err != nil {
			writeAPIError(w, http.StatusBadRequest, "invalid_override", err.Error(), "")
			return
		}
		if err := execx.AtomicWriteFile(s.paths.OverrideFile, []byte(req.Content), 0o640, s.runner, true); err != nil {
			writeAPIError(w, http.StatusInternalServerError, "save_override_failed", err.Error(), "")
			return
		}
		_ = execx.ChownFile(s.paths.OverrideFile, "root", "dclash-ops")
		if err := s.profileMgr.RenderAndApply(r.Context(), s.snapshotConfig(), s.secret, s.reloadMihomo); err != nil {
			writeAPIError(w, http.StatusBadRequest, "override_apply_failed", err.Error(), "")
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "saved"})
	default:
		writeAPIError(w, http.StatusMethodNotAllowed, "method_not_allowed", "GET or PUT required", "")
	}
}

func (s *Server) handleSettings(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPut {
		writeAPIError(w, http.StatusMethodNotAllowed, "method_not_allowed", "PUT required", "")
		return
	}
	if !requireAdmin(w, r) {
		return
	}
	var req ipc.SettingsUpdateRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeAPIError(w, http.StatusBadRequest, "bad_json", err.Error(), "")
		return
	}
	prev := s.snapshotConfig()
	next := prev
	if req.Ports != nil {
		next.Ports = *req.Ports
	}
	if req.AllowLAN != nil {
		next.AllowLAN = *req.AllowLAN
	}
	if req.MirrorURL != nil {
		next.MirrorURL = strings.TrimSpace(*req.MirrorURL)
	}
	if req.AutoUpdateMinutes != nil {
		next.AutoUpdateMinutes = *req.AutoUpdateMinutes
	}
	if req.LogLevel != nil && strings.TrimSpace(*req.LogLevel) != "" {
		next.LogLevel = strings.TrimSpace(*req.LogLevel)
	}
	if err := config.ValidateConfig(next); err != nil {
		writeAPIError(w, http.StatusBadRequest, "invalid_config", err.Error(), "")
		return
	}
	if err := config.SaveConfig(s.paths.ConfigFile, next); err != nil {
		writeAPIError(w, http.StatusInternalServerError, "save_failed", err.Error(), "")
		return
	}
	s.mu.Lock()
	s.cfg = next
	if next.Ports.Controller != prev.Ports.Controller {
		s.mihomoAPI = mihomo.NewAPIClient(fmt.Sprintf("http://127.0.0.1:%d", next.Ports.Controller), s.secret)
	}
	s.mu.Unlock()

	if err := s.profileMgr.RenderAndApply(r.Context(), next, s.secret, s.reloadMihomo); err != nil {
		writeAPIError(w, http.StatusBadRequest, "settings_apply_failed", err.Error(), "")
		return
	}
	s.handleStatus(w, r)
}

func (s *Server) handleDoctor(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeAPIError(w, http.StatusMethodNotAllowed, "method_not_allowed", "GET required", "")
		return
	}
	cfg := s.snapshotConfig()
	st, _ := config.LoadState(s.paths.StateFile)
	st.TProxyState = s.watchdog.Status().State
	d := doctor.New(doctor.Deps{
		Config:     cfg,
		State:      st,
		Paths:      s.paths,
		Runner:     s.runner,
		ShellMgr:   s.shellMgr,
		DockerMgr:  s.dockerMgr,
		TProxyEng:  s.tproxyEng,
		KernelMgr:  s.kernelMgr,
		GeoMgr:       s.geoMgr,
		MihomoAPI:    s.mihomoAPI,
		ResolvPath:   s.paths.ResolvConfFile,
		ProbeTargets: s.doctorProbes,
	})
	writeJSON(w, http.StatusOK, d.Run(r.Context()))
}

func (s *Server) handleOperatorsList(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeAPIError(w, http.StatusMethodNotAllowed, "method_not_allowed", "GET required", "")
		return
	}
	if s.operatorMgr == nil {
		writeJSON(w, http.StatusOK, map[string]any{"operators": []string{}})
		return
	}
	ops, err := s.operatorMgr.ListOperators()
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, "operators_list_failed", err.Error(), "")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"operators": ops})
}

func (s *Server) handleOperatorGrant(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeAPIError(w, http.StatusMethodNotAllowed, "method_not_allowed", "POST required", "")
		return
	}
	if !requireAdmin(w, r) {
		return
	}
	var req ipc.OperatorRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeAPIError(w, http.StatusBadRequest, "bad_json", err.Error(), "")
		return
	}
	if s.operatorMgr == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "operator_mgr_unavailable", "operator manager unavailable", "")
		return
	}
	if err := s.operatorMgr.GrantOperator(r.Context(), req.Username); err != nil {
		writeAPIError(w, http.StatusBadRequest, "operator_grant_failed", err.Error(), "")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"granted": req.Username})
}

func (s *Server) handleOperatorRevoke(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeAPIError(w, http.StatusMethodNotAllowed, "method_not_allowed", "POST required", "")
		return
	}
	if !requireAdmin(w, r) {
		return
	}
	var req ipc.OperatorRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeAPIError(w, http.StatusBadRequest, "bad_json", err.Error(), "")
		return
	}
	if s.operatorMgr == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "operator_mgr_unavailable", "operator manager unavailable", "")
		return
	}
	if err := s.operatorMgr.RevokeOperator(r.Context(), req.Username); err != nil {
		writeAPIError(w, http.StatusBadRequest, "operator_revoke_failed", err.Error(), "")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"revoked": req.Username})
}

func (s *Server) handleDaemonLogs(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeAPIError(w, http.StatusMethodNotAllowed, "method_not_allowed", "GET required", "")
		return
	}
	s.mu.Lock()
	logs := append([]ipc.LogEntry(nil), s.logs...)
	s.mu.Unlock()
	if s.supervisor != nil {
		logs = append(logs, s.supervisor.RecentLogs()...)
	}
	sort.SliceStable(logs, func(i, j int) bool {
		return logs[i].Time.Before(logs[j].Time)
	})
	if len(logs) > 500 {
		logs = logs[len(logs)-500:]
	}
	writeJSON(w, http.StatusOK, map[string]any{"logs": logs})
}

func (s *Server) propagateUnifiedNoProxy(ctx context.Context, cfg config.Config) []string {
	split := profile.SplitNoProxyEntries(cfg.Env.NoProxy, cfg.Docker.NoProxy, cfg.TProxy.BypassCIDRs)
	var warns []string
	for _, skipped := range split.SkippedFakeIP {
		warns = append(warns, fmt.Sprintf("条目 %q 与 Mihomo fake-ip 网段 198.18.0.0/15 重叠，已自动忽略透明代理/Mihomo 绕过", skipped))
	}
	_ = s.profileMgr.RenderAndApply(ctx, cfg, s.secret, s.reloadMihomo)
	_ = s.watchdog.ReapplyIfActive(ctx, s.buildTProxyParamsFor(cfg, cfg.TProxy.Engine, ""))
	return warns
}

func (s *Server) reloadMihomo(ctx context.Context, runtimePath string) error {
	if s.mihomoAPI != nil {
		if err := s.mihomoAPI.ReloadConfig(ctx, runtimePath); err == nil {
			return nil
		}
	}
	if s.skipMihomoBoot || s.supervisor == nil {
		return nil
	}
	if err := s.supervisor.Restart(ctx, runtimePath); err != nil {
		return err
	}
	return s.supervisor.WaitReady(ctx, 5*time.Second)
}

func (s *Server) buildTProxyParams(engineOverride, callerSSHIP string) tproxy.ApplyParams {
	return s.buildTProxyParamsFor(s.snapshotConfig(), engineOverride, callerSSHIP)
}

func (s *Server) buildTProxyParamsFor(cfg config.Config, engineOverride, callerSSHIP string) tproxy.ApplyParams {
	eng := engineOverride
	if eng == "" {
		eng = cfg.TProxy.Engine
	}
	uid := s.mihomoUID
	if uid <= 0 {
		uid = mihomo.LookupUserUID("dclash")
	}
	split := profile.SplitNoProxyEntries(cfg.Env.NoProxy, cfg.Docker.NoProxy, cfg.TProxy.BypassCIDRs)
	return tproxy.ApplyParams{
		Engine:            eng,
		MihomoUID:         uid,
		RedirPort:         cfg.Ports.Redir,
		TProxyPort:        cfg.Ports.TProxy,
		DNSPort:           cfg.Ports.DNS,
		SSHPorts:          s.tproxyEng.DetectedSSHPorts(cfg.TProxy.SSHPorts),
		CallerSSHIP:       callerSSHIP,
		BypassOutboundSSH: cfg.TProxy.BypassOutboundSSH,
		BypassCIDRs:       split.CIDRs,
	}
}

func (s *Server) runBackgroundLoops(ctx context.Context) {
	driftTicker := time.NewTicker(30 * time.Second)
	subTicker := time.NewTicker(1 * time.Minute)
	defer driftTicker.Stop()
	defer subTicker.Stop()

	lastSubUpdate := time.Now()
	for {
		select {
		case <-ctx.Done():
			return
		case <-driftTicker.C:
			s.watchdog.ReconcileDrift(ctx, s.buildTProxyParams("", ""))
		case <-subTicker.C:
			cfg := s.snapshotConfig()
			if cfg.AutoUpdateMinutes <= 0 || time.Since(lastSubUpdate) < time.Duration(cfg.AutoUpdateMinutes)*time.Minute {
				continue
			}
			lastSubUpdate = time.Now()
			st, err := config.LoadState(s.paths.StateFile)
			if err != nil || st.ActiveSubID == "" {
				continue
			}
			if _, err := s.profileMgr.Update(ctx, st.ActiveSubID, cfg.Ports.Mixed, cfg.UserAgent); err == nil {
				_ = s.profileMgr.RenderAndApply(ctx, cfg, s.secret, s.reloadMihomo)
				s.appendLog("info", "scheduled subscription refresh completed")
			}
		}
	}
}

func (s *Server) snapshotConfig() config.Config {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cfg
}

func (s *Server) appendLog(level, msg string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.logs = append(s.logs, ipc.LogEntry{
		Time:    time.Now().UTC(),
		Source:  "daemon",
		Level:   level,
		Message: msg,
	})
	if len(s.logs) > 500 {
		s.logs = s.logs[len(s.logs)-500:]
	}
}

func (s *Server) detectHostOS(ctx context.Context) (pretty, kernel string) {
	pretty = runtime.GOOS + "/" + runtime.GOARCH
	kernel = "unknown"
	if data, err := os.ReadFile("/etc/os-release"); err == nil {
		for _, line := range strings.Split(string(data), "\n") {
			if strings.HasPrefix(line, "PRETTY_NAME=") {
				pretty = strings.Trim(strings.TrimPrefix(line, "PRETTY_NAME="), `"`)
				break
			}
		}
	}
	if s.runner != nil {
		if res, err := s.runner.Run(ctx, "uname", "-r"); err == nil && strings.TrimSpace(res.Stdout) != "" {
			kernel = strings.TrimSpace(res.Stdout)
		}
	}
	return pretty, kernel
}

func mutateNoProxyList(list []string, action, entry string) ([]string, error) {
	entry = strings.TrimSpace(entry)
	switch strings.ToLower(strings.TrimSpace(action)) {
	case "add":
		return config.NormalizeNoProxy(append(append([]string(nil), list...), entry)), nil
	case "rm", "remove", "delete":
		out := make([]string, 0, len(list))
		for _, item := range list {
			if !strings.EqualFold(strings.TrimSpace(item), entry) {
				out = append(out, item)
			}
		}
		return config.NormalizeNoProxy(out), nil
	default:
		return nil, fmt.Errorf("invalid no-proxy action %q (want 'add' or 'rm')", action)
	}
}

func loadOrCreateSecret(path string) string {
	if raw, err := os.ReadFile(path); err == nil {
		if s := strings.TrimSpace(string(raw)); len(s) >= 16 {
			return s
		}
	}
	var b [24]byte
	_, _ = rand.Read(b[:])
	sec := hex.EncodeToString(b[:])
	_ = execx.AtomicWriteFile(path, []byte(sec+"\n"), 0o600, nil, false)
	return sec
}

func chownSocketGroup(path, groupName string) {
	g, err := user.LookupGroup(groupName)
	if err != nil {
		return
	}
	gid, err := strconv.Atoi(g.Gid)
	if err != nil {
		return
	}
	_ = os.Chown(path, 0, gid)
}
