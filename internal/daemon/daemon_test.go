package daemon

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"dclash-tui/internal/config"
	"dclash-tui/internal/doctor"
	"dclash-tui/internal/mihomo"
	"dclash-tui/internal/profile"
	"dclash-tui/internal/sysproxy/docker"
	"dclash-tui/internal/sysproxy/execx"
	"dclash-tui/internal/sysproxy/shell"
	"dclash-tui/internal/sysproxy/tproxy"
	"dclash-tui/pkg/ipc"
	"github.com/gorilla/websocket"
)

type fakeOpMgr struct {
	mu    sync.Mutex
	users []string
}

func (f *fakeOpMgr) ListOperators() ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.users...), nil
}

func (f *fakeOpMgr) GrantOperator(_ context.Context, username string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.users = append(f.users, username)
	return nil
}

func (f *fakeOpMgr) RevokeOperator(_ context.Context, username string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	var next []string
	for _, u := range f.users {
		if u != username {
			next = append(next, u)
		}
	}
	f.users = next
	return nil
}

func newShortSocketPath(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "dc-*")
	if err != nil {
		t.Fatalf("mkdirtemp: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return filepath.Join(dir, "d.sock")
}

func TestRBACMatrixEnforcement(t *testing.T) {
	root := t.TempDir()
	paths := config.PathsWithRoot(root)
	paths.SocketPath = newShortSocketPath(t)

	var currentUID atomic.Int32
	currentUID.Store(1000) // Start as non-root operator

	mockMihomo := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/version":
			_ = json.NewEncoder(w).Encode(map[string]any{"version": "v1.19.0"})
		case r.URL.Path == "/configs" && r.Method == http.MethodPatch:
			w.WriteHeader(http.StatusNoContent)
		case r.URL.Path == "/proxies":
			_ = json.NewEncoder(w).Encode(map[string]any{"proxies": map[string]any{}})
		case strings.HasPrefix(r.URL.Path, "/proxies/") && r.Method == http.MethodPut:
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusOK)
		}
	}))
	defer mockMihomo.Close()

	fakeRunner := execx.NewFakeRunner()
	fakeRunner.AllowLookPath("iptables", "/sbin/iptables")
	fakeRunner.AllowLookPath("systemctl", "/usr/bin/systemctl")
	fakeRunner.AllowLookPath("docker", "/usr/bin/docker")
	fakeRunner.StubPrefix(execx.FakeResponse{Result: execx.CmdResult{Stdout: "active\n"}}, "systemctl", "is-active", "docker")

	srv, err := NewServer(Deps{
		Paths:       paths,
		Runner:      fakeRunner,
		MihomoAPI:   mihomo.NewAPIClient(mockMihomo.URL, "secret-123"),
		Secret:      "secret-123",
		OperatorMgr: &fakeOpMgr{},
		PeerUIDOverride: func() int {
			return int(currentUID.Load())
		},
		SkipMihomoBoot: true,
		DoctorProbes:   []doctor.ProbeTarget{},
	})
	if err != nil {
		t.Fatalf("NewServer failed: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := srv.Start(ctx); err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	defer srv.Shutdown(context.Background())

	cli := ipc.NewClient(paths.SocketPath)

	// Operator (UID 1000) allowed on status, mode, doctor, mihomo proxy control.
	st, err := cli.Status(ctx)
	if err != nil || st.Role != ipc.RoleOperator {
		t.Fatalf("operator Status = %+v, err=%v", st, err)
	}
	if err := cli.SetMode(ctx, config.ModeGlobal); err != nil {
		t.Fatalf("operator SetMode should succeed: %v", err)
	}
	if _, err := cli.Doctor(ctx); err != nil {
		t.Fatalf("operator Doctor should succeed: %v", err)
	}
	if err := cli.MihomoProxyRequest(ctx, http.MethodPut, "/proxies/Proxy", map[string]string{"name": "HK-1"}, nil); err != nil {
		t.Fatalf("operator mihomo proxy select should succeed: %v", err)
	}

	// Operator (UID 1000) must get 403 admin-required on host-mutating routes.
	assertForbidden := func(name string, err error) {
		t.Helper()
		if err == nil {
			t.Fatalf("operator %s succeeded, want 403 forbidden", name)
		}
		var apiErr *ipc.APIError
		if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusForbidden || apiErr.RequiredRole != ipc.RoleAdmin {
			t.Fatalf("operator %s got %v, want 403 required_role=admin", name, err)
		}
	}

	_, err = cli.DockerToggle(ctx, ipc.DockerToggleRequest{Enabled: true})
	assertForbidden("DockerToggle", err)
	_, err = cli.DockerRestart(ctx)
	assertForbidden("DockerRestart", err)
	_, err = cli.TProxyEnable(ctx, ipc.TProxyEnableRequest{SkipConfirm: true})
	assertForbidden("TProxyEnable", err)
	en := true
	_, err = cli.EnvUpdate(ctx, ipc.EnvUpdateRequest{Enabled: &en})
	assertForbidden("EnvUpdate", err)
	_, err = cli.KernelImport(ctx, ipc.KernelImportRequest{Path: "/tmp/x"})
	assertForbidden("KernelImport", err)
	assertForbidden("GrantOperator", cli.GrantOperator(ctx, "alice"))
	assertForbidden("SaveOverride", cli.SaveOverride(ctx, "rules: []\n"))

	// Switch to admin (UID 0) via fresh UDS client (new connection triggers ConnContext): all privileged routes succeed.
	currentUID.Store(0)
	adminCli := ipc.NewClient(paths.SocketPath)
	if _, err := adminCli.DockerToggle(ctx, ipc.DockerToggleRequest{Enabled: true}); err != nil {
		t.Fatalf("admin DockerToggle failed: %v", err)
	}
	if err := adminCli.GrantOperator(ctx, "alice"); err != nil {
		t.Fatalf("admin GrantOperator failed: %v", err)
	}
	if err := adminCli.SaveOverride(ctx, "rules:\n  - DOMAIN,test.local,DIRECT\n"); err != nil {
		t.Fatalf("admin SaveOverride failed: %v", err)
	}
}

func TestWatchdogAutoRollbackOnTimeoutAndConfirmLock(t *testing.T) {
	fake := execx.NewFakeRunner()
	fake.AllowLookPath("iptables", "/sbin/iptables")
	eng := tproxy.NewEngine(fake, filepath.Join(t.TempDir(), "sshd_config"))

	wd := NewWatchdog(eng, 80*time.Millisecond, nil)

	// Case A: timeout without confirm -> auto-rollback to OFF.
	resp, err := wd.Enable(context.Background(), tproxy.ApplyParams{Engine: config.EngineRedirect, MihomoUID: 995, RedirPort: 7893, DNSPort: 1053}, false)
	if err != nil {
		t.Fatalf("Enable failed: %v", err)
	}
	if resp.Status.State != string(StatePendingConfirm) || resp.Status.TxnID == "" {
		t.Fatalf("expected pending_confirm with txnID, got %+v", resp.Status)
	}
	time.Sleep(180 * time.Millisecond)
	if wd.Status().State != string(StateOff) {
		t.Fatalf("expected auto-rollback to off after timeout, got %q", wd.Status().State)
	}
	if !fake.Saw("iptables", "-t", "nat", "-X", tproxy.ChainOut) {
		t.Fatalf("expected teardown after timeout")
	}

	// Case B: confirm within timeout -> locked ACTIVE, stays ACTIVE past deadline.
	fake.Reset()
	resp2, err := wd.Enable(context.Background(), tproxy.ApplyParams{Engine: config.EngineRedirect, MihomoUID: 995, RedirPort: 7893, DNSPort: 1053}, false)
	if err != nil {
		t.Fatalf("Enable #2 failed: %v", err)
	}
	if err := wd.Confirm(resp2.Status.TxnID); err != nil {
		t.Fatalf("Confirm failed: %v", err)
	}
	time.Sleep(150 * time.Millisecond)
	if wd.Status().State != string(StateActive) || !wd.Status().PersistedEnabled {
		t.Fatalf("expected state=active persisted=true after confirm, got %+v", wd.Status())
	}
}

func TestFailOpenOnCrashAndAutoRestoreOnRecovery(t *testing.T) {
	fake := execx.NewFakeRunner()
	fake.AllowLookPath("iptables", "/sbin/iptables")
	eng := tproxy.NewEngine(fake, filepath.Join(t.TempDir(), "sshd_config"))
	wd := NewWatchdog(eng, 30*time.Second, nil)

	params := tproxy.ApplyParams{Engine: config.EngineRedirect, MihomoUID: 995, RedirPort: 7893, DNSPort: 1053}
	if _, err := wd.Enable(context.Background(), params, true); err != nil {
		t.Fatalf("Enable failed: %v", err)
	}
	fake.Reset()

	// Mihomo crashes -> Fail-Open teardown immediately!
	wd.OnMihomoCrash(context.Background())
	if wd.Status().State != string(StateSuspendedFailOpen) {
		t.Fatalf("expected suspended_fail_open on crash, got %q", wd.Status().State)
	}
	if !fake.Saw("iptables", "-t", "nat", "-X", tproxy.ChainOut) {
		t.Fatalf("expected immediate teardown on Mihomo crash")
	}

	// Drift reconciler MUST NOT re-mount rules while in suspended_fail_open.
	fake.Reset()
	wd.ReconcileDrift(context.Background(), params)
	if fake.SawPrefix("iptables", "-t", "nat", "-N", tproxy.ChainOut) {
		t.Fatalf("ReconcileDrift must NOT re-apply rules while suspended_fail_open")
	}

	// Mihomo recovers -> auto re-mounts rules back to ACTIVE.
	wd.OnMihomoReady(context.Background(), params)
	if wd.Status().State != string(StateActive) {
		t.Fatalf("expected state=active after recovery, got %q", wd.Status().State)
	}
	if !fake.Saw("iptables", "-t", "nat", "-A", "OUTPUT", "-p", "tcp", "-j", tproxy.ChainOut) {
		t.Fatalf("expected rules re-mounted on recovery")
	}
}

func TestBootRestoreWaitsForMihomoReady(t *testing.T) {
	fake := execx.NewFakeRunner()
	fake.AllowLookPath("iptables", "/sbin/iptables")
	eng := tproxy.NewEngine(fake, filepath.Join(t.TempDir(), "sshd_config"))
	params := tproxy.ApplyParams{Engine: config.EngineRedirect, MihomoUID: 995, RedirPort: 7893, DNSPort: 1053}

	// Case 1: waitReady fails -> stay suspended_fail_open with zero rules mounted.
	wdFail := NewWatchdog(eng, 30*time.Second, nil)
	_ = wdFail.BootRestore(context.Background(), true, func(_ context.Context) error {
		return errors.New("mihomo not ready")
	}, params)
	if wdFail.Status().State != string(StateSuspendedFailOpen) {
		t.Fatalf("expected suspended_fail_open when boot waitReady fails, got %q", wdFail.Status().State)
	}
	if fake.SawPrefix("iptables", "-t", "nat", "-N", tproxy.ChainOut) {
		t.Fatalf("must not mount iptables when Mihomo unready on boot")
	}

	// Case 2: waitReady succeeds -> mount directly into ACTIVE without 30s countdown.
	fake.Reset()
	wdOK := NewWatchdog(eng, 30*time.Second, nil)
	if err := wdOK.BootRestore(context.Background(), true, func(_ context.Context) error { return nil }, params); err != nil {
		t.Fatalf("BootRestore failed: %v", err)
	}
	if wdOK.Status().State != string(StateActive) {
		t.Fatalf("expected active after BootRestore, got %q", wdOK.Status().State)
	}
	if !fake.Saw("iptables", "-t", "nat", "-A", "OUTPUT", "-p", "tcp", "-j", tproxy.ChainOut) {
		t.Fatalf("expected rules mounted on boot restore")
	}
}

func TestNoProxyMutationPropagatesToMihomoAndTProxy(t *testing.T) {
	root := t.TempDir()
	paths := config.PathsWithRoot(root)
	paths.SocketPath = newShortSocketPath(t)

	var reloadCount atomic.Int32
	mockMihomo := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/version":
			_ = json.NewEncoder(w).Encode(map[string]any{"version": "v1.19.0"})
		case r.URL.Path == "/configs" && r.Method == http.MethodPut:
			reloadCount.Add(1)
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusOK)
		}
	}))
	defer mockMihomo.Close()

	fake := execx.NewFakeRunner()
	fake.AllowLookPath("iptables", "/sbin/iptables")
	fake.AllowLookPath("systemctl", "/usr/bin/systemctl")
	fake.AllowLookPath("docker", "/usr/bin/docker")
	fake.StubPrefix(execx.FakeResponse{Result: execx.CmdResult{Stdout: "active\n"}}, "systemctl", "is-active", "docker")

	// Seed an active subscription.
	pm := profile.NewManager(paths, paths.ResolvConfFile, nil)
	subYAML := []byte("proxies:\n  - name: HK-1\n    type: ss\n    server: 1.2.3.4\n    port: 8388\n    cipher: aes-128-gcm\n    password: p\nproxy-groups:\n  - name: Proxy\n    type: select\n    proxies: [HK-1]\nrules:\n  - MATCH,Proxy\n")
	sub, err := pm.ImportFromBytes("main", subYAML)
	if err != nil {
		t.Fatalf("ImportFromBytes: %v", err)
	}
	st, _ := config.LoadState(paths.StateFile)
	st.ActiveSubID = sub.ID
	_ = config.SaveState(paths.StateFile, st)

	srv, err := NewServer(Deps{
		Paths:           paths,
		Runner:          fake,
		ShellMgr:        shell.NewManager(fake, shell.Options{ProfileProxyFile: paths.ProfileProxyFile, YumConfFile: paths.YumConfFile, BackupDir: paths.BackupsDir}),
		DockerMgr:       docker.NewManager(fake, docker.Options{DropInPath: paths.DockerDropInFile, DaemonJSONPath: paths.DockerDaemonJSON}),
		TProxyEng:       tproxy.NewEngine(fake, paths.SSHDConfigFile),
		ProfileMgr:      pm,
		MihomoAPI:       mihomo.NewAPIClient(mockMihomo.URL, "sec"),
		Secret:          "sec",
		OperatorMgr:     &fakeOpMgr{},
		PeerUIDOverride: func() int { return 0 },
		MihomoUID:       995,
		SkipMihomoBoot:  true,
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := srv.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer srv.Shutdown(context.Background())

	cli := ipc.NewClient(paths.SocketPath)
	// Activate tproxy first.
	if _, err := cli.TProxyEnable(ctx, ipc.TProxyEnableRequest{SkipConfirm: true}); err != nil {
		t.Fatalf("TProxyEnable: %v", err)
	}
	fake.Reset()

	// Add both a domain and a CIDR via docker no-proxy.
	if _, err := cli.DockerMutateNoProxy(ctx, ipc.NoProxyMutateRequest{Action: "add", Entry: "harbor.internal.com"}); err != nil {
		t.Fatalf("DockerMutateNoProxy domain: %v", err)
	}
	if _, err := cli.DockerMutateNoProxy(ctx, ipc.NoProxyMutateRequest{Action: "add", Entry: "10.20.0.0/16"}); err != nil {
		t.Fatalf("DockerMutateNoProxy cidr: %v", err)
	}

	runtimeBytes, err := os.ReadFile(paths.RuntimeConfig)
	if err != nil {
		t.Fatalf("read runtime config: %v", err)
	}
	if !strings.Contains(string(runtimeBytes), "DOMAIN,harbor.internal.com,DIRECT") {
		t.Fatalf("runtime Mihomo YAML missing propagated DOMAIN rule:\n%s", string(runtimeBytes))
	}
	if reloadCount.Load() == 0 {
		t.Fatalf("expected Mihomo ReloadConfig called after no_proxy mutation")
	}
	if !fake.Saw("iptables", "-t", "nat", "-A", tproxy.ChainOut, "-d", "10.20.0.0/16", "-j", "RETURN") {
		t.Fatalf("expected DCLASH_OUT re-applied with propagated 10.20.0.0/16 bypass, calls=%v", fake.Calls())
	}
}

func TestMihomoWSReverseProxyInjectsSecret(t *testing.T) {
	const secret = "ws-secret-999"
	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}

	mockMihomo := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+secret {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.URL.Path == "/traffic" {
			conn, err := upgrader.Upgrade(w, r, nil)
			if err != nil {
				return
			}
			defer conn.Close()
			_ = conn.WriteJSON(ipc.TrafficSample{Up: 1234, Down: 5678})
			time.Sleep(100 * time.Millisecond)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer mockMihomo.Close()

	paths := config.PathsWithRoot(t.TempDir())
	paths.SocketPath = newShortSocketPath(t)

	srv, err := NewServer(Deps{
		Paths:           paths,
		Runner:          execx.NewFakeRunner(),
		MihomoAPI:       mihomo.NewAPIClient(mockMihomo.URL, secret),
		Secret:          secret,
		OperatorMgr:     &fakeOpMgr{},
		PeerUIDOverride: func() int { return 1000 }, // Operator allowed to stream traffic WS
		SkipMihomoBoot:  true,
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := srv.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer srv.Shutdown(context.Background())

	cli := ipc.NewClient(paths.SocketPath)
	wsConn, err := cli.DialMihomoWS(ctx, "/traffic")
	if err != nil {
		t.Fatalf("DialMihomoWS failed: %v", err)
	}
	defer wsConn.Close()

	var sample ipc.TrafficSample
	if err := wsConn.ReadJSON(&sample); err != nil {
		t.Fatalf("ReadJSON from proxied WS failed: %v", err)
	}
	if sample.Up != 1234 || sample.Down != 5678 {
		t.Fatalf("unexpected proxied WS sample: %+v", sample)
	}
}

func TestWatchdogTransitionPreservesSubscriptionsAddedAfterStartup(t *testing.T) {
	// Finding #2: Subscriptions added AFTER NewServer() must NOT be wiped by watchdog onStateChange!
	root := t.TempDir()
	paths := config.PathsWithRoot(root)
	paths.SocketPath = newShortSocketPath(t)

	mockMihomo := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/version":
			_ = json.NewEncoder(w).Encode(map[string]any{"version": "v1.19.0"})
		default:
			w.WriteHeader(http.StatusNoContent)
		}
	}))
	defer mockMihomo.Close()

	fake := execx.NewFakeRunner()
	fake.AllowLookPath("iptables", "/sbin/iptables")

	srv, err := NewServer(Deps{
		Paths:           paths,
		Runner:          fake,
		ProfileMgr:      profile.NewManager(paths, paths.ResolvConfFile, nil),
		MihomoAPI:       mihomo.NewAPIClient(mockMihomo.URL, "sec"),
		Secret:          "sec",
		OperatorMgr:     &fakeOpMgr{},
		PeerUIDOverride: func() int { return 0 },
		MihomoUID:       995,
		SkipMihomoBoot:  true,
		DoctorProbes:    []doctor.ProbeTarget{},
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := srv.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer srv.Shutdown(context.Background())

	cli := ipc.NewClient(paths.SocketPath)
	subYAML := "proxies:\n  - name: HK-1\n    type: ss\n    server: 1.2.3.4\n    port: 8388\n    cipher: aes-128-gcm\n    password: p\nproxy-groups:\n  - name: Proxy\n    type: select\n    proxies: [HK-1]\nrules:\n  - MATCH,Proxy\n"
	meta, err := cli.ImportSub(ctx, ipc.SubImportRequest{Name: "after-boot", Content: subYAML, Activate: true})
	if err != nil {
		t.Fatalf("ImportSub after boot failed: %v", err)
	}

	// Trigger Watchdog state transition (enable + disable).
	if _, err := cli.TProxyEnable(ctx, ipc.TProxyEnableRequest{SkipConfirm: true}); err != nil {
		t.Fatalf("TProxyEnable: %v", err)
	}
	if _, err := cli.TProxyDisable(ctx); err != nil {
		t.Fatalf("TProxyDisable: %v", err)
	}

	subs, activeID, err := cli.ListSubs(ctx)
	if err != nil {
		t.Fatalf("ListSubs: %v", err)
	}
	if len(subs) != 1 || activeID != meta.ID {
		t.Fatalf("Watchdog wiped subscriptions added after startup! subs=%+v activeID=%q want=%q", subs, activeID, meta.ID)
	}
}

func TestTProxySwitchReRendersConfigAndChecksSetcapError(t *testing.T) {
	// Finding #3: Switching to tproxy must check EnsureCapabilities error and re-render tproxy-port!
	root := t.TempDir()
	paths := config.PathsWithRoot(root)
	paths.SocketPath = newShortSocketPath(t)

	// Fake mihomo binary installed in kernels dir.
	_ = os.MkdirAll(paths.KernelsDir, 0o755)
	fakeKernel := filepath.Join(paths.KernelsDir, "mihomo-v1.19.0")
	_ = os.WriteFile(fakeKernel, []byte("#!/bin/sh\necho v1.19.0\n"), 0o755)
	_ = os.Symlink(fakeKernel, filepath.Join(paths.KernelsDir, "current"))

	mockMihomo := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	defer mockMihomo.Close()

	// Without setcap installed, switching to tproxy engine MUST return an actionable error (not swallow it!).
	fakeNoSetcap := execx.NewFakeRunner()
	fakeNoSetcap.AllowLookPath("iptables", "/sbin/iptables")
	fakeNoSetcap.AllowLookPath("ip", "/sbin/ip")

	srv, err := NewServer(Deps{
		Paths:           paths,
		Runner:          fakeNoSetcap,
		ProfileMgr:      profile.NewManager(paths, paths.ResolvConfFile, nil),
		MihomoAPI:       mihomo.NewAPIClient(mockMihomo.URL, "sec"),
		Secret:          "sec",
		OperatorMgr:     &fakeOpMgr{},
		PeerUIDOverride: func() int { return 0 },
		MihomoUID:       995,
		SkipMihomoBoot:  true,
		DoctorProbes:    []doctor.ProbeTarget{},
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := srv.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer srv.Shutdown(context.Background())

	cli := ipc.NewClient(paths.SocketPath)
	subYAML := "proxies:\n  - name: HK-1\n    type: ss\n    server: 1.2.3.4\n    port: 8388\n    cipher: aes-128-gcm\n    password: p\nrules:\n  - MATCH,DIRECT\n"
	if _, err := cli.ImportSub(ctx, ipc.SubImportRequest{Name: "s1", Content: subYAML, Activate: true}); err != nil {
		t.Fatalf("ImportSub: %v", err)
	}

	if _, err := cli.TProxyEnable(ctx, ipc.TProxyEnableRequest{Engine: config.EngineTProxy, SkipConfirm: true}); err == nil {
		t.Fatalf("expected TProxyEnable(engine=tproxy) to fail when setcap is missing")
	}

	// Now allow setcap -> must succeed AND re-render runtime config with tproxy-port: 7894!
	fakeNoSetcap.AllowLookPath("setcap", "/sbin/setcap")
	if _, err := cli.TProxyEnable(ctx, ipc.TProxyEnableRequest{Engine: config.EngineTProxy, SkipConfirm: true}); err != nil {
		t.Fatalf("TProxyEnable(engine=tproxy) with setcap failed: %v", err)
	}
	raw, _ := os.ReadFile(paths.RuntimeConfig)
	if !strings.Contains(string(raw), "tproxy-port: 7894") {
		t.Fatalf("runtime config missing tproxy-port: 7894 after switching engine:\n%s", string(raw))
	}

	// Finding #10: Unknown no-proxy action rejected, and fake-ip no_proxy emits warning!
	if _, err := cli.DockerMutateNoProxy(ctx, ipc.NoProxyMutateRequest{Action: "bogus", Entry: "example.com"}); err == nil {
		t.Fatalf("expected error on unknown no-proxy action")
	}
	respWarn, err := cli.DockerMutateNoProxy(ctx, ipc.NoProxyMutateRequest{Action: "add", Entry: "198.18.1.0/24"})
	if err != nil {
		t.Fatalf("DockerMutateNoProxy 198.18.1.0/24 failed: %v", err)
	}
	if len(respWarn.Warnings) == 0 {
		t.Fatalf("expected fake-ip skip warning returned to caller, got none")
	}

	// Finding #16: /api/v1/logs/daemon must return merged daemon + mihomo supervisor logs!
	logs, err := cli.DaemonLogs(ctx)
	if err != nil {
		t.Fatalf("DaemonLogs: %v", err)
	}
	if len(logs) == 0 {
		t.Fatalf("expected non-empty daemon logs")
	}
}

func TestKernelCheckUpgradeAndRemoveOverIPC(t *testing.T) {
	root := t.TempDir()
	paths := config.PathsWithRoot(root)
	paths.SocketPath = newShortSocketPath(t)

	// Local mock release server serving v1.20.0 gzipped fake mihomo binary.
	fakeScript := []byte("#!/bin/sh\necho 'Mihomo Meta v1.20.0 linux amd64'\n")
	gzPath := filepath.Join(root, "v1.20.0.gz")
	{
		f, _ := os.Create(gzPath)
		gw := newTestGzipWriter(f)
		_, _ = gw.Write(fakeScript)
		_ = gw.Close()
		_ = f.Close()
	}
	gzBytes, _ := os.ReadFile(gzPath)

	relSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/repos/MetaCubeX/mihomo/releases/latest":
			_ = json.NewEncoder(w).Encode(map[string]any{"tag_name": "v1.20.0", "html_url": "https://example.com/v1.20.0"})
		case strings.Contains(r.URL.Path, "/releases/download/v1.20.0/"):
			_, _ = w.Write(gzBytes)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer relSrv.Close()

	km := mihomo.NewKernelManager(paths.KernelsDir, execx.NewRealRunner())
	km.SetEndpoints(relSrv.URL, relSrv.URL)

	// Seed v1.19.0 active kernel.
	_ = os.MkdirAll(paths.KernelsDir, 0o755)
	oldBin := filepath.Join(paths.KernelsDir, "mihomo-v1.19.0")
	_ = os.WriteFile(oldBin, []byte("#!/bin/sh\necho 'Mihomo Meta v1.19.0'\n"), 0o755)
	_ = km.Use("v1.19.0")

	var uid atomic.Int32
	uid.Store(1000) // Start as operator

	srv, err := NewServer(Deps{
		Paths:           paths,
		Runner:          execx.NewFakeRunner(),
		KernelMgr:       km,
		OperatorMgr:     &fakeOpMgr{},
		PeerUIDOverride: func() int { return int(uid.Load()) },
		SkipMihomoBoot:  true,
		DoctorProbes:    []doctor.ProbeTarget{},
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := srv.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer srv.Shutdown(context.Background())

	// Operator can run KernelCheck, but cannot run KernelUpgrade (403).
	opCli := ipc.NewClient(paths.SocketPath)
	chk, err := opCli.KernelCheck(ctx, "")
	if err != nil {
		t.Fatalf("operator KernelCheck failed: %v", err)
	}
	if chk.CurrentVersion != "v1.19.0" || chk.LatestVersion != "v1.20.0" || !chk.UpdateAvailable {
		t.Fatalf("unexpected KernelCheck: %+v", chk)
	}
	if _, err := opCli.KernelUpgrade(ctx, ipc.KernelUpgradeRequest{}); err == nil {
		t.Fatalf("expected 403 for operator KernelUpgrade")
	}

	// Admin upgrades v1.19.0 -> v1.20.0.
	uid.Store(0)
	admCli := ipc.NewClient(paths.SocketPath)
	up, err := admCli.KernelUpgrade(ctx, ipc.KernelUpgradeRequest{})
	if err != nil {
		t.Fatalf("admin KernelUpgrade failed: %v", err)
	}
	if !up.Upgraded || up.PreviousVersion != "v1.19.0" || up.CurrentVersion != "v1.20.0" {
		t.Fatalf("unexpected KernelUpgrade response: %+v", up)
	}

	// Second upgrade without Force reports already up to date.
	up2, err := admCli.KernelUpgrade(ctx, ipc.KernelUpgradeRequest{})
	if err != nil {
		t.Fatalf("second KernelUpgrade failed: %v", err)
	}
	if up2.Upgraded || up2.CurrentVersion != "v1.20.0" {
		t.Fatalf("expected Upgraded=false when already latest, got %+v", up2)
	}

	// Admin can remove inactive v1.19.0.
	if err := admCli.KernelRemove(ctx, "v1.19.0"); err != nil {
		t.Fatalf("KernelRemove v1.19.0 failed: %v", err)
	}
}

func newTestGzipWriter(w io.Writer) *gzip.Writer {
	return gzip.NewWriter(w)
}
