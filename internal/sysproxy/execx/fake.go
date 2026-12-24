package execx

import (
	"context"
	"fmt"
	"os/exec"
	"strings"
	"sync"
)

// FakeResponse defines a stubbed command result.
type FakeResponse struct {
	Result CmdResult
	Err    error
}

// FakeRunner records all executed commands and returns stubbed results.
type FakeRunner struct {
	mu        sync.Mutex
	calls     [][]string
	lookPaths map[string]string
	stubs     []fakeStub
	handler   func(ctx context.Context, name string, args ...string) (CmdResult, error, bool)
}

type fakeStub struct {
	prefix []string
	resp   FakeResponse
}

// NewFakeRunner constructs an empty test runner.
func NewFakeRunner() *FakeRunner {
	return &FakeRunner{
		lookPaths: make(map[string]string),
	}
}

// AllowLookPath registers a binary as available in PATH.
func (f *FakeRunner) AllowLookPath(name, resolved string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lookPaths[name] = resolved
}

// StubPrefix registers a stub response for any invocation matching the leading tokens.
func (f *FakeRunner) StubPrefix(resp FakeResponse, tokens ...string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.stubs = append(f.stubs, fakeStub{prefix: append([]string{}, tokens...), resp: resp})
}

// SetHandler sets an optional custom dispatcher evaluated before prefix stubs.
func (f *FakeRunner) SetHandler(fn func(ctx context.Context, name string, args ...string) (CmdResult, error, bool)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.handler = fn
}

func (f *FakeRunner) Run(ctx context.Context, name string, args ...string) (CmdResult, error) {
	f.mu.Lock()
	call := append([]string{name}, args...)
	f.calls = append(f.calls, call)
	h := f.handler
	stubs := append([]fakeStub(nil), f.stubs...)
	f.mu.Unlock()

	if h != nil {
		if res, err, ok := h(ctx, name, args...); ok {
			return res, err
		}
	}
	// Match most-specific (longest) prefix first.
	bestIdx := -1
	bestLen := -1
	for i, s := range stubs {
		if len(s.prefix) <= len(call) && len(s.prefix) > bestLen {
			match := true
			for j := range s.prefix {
				if call[j] != s.prefix[j] {
					match = false
					break
				}
			}
			if match {
				bestIdx = i
				bestLen = len(s.prefix)
			}
		}
	}
	if bestIdx >= 0 {
		return stubs[bestIdx].resp.Result, stubs[bestIdx].resp.Err
	}
	return CmdResult{}, nil
}

func (f *FakeRunner) LookPath(file string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if p, ok := f.lookPaths[file]; ok {
		return p, nil
	}
	return "", &exec.Error{Name: file, Err: exec.ErrNotFound}
}

// Calls returns a copy of all recorded command invocations.
func (f *FakeRunner) Calls() [][]string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([][]string, len(f.calls))
	for i, c := range f.calls {
		out[i] = append([]string(nil), c...)
	}
	return out
}

// Reset clears recorded invocations and stubs (keeping lookPaths).
func (f *FakeRunner) Reset() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = nil
}

// Saw reports whether an exact invocation was recorded.
func (f *FakeRunner) Saw(tokens ...string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, c := range f.calls {
		if len(c) == len(tokens) {
			ok := true
			for i := range tokens {
				if c[i] != tokens[i] {
					ok = false
					break
				}
			}
			if ok {
				return true
			}
		}
	}
	return false
}

// SawPrefix reports whether any recorded invocation begins with tokens.
func (f *FakeRunner) SawPrefix(tokens ...string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, c := range f.calls {
		if len(c) >= len(tokens) {
			ok := true
			for i := range tokens {
				if c[i] != tokens[i] {
					ok = false
					break
				}
			}
			if ok {
				return true
			}
		}
	}
	return false
}

// String formats recorded calls for test diagnostics.
func (f *FakeRunner) String() string {
	calls := f.Calls()
	lines := make([]string, 0, len(calls))
	for _, c := range calls {
		lines = append(lines, strings.Join(c, " "))
	}
	return fmt.Sprintf("[%s]", strings.Join(lines, "; "))
}
