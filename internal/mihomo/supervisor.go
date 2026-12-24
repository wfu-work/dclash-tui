package mihomo

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"time"

	"dclash-tui/pkg/ipc"
)

const maxLogRingSize = 500

// SupervisorOptions configures Mihomo process supervision.
type SupervisorOptions struct {
	MihomoDir      string
	RunAsUser      string // e.g. "dclash"
	KernelPathFn   func() (string, error)
	APIClient      *APIClient
	RestartBackoff time.Duration
	OnCrash        func(err error)
	OnReady        func()
}

// SupervisorStatus summarizes Mihomo runtime health.
type SupervisorStatus struct {
	Standby   bool
	Running   bool
	PID       int
	UID       int
	Version   string
	LastError string
}

// Supervisor manages the external mihomo binary lifecycle, crash recovery, and log ring buffer.
type Supervisor struct {
	opts SupervisorOptions

	mu          sync.Mutex
	cmd         *exec.Cmd
	cancelLoop  context.CancelFunc
	loopDone    chan struct{}
	configPath  string
	status      SupervisorStatus
	logs        []ipc.LogEntry
	stopping    bool
}

// NewSupervisor constructs a Mihomo process supervisor.
func NewSupervisor(opts SupervisorOptions) *Supervisor {
	if opts.RestartBackoff <= 0 {
		opts.RestartBackoff = 2 * time.Second
	}
	return &Supervisor{opts: opts}
}

// Status returns a snapshot of current Mihomo state.
func (s *Supervisor) Status() SupervisorStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.status
}

// RecentLogs returns a copy of captured Mihomo stdout/stderr lines.
func (s *Supervisor) RecentLogs() []ipc.LogEntry {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]ipc.LogEntry, len(s.logs))
	copy(out, s.logs)
	return out
}

func (s *Supervisor) appendLog(level, msg string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.logs = append(s.logs, ipc.LogEntry{
		Time:    time.Now().UTC(),
		Source:  "mihomo",
		Level:   level,
		Message: msg,
	})
	if len(s.logs) > maxLogRingSize {
		s.logs = s.logs[len(s.logs)-maxLogRingSize:]
	}
}

