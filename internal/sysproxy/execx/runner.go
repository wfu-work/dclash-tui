package execx

import (
	"bytes"
	"context"
	"errors"
	"os/exec"
)

// CmdResult holds captured stdout, stderr, and exit code of a command.
type CmdResult struct {
	Stdout   string
	Stderr   string
	ExitCode int
}

// Runner abstracts external command execution for deterministic unit testing.
type Runner interface {
	Run(ctx context.Context, name string, args ...string) (CmdResult, error)
	LookPath(file string) (string, error)
}

// RealRunner executes real OS binaries via os/exec.
type RealRunner struct{}

// NewRealRunner returns a production command runner.
func NewRealRunner() *RealRunner { return &RealRunner{} }

func (r *RealRunner) Run(ctx context.Context, name string, args ...string) (CmdResult, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	var outBuf, errBuf bytes.Buffer
	cmd.Stdout = &outBuf
	cmd.Stderr = &errBuf
	err := cmd.Run()
	res := CmdResult{
		Stdout: outBuf.String(),
		Stderr: errBuf.String(),
	}
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			res.ExitCode = exitErr.ExitCode()
		} else {
			res.ExitCode = -1
		}
		return res, err
	}
	return res, nil
}

func (r *RealRunner) LookPath(file string) (string, error) {
	return exec.LookPath(file)
}
