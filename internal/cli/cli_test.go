package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"dclash-tui/pkg/ipc"
)

type mockDaemonState struct {
	mode          string
	dockerRestart atomic.Int32
	tproxyConfirm atomic.Int32
	tproxyDisable atomic.Int32
	forbidDocker  atomic.Bool
}

func startMockDaemon(t *testing.T) (string, *mockDaemonState) {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "dc-*")
	if err != nil {
		t.Fatalf("mkdirtemp: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	sock := filepath.Join(dir, "d.sock")

	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatalf("listen unix: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })

	st := &mockDaemonState{mode: "rule"}
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/status", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(ipc.StatusResponse{
			Role:          ipc.RoleAdmin,
			DaemonVersion: "v0.1.0",
			Mode:          st.mode,
			MihomoRunning: true,
			MihomoVersion: "v1.19.0",
			MixedPort:     7890,
			Env: ipc.EnvStatus{
				MixedPort: 7890,
				NoProxy:   []string{"localhost", "127.0.0.1", "harbor.internal.com"},
			},
		})
	})
	mux.HandleFunc("/api/v1/mode", func(w http.ResponseWriter, r *http.Request) {
		var req ipc.ModeRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		st.mode = req.Mode
		_ = json.NewEncoder(w).Encode(map[string]string{"mode": st.mode})
	})
	mux.HandleFunc("/api/v1/env", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(ipc.EnvStatus{
			Enabled:   true,
			MixedPort: 7890,
			NoProxy:   []string{"localhost", "127.0.0.1", "harbor.internal.com"},
		})
	})
	mux.HandleFunc("/api/v1/docker/toggle", func(w http.ResponseWriter, r *http.Request) {
		if st.forbidDocker.Load() {
			w.WriteHeader(http.StatusForbidden)
			_ = json.NewEncoder(w).Encode(ipc.APIError{
				StatusCode:   http.StatusForbidden,
				Code:         "forbidden",
				Message:      "该操作需要管理员权限",
				RequiredRole: ipc.RoleAdmin,
			})
			return
		}
		_ = json.NewEncoder(w).Encode(ipc.DockerToggleResponse{
			Status: ipc.DockerStatus{
				Installed:         true,
				ServiceActive:     true,
				Enabled:           true,
				DropInExists:      true,
				RestartRequired:   true,
				RunningContainers: 4,
			},
		})
	})
	mux.HandleFunc("/api/v1/docker/restart", func(w http.ResponseWriter, r *http.Request) {
		st.dockerRestart.Add(1)
		_ = json.NewEncoder(w).Encode(ipc.DockerStatus{
			Installed:         true,
			ServiceActive:     true,
			Enabled:           true,
			DropInExists:      true,
			EffectiveInDaemon: true,
			RestartRequired:   false,
			RunningContainers: 4,
		})
	})
	mux.HandleFunc("/api/v1/tproxy/enable", func(w http.ResponseWriter, r *http.Request) {
		var req ipc.TProxyEnableRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		state := "pending_confirm"
		if req.SkipConfirm {
			state = "active"
		}
		_ = json.NewEncoder(w).Encode(ipc.TProxyEnableResponse{
			Status: ipc.TProxyStatus{
				State:           state,
				Engine:          "redirect",
				TxnID:           "txn-123",
				RemainingSec:    30,
				ConfirmDeadline: time.Now().Add(30 * time.Second),
			},
		})
	})
	mux.HandleFunc("/api/v1/tproxy/confirm", func(w http.ResponseWriter, r *http.Request) {
		st.tproxyConfirm.Add(1)
		_ = json.NewEncoder(w).Encode(ipc.TProxyStatus{State: "active", Engine: "redirect"})
	})
	mux.HandleFunc("/api/v1/tproxy/disable", func(w http.ResponseWriter, r *http.Request) {
		st.tproxyDisable.Add(1)
		_ = json.NewEncoder(w).Encode(ipc.TProxyStatus{State: "off", Engine: "redirect"})
	})

	srv := &http.Server{Handler: mux}
	go srv.Serve(ln)
	t.Cleanup(func() { _ = srv.Shutdown(context.Background()) })
	return sock, st
}

func runCLI(t *testing.T, sock string, stdin string, args ...string) (string, string, error) {
	t.Helper()
	cmd := NewRootCmd(nil)
	var outBuf, errBuf bytes.Buffer
	cmd.SetOut(&outBuf)
	cmd.SetErr(&errBuf)
	if stdin != "" {
		cmd.SetIn(strings.NewReader(stdin))
	}
	fullArgs := append([]string{"--socket", sock}, args...)
	cmd.SetArgs(fullArgs)
	err := cmd.Execute()
	return outBuf.String(), errBuf.String(), err
}

func TestCLIStatusAndModeOverUDS(t *testing.T) {
	sock, st := startMockDaemon(t)

	out, _, err := runCLI(t, sock, "", "status", "--json")
	if err != nil {
		t.Fatalf("status --json failed: %v", err)
	}
	var parsed ipc.StatusResponse
	if err := json.Unmarshal([]byte(out), &parsed); err != nil {
		t.Fatalf("invalid JSON from status --json: %v\nout=%s", err, out)
	}
	if parsed.Mode != "rule" || parsed.MixedPort != 7890 {
		t.Fatalf("unexpected status JSON: %+v", parsed)
	}

	if _, _, err := runCLI(t, sock, "", "mode", "global"); err != nil {
		t.Fatalf("mode global failed: %v", err)
	}
	if st.mode != "global" {
		t.Fatalf("daemon mode = %q, want global", st.mode)
	}
}

