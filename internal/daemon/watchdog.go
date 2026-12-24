package daemon

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"sync"
	"time"

	"dclash-tui/internal/config"
	"dclash-tui/internal/sysproxy/tproxy"
	"dclash-tui/pkg/ipc"
)

// TProxyState represents the transparent proxy lifecycle state.
type TProxyState string

const (
	StateOff               TProxyState = "off"
	StatePendingConfirm    TProxyState = "pending_confirm"
	StateActive            TProxyState = "active"
	StateSuspendedFailOpen TProxyState = "suspended_fail_open"
)

// Watchdog manages the transparent proxy state machine:
//   OFF -> PENDING_CONFIRM (30s Dead Man's Switch) -> ACTIVE <-> SUSPENDED_FAIL_OPEN
type Watchdog struct {
	mu            sync.Mutex
	engine        *tproxy.Engine
	timeout       time.Duration
	onStateChange func(state TProxyState, persistedEnabled bool, detail string)

	state            TProxyState
	persistedEnabled bool
	activeEngine     string
	txnID            string
	deadline         time.Time
	gen              uint64
	timer            *time.Timer
	lastParams       tproxy.ApplyParams
	lastWarnings     []string
	lastError        string
}

// NewWatchdog creates a transparent proxy watchdog & fail-open controller.
func NewWatchdog(engine *tproxy.Engine, timeout time.Duration, onStateChange func(TProxyState, bool, string)) *Watchdog {
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	return &Watchdog{
		engine:        engine,
		timeout:       timeout,
		onStateChange: onStateChange,
		state:         StateOff,
		activeEngine:  config.EngineRedirect,
	}
}

// Status returns a thread-safe snapshot of the watchdog state.
func (w *Watchdog) Status() ipc.TProxyStatus {
	w.mu.Lock()
	defer w.mu.Unlock()
	rem := 0
	if w.state == StatePendingConfirm && !w.deadline.IsZero() {
		d := time.Until(w.deadline)
		if d > 0 {
			rem = int(d.Seconds()) + 1
		}
	}
	return ipc.TProxyStatus{
		State:             string(w.state),
		PersistedEnabled:  w.persistedEnabled,
		Engine:            w.activeEngine,
		TxnID:             w.txnID,
		ConfirmDeadline:   w.deadline,
		RemainingSec:      rem,
		SSHPorts:          append([]int(nil), w.lastParams.SSHPorts...),
		BypassOutboundSSH: w.lastParams.BypassOutboundSSH,
		BypassCIDRs:       append([]string(nil), w.lastParams.BypassCIDRs...),
		Warnings:          append([]string(nil), w.lastWarnings...),
		LastError:         w.lastError,
	}
}

// Enable installs transparent proxy rules and either locks ACTIVE (skipConfirm)
// or enters PENDING_CONFIRM with an automatic rollback timer.
func (w *Watchdog) Enable(ctx context.Context, params tproxy.ApplyParams, skipConfirm bool) (ipc.TProxyEnableResponse, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	if params.Engine == "" {
		params.Engine = config.EngineRedirect
	}
	if len(params.SSHPorts) == 0 && w.engine != nil {
		params.SSHPorts = w.engine.DetectedSSHPorts(nil)
	}

	w.stopTimerLocked()

	rep, err := w.engine.Apply(ctx, params)
	if err != nil {
		w.lastError = err.Error()
		w.state = StateOff
		return ipc.TProxyEnableResponse{Status: w.statusLocked()}, err
	}

	w.lastParams = params
	w.activeEngine = params.Engine
	w.lastWarnings = rep.Warnings
	w.lastError = ""
	w.gen++
	myGen := w.gen

	if skipConfirm {
		w.state = StateActive
		w.persistedEnabled = true
		w.txnID = ""
		w.deadline = time.Time{}
		w.notifyLocked("transparent proxy enabled (skip-confirm)")
		return ipc.TProxyEnableResponse{Status: w.statusLocked(), Warnings: rep.Warnings}, nil
	}

	txn := newTxnID()
	w.state = StatePendingConfirm
	w.txnID = txn
	w.deadline = time.Now().UTC().Add(w.timeout)
	w.timer = time.AfterFunc(w.timeout, func() {
		w.handleTimeout(myGen, txn)
	})
	w.notifyLocked("transparent proxy pending confirmation")
	return ipc.TProxyEnableResponse{Status: w.statusLocked(), Warnings: rep.Warnings}, nil
}