// ValidateConfig executes `mihomo -t -d <MihomoDir> -f <candidatePath>`.
func (s *Supervisor) ValidateConfig(ctx context.Context, candidatePath string) error {
	if s.opts.KernelPathFn == nil {
		return errors.New("kernel path resolver not configured")
	}
	binPath, err := s.opts.KernelPathFn()
	if err != nil {
		return fmt.Errorf("no mihomo kernel installed: %w", err)
	}
	cmd := exec.CommandContext(ctx, binPath, "-t", "-d", s.opts.MihomoDir, "-f", candidatePath)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("mihomo -t failed: %w (%s)", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// Start launches supervised execution of Mihomo, entering STANDBY cleanly if kernel or config is absent.
func (s *Supervisor) Start(_ context.Context, configPath string) error {
	s.mu.Lock()
	if s.cancelLoop != nil {
		s.mu.Unlock()
		return nil
	}
	s.configPath = configPath
	s.stopping = false

	binPath := ""
	var binErr error
	if s.opts.KernelPathFn != nil {
		binPath, binErr = s.opts.KernelPathFn()
	} else {
		binErr = os.ErrNotExist
	}
	if binErr != nil || binPath == "" {
		s.status = SupervisorStatus{Standby: true, Running: false, LastError: "mihomo kernel not installed (standby)"}
		s.mu.Unlock()
		return nil
	}
	if _, err := os.Stat(configPath); err != nil {
		s.status = SupervisorStatus{Standby: true, Running: false, LastError: "no active subscription config (standby)"}
		s.mu.Unlock()
		return nil
	}

	loopCtx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	s.cancelLoop = cancel
	s.loopDone = done
	s.status.Standby = false
	s.status.LastError = ""
	s.mu.Unlock()

	go s.superviseLoop(loopCtx, done, configPath)
	return nil
}

// Stop cleanly shuts down the supervision loop and terminates Mihomo.
func (s *Supervisor) Stop(ctx context.Context) error {
	s.mu.Lock()
	s.stopping = true
	cancel := s.cancelLoop
	done := s.loopDone
	cmd := s.cmd
	s.cancelLoop = nil
	s.loopDone = nil
	s.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	if cmd != nil && cmd.Process != nil {
		_ = cmd.Process.Signal(syscall.SIGTERM)
	}
	if done != nil {
		killLive := func() {
			s.mu.Lock()
			live := s.cmd
			s.mu.Unlock()
			if live != nil && live.Process != nil {
				_ = live.Process.Kill()
			}
		}
		select {
		case <-done:
		case <-ctx.Done():
			killLive()
			select {
			case <-done:
			case <-time.After(1 * time.Second):
			}
		case <-time.After(5 * time.Second):
			killLive()
			<-done
		}
	}
	s.mu.Lock()
	s.status.Running = false
	s.status.PID = 0
	s.mu.Unlock()
	return nil
}

// Restart stops any running Mihomo instance and starts fresh with configPath.
func (s *Supervisor) Restart(ctx context.Context, configPath string) error {
	if err := s.Stop(ctx); err != nil {
		return err
	}
	return s.Start(ctx, configPath)
}

// WaitReady polls the Mihomo controller `/version` endpoint until ready or timeout.
func (s *Supervisor) WaitReady(ctx context.Context, timeout time.Duration) error {
	if s.opts.APIClient == nil {
		return errors.New("mihomo API client not configured")
	}
	deadline := time.Now().Add(timeout)
	for {
		ver, err := s.opts.APIClient.Version(ctx)
		if err == nil && ver != "" {
			s.mu.Lock()
			s.status.Version = ver
			s.mu.Unlock()
			return nil
		}
		if time.Now().After(deadline) {
			if err != nil {
				return fmt.Errorf("mihomo readiness timeout: %w", err)
			}
			return errors.New("mihomo readiness timeout")
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
}

func (s *Supervisor) superviseLoop(ctx context.Context, done chan struct{}, configPath string) {
	defer close(done)
	backoff := s.opts.RestartBackoff
	maxBackoff := 30 * time.Second

	for {
		if ctx.Err() != nil {
			return
		}
		binPath, err := s.opts.KernelPathFn()
		if err != nil {
			s.mu.Lock()
			s.status.Standby = true
			s.status.Running = false
			s.status.LastError = err.Error()
			s.mu.Unlock()
			return
		}

		cmd := exec.Command(binPath, "-d", s.opts.MihomoDir, "-f", configPath)
		uid, credErr := configureProcessCredential(cmd, s.opts.RunAsUser)
		if credErr != nil {
			s.appendLog("error", credErr.Error())
			s.mu.Lock()
			s.status.Running = false
			s.status.LastError = credErr.Error()
			s.mu.Unlock()
			return
		}
		stdout, _ := cmd.StdoutPipe()
		stderr, _ := cmd.StderrPipe()

		if err := cmd.Start(); err != nil {
			s.appendLog("error", "failed to start mihomo: "+err.Error())
			s.mu.Lock()
			s.status.Running = false
			s.status.LastError = err.Error()
			s.mu.Unlock()
			if s.opts.OnCrash != nil {
				s.opts.OnCrash(err)
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(backoff):
			}
			backoff = min(backoff*2, maxBackoff)
			continue
		}

		startedAt := time.Now()
		s.mu.Lock()
		if s.stopping || ctx.Err() != nil {
			s.mu.Unlock()
			if cmd.Process != nil {
				_ = cmd.Process.Kill()
			}
			_ = cmd.Wait()
			return
		}
		s.cmd = cmd
		s.status.Standby = false
		s.status.Running = true
		s.status.PID = cmd.Process.Pid
		s.status.UID = uid
		s.status.LastError = ""
		s.mu.Unlock()

		var logWG sync.WaitGroup
		logWG.Add(2)
		go func() { defer logWG.Done(); s.drainPipe(stdout, "info") }()
		go func() { defer logWG.Done(); s.drainPipe(stderr, "warn") }()

		// Probe readiness asynchronously while process is alive.
		probeCtx, cancelProbe := context.WithCancel(ctx)
		go func() {
			if s.opts.APIClient != nil {
				if err := s.WaitReady(probeCtx, 10*time.Second); err == nil {
					if s.opts.OnReady != nil {
						s.opts.OnReady()
					}
				}
			}
		}()

		waitErr := cmd.Wait()
		cancelProbe()
		logWG.Wait()

		s.mu.Lock()
		stopping := s.stopping || ctx.Err() != nil
		s.cmd = nil
		s.status.Running = false
		s.status.PID = 0
		if !stopping && waitErr != nil {
			s.status.LastError = waitErr.Error()
		}
		s.mu.Unlock()

		if stopping {
			return
		}

		s.appendLog("error", fmt.Sprintf("mihomo exited unexpectedly: %v", waitErr))
		if s.opts.OnCrash != nil {
			s.opts.OnCrash(waitErr)
		}

		// Reset backoff if it stayed healthy > 15s.
		if time.Since(startedAt) > 15*time.Second {
			backoff = s.opts.RestartBackoff
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		backoff = min(backoff*2, maxBackoff)
	}
}

func (s *Supervisor) drainPipe(r io.Reader, defaultLevel string) {
	if r == nil {
		return
	}
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), 512*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		lvl := defaultLevel
		lower := strings.ToLower(line)
		switch {
		case strings.Contains(lower, "level=error") || strings.Contains(lower, "error:"):
			lvl = "error"
		case strings.Contains(lower, "level=warning") || strings.Contains(lower, "level=warn"):
			lvl = "warn"
		case strings.Contains(lower, "level=debug"):
			lvl = "debug"
		}
		s.appendLog(lvl, line)
	}
}