func TestCLIEnvShellOnSafeQuoting(t *testing.T) {
	sock, _ := startMockDaemon(t)
	out, _, err := runCLI(t, sock, "", "env", "shell-on")
	if err != nil {
		t.Fatalf("env shell-on failed: %v", err)
	}
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		if !strings.HasPrefix(line, "export ") {
			t.Fatalf("stray non-export output on stdout: %q", line)
		}
	}
	if !strings.Contains(out, "export http_proxy='http://127.0.0.1:7890'") ||
		!strings.Contains(out, "export no_proxy='localhost,127.0.0.1,harbor.internal.com'") {
		t.Fatalf("unexpected shell-on output:\n%s", out)
	}
}

func TestCLIDockerOnDoesNotAutoRestartUnlessFlagged(t *testing.T) {
	sock, st := startMockDaemon(t)

	out, _, err := runCLI(t, sock, "", "docker", "on")
	if err != nil {
		t.Fatalf("docker on failed: %v", err)
	}
	if st.dockerRestart.Load() != 0 {
		t.Fatalf("docker on must NOT restart dockerd without --restart")
	}
	if !strings.Contains(out, "dclash docker restart") || !strings.Contains(out, "4") {
		t.Fatalf("expected restart reminder and running container count 4 in output:\n%s", out)
	}

	if _, _, err := runCLI(t, sock, "", "docker", "on", "--restart"); err != nil {
		t.Fatalf("docker on --restart failed: %v", err)
	}
	if st.dockerRestart.Load() != 1 {
		t.Fatalf("expected DockerRestart called once with --restart, got %d", st.dockerRestart.Load())
	}
}

func TestCLITProxyOnInteractiveConfirmAndNoConfirm(t *testing.T) {
	sock, st := startMockDaemon(t)

	// Confirm with y\n
	if _, _, err := runCLI(t, sock, "y\n", "tproxy", "on"); err != nil {
		t.Fatalf("tproxy on confirm y failed: %v", err)
	}
	if st.tproxyConfirm.Load() != 1 {
		t.Fatalf("expected TProxyConfirm called once, got %d", st.tproxyConfirm.Load())
	}

	// Cancel with n\n -> immediate disable/rollback
	if _, _, err := runCLI(t, sock, "n\n", "tproxy", "on"); err != nil {
		t.Fatalf("tproxy on cancel n failed: %v", err)
	}
	if st.tproxyDisable.Load() != 1 {
		t.Fatalf("expected TProxyDisable called on n, got %d", st.tproxyDisable.Load())
	}

	// --no-confirm skips prompt
	if _, _, err := runCLI(t, sock, "", "tproxy", "on", "--no-confirm"); err != nil {
		t.Fatalf("tproxy on --no-confirm failed: %v", err)
	}
}

func TestCLIForbiddenShowsSudoHint(t *testing.T) {
	sock, st := startMockDaemon(t)
	st.forbidDocker.Store(true)

	_, _, err := runCLI(t, sock, "", "docker", "on")
	if err == nil {
		t.Fatalf("expected error on 403 forbidden")
	}
	if !strings.Contains(err.Error(), "sudo dclash") {
		t.Fatalf("expected sudo dclash hint in error, got: %v", err)
	}
}

func TestCLIKernelCheckUpgradeAndRemove(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "dc-*")
	if err != nil {
		t.Fatalf("mkdirtemp: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	sock := filepath.Join(dir, "d.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })

	var upgraded, removed atomic.Int32
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/kernel/check", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(ipc.KernelCheckResponse{
			CurrentVersion:  "v1.19.0",
			LatestVersion:   "v1.20.0",
			UpdateAvailable: true,
		})
	})
	mux.HandleFunc("/api/v1/kernel/upgrade", func(w http.ResponseWriter, r *http.Request) {
		upgraded.Add(1)
		_ = json.NewEncoder(w).Encode(ipc.KernelUpgradeResponse{
			PreviousVersion: "v1.19.0",
			CurrentVersion:  "v1.20.0",
			Upgraded:        true,
			GeoDataUpdated:  true,
		})
	})
	mux.HandleFunc("/api/v1/kernel/", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodDelete {
			removed.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]string{"removed": "v1.19.0"})
			return
		}
		w.WriteHeader(http.StatusNotFound)
	})
	srv := &http.Server{Handler: mux}
	go srv.Serve(ln)
	t.Cleanup(func() { _ = srv.Shutdown(context.Background()) })

	out, _, err := runCLI(t, sock, "", "kernel", "check")
	if err != nil {
		t.Fatalf("kernel check failed: %v", err)
	}
	if !strings.Contains(out, "v1.19.0") || !strings.Contains(out, "v1.20.0") {
		t.Fatalf("unexpected kernel check output:\n%s", out)
	}

	out2, _, err := runCLI(t, sock, "", "kernel", "upgrade", "--with-geodata")
	if err != nil {
		t.Fatalf("kernel upgrade failed: %v", err)
	}
	if upgraded.Load() != 1 || !strings.Contains(out2, "v1.20.0") {
		t.Fatalf("unexpected kernel upgrade output: upgraded=%d out=%s", upgraded.Load(), out2)
	}

	if _, _, err := runCLI(t, sock, "", "kernel", "rm", "v1.19.0"); err != nil {
		t.Fatalf("kernel rm failed: %v", err)
	}
	if removed.Load() != 1 {
		t.Fatalf("expected DELETE /api/v1/kernel/v1.19.0 called once")
	}
}