// Confirm locks a pending transparent proxy transaction into ACTIVE state.
func (w *Watchdog) Confirm(txnID string) error {
	w.mu.Lock()
	defer w.mu.Unlock()

	if w.state != StatePendingConfirm {
		return fmt.Errorf("no pending transparent proxy transaction (current state: %s)", w.state)
	}
	if txnID != "" && txnID != w.txnID {
		return fmt.Errorf("transaction ID mismatch: got %q, want %q", txnID, w.txnID)
	}
	w.stopTimerLocked()
	w.state = StateActive
	w.persistedEnabled = true
	w.txnID = ""
	w.deadline = time.Time{}
	w.lastError = ""
	w.notifyLocked("transparent proxy confirmed and locked active")
	return nil
}

// Disable tears down transparent proxy rules and persists OFF.
func (w *Watchdog) Disable(ctx context.Context) error {
	w.mu.Lock()
	defer w.mu.Unlock()

	w.stopTimerLocked()
	w.gen++
	if w.engine != nil {
		_ = w.engine.Teardown(ctx)
	}
	w.state = StateOff
	w.persistedEnabled = false
	w.txnID = ""
	w.deadline = time.Time{}
	w.lastError = ""
	w.notifyLocked("transparent proxy disabled")
	return nil
}

// OnMihomoCrash implements Fail-Open: immediately tears down rules so host traffic never blackholes.
func (w *Watchdog) OnMihomoCrash(ctx context.Context) {
	w.mu.Lock()
	defer w.mu.Unlock()

	if w.state != StateActive && w.state != StatePendingConfirm {
		return
	}
	w.stopTimerLocked()
	w.gen++
	if w.engine != nil {
		_ = w.engine.Teardown(ctx)
	}
	if w.state == StatePendingConfirm {
		w.state = StateOff
		w.txnID = ""
		w.deadline = time.Time{}
		w.lastError = "mihomo crashed during confirmation; rolled back"
		w.notifyLocked(w.lastError)
		return
	}
	w.state = StateSuspendedFailOpen
	w.lastError = "mihomo crashed; fail-open activated (rules cleared until recovery)"
	w.notifyLocked(w.lastError)
}

// OnMihomoReady automatically re-mounts rules when recovering from SUSPENDED_FAIL_OPEN.
func (w *Watchdog) OnMihomoReady(ctx context.Context, params tproxy.ApplyParams) {
	w.mu.Lock()
	defer w.mu.Unlock()

	if w.state != StateSuspendedFailOpen {
		return
	}
	if params.Engine == "" {
		params = w.lastParams
	}
	rep, err := w.engine.Apply(ctx, params)
	if err != nil {
		w.lastError = "fail-open recovery apply failed: " + err.Error()
		w.notifyLocked(w.lastError)
		return
	}
	w.lastParams = params
	w.activeEngine = params.Engine
	w.lastWarnings = rep.Warnings
	w.lastError = ""
	w.state = StateActive
	w.notifyLocked("mihomo recovered; transparent proxy automatically restored")
}

// ReconcileDrift checks for external iptables wipes (e.g. firewall-cmd --reload) when ACTIVE.
// Deliberately NO-OP when suspended_fail_open, pending_confirm, or off.
func (w *Watchdog) ReconcileDrift(ctx context.Context, params tproxy.ApplyParams) {
	w.mu.Lock()
	defer w.mu.Unlock()

	if w.state != StateActive || w.engine == nil {
		return
	}
	if ok, _ := w.engine.CheckIntegrity(ctx, w.activeEngine); ok {
		return
	}
	if params.Engine == "" {
		params = w.lastParams
	}
	if _, err := w.engine.Apply(ctx, params); err != nil {
		w.lastError = "drift reconcile failed: " + err.Error()
		w.notifyLocked(w.lastError)
		return
	}
	w.lastParams = params
	w.notifyLocked("detected iptables drift (e.g. firewalld reload); re-applied DCLASH_* chains")
}

// ReapplyIfActive re-materializes rules (e.g. after a no_proxy CIDR update) without re-triggering countdown.
func (w *Watchdog) ReapplyIfActive(ctx context.Context, params tproxy.ApplyParams) error {
	w.mu.Lock()
	defer w.mu.Unlock()

	if w.state != StateActive || w.engine == nil {
		return nil
	}
	rep, err := w.engine.Apply(ctx, params)
	if err != nil {
		return err
	}
	w.lastParams = params
	w.activeEngine = params.Engine
	w.lastWarnings = rep.Warnings
	return nil
}

// BootRestore restores a previously confirmed transparent proxy on daemon startup
// once Mihomo passes readiness checks (bypassing interactive countdown).
// If Mihomo fails readiness, stays safely in SUSPENDED_FAIL_OPEN with zero rules mounted.
func (w *Watchdog) BootRestore(ctx context.Context, persistedEnabled bool, waitReady func(context.Context) error, params tproxy.ApplyParams) error {
	if !persistedEnabled {
		return nil
	}
	w.mu.Lock()
	w.persistedEnabled = true
	w.lastParams = params
	if params.Engine != "" {
		w.activeEngine = params.Engine
	}
	w.mu.Unlock()

	if waitReady != nil {
		if err := waitReady(ctx); err != nil {
			w.mu.Lock()
			w.state = StateSuspendedFailOpen
			w.lastError = fmt.Sprintf("boot restore waiting for mihomo readiness: %v", err)
			w.notifyLocked(w.lastError)
			w.mu.Unlock()
			return err
		}
	}

	w.mu.Lock()
	defer w.mu.Unlock()
	rep, err := w.engine.Apply(ctx, params)
	if err != nil {
		w.state = StateSuspendedFailOpen
		w.lastError = "boot restore apply failed: " + err.Error()
		w.notifyLocked(w.lastError)
		return err
	}
	w.lastParams = params
	w.activeEngine = params.Engine
	w.lastWarnings = rep.Warnings
	w.lastError = ""
	w.state = StateActive
	w.notifyLocked("transparent proxy auto-restored on daemon boot")
	return nil
}

func (w *Watchdog) handleTimeout(expectedGen uint64, txnID string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.gen != expectedGen || w.state != StatePendingConfirm || w.txnID != txnID {
		return
	}
	if w.engine != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		_ = w.engine.Teardown(ctx)
		cancel()
	}
	w.state = StateOff
	w.txnID = ""
	w.deadline = time.Time{}
	w.lastError = "confirmation timed out; automatically rolled back transparent proxy rules"
	w.notifyLocked(w.lastError)
}

func (w *Watchdog) stopTimerLocked() {
	if w.timer != nil {
		w.timer.Stop()
		w.timer = nil
	}
}

func (w *Watchdog) statusLocked() ipc.TProxyStatus {
	rem := 0
	if w.state == StatePendingConfirm && !w.deadline.IsZero() {
		if d := time.Until(w.deadline); d > 0 {
			rem = int(d.Seconds()) + 1
		}
	}
	return ipc.TProxyStatus{
		State:             string(w.state),
		PersistedEnabled:  w.persistedEnabled,
		Engine:            w.activeEngine,
		TxnID:             w.txnID,
		ConfirmDeadline:   w.deadline,
		RemainingSec:      rem,
		SSHPorts:          append([]int(nil), w.lastParams.SSHPorts...),
		BypassOutboundSSH: w.lastParams.BypassOutboundSSH,
		BypassCIDRs:       append([]string(nil), w.lastParams.BypassCIDRs...),
		Warnings:          append([]string(nil), w.lastWarnings...),
		LastError:         w.lastError,
	}
}

func (w *Watchdog) notifyLocked(detail string) {
	if w.onStateChange != nil {
		w.onStateChange(w.state, w.persistedEnabled, detail)
	}
}

func newTxnID() string {
	var b [6]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}
