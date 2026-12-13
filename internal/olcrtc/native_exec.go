package olcrtc

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"syscall"
	"time"
)

// nativeExecDriver owns only the executables it starts. It neither stops the
// existing Manager nor changes system services. Its root must be private.
type nativeExecDriver struct {
	engine string
	root   string
}

type nativeExecProcess struct {
	process *os.Process
	done    chan struct{}
}

func (d nativeExecDriver) Start(ctx context.Context, plan nativeRoomPlan) (nativeRoomProcess, error) {
	if runtime.GOOS != "linux" || !filepath.IsAbs(d.engine) || !filepath.IsAbs(d.root) {
		return nil, errors.New("native OlcRTC driver requires Linux and absolute paths")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(d.root, 0o700); err != nil {
		return nil, err
	}
	info, err := os.Lstat(d.root)
	if err != nil || !info.IsDir() || info.Mode().Perm()&0o077 != 0 {
		return nil, errors.New("native OlcRTC runtime directory must be private")
	}
	dir, err := os.MkdirTemp(d.root, "room-")
	if err != nil {
		return nil, err
	}
	configFile := filepath.Join(dir, "room.json")
	if err := os.WriteFile(configFile, plan.config, 0o600); err != nil {
		_ = os.RemoveAll(dir)
		return nil, err
	}
	// The operation context is intentionally not the lifetime of the child.
	// Only the supervisor can stop a successfully launched room.
	cmd := exec.CommandContext(context.WithoutCancel(ctx), d.engine, configFile)
	cmd.Dir = dir
	if err := cmd.Start(); err != nil {
		_ = os.RemoveAll(dir)
		return nil, err
	}
	process := &nativeExecProcess{process: cmd.Process, done: make(chan struct{})}
	go func() {
		_ = cmd.Wait()
		_ = os.RemoveAll(dir)
		close(process.done)
	}()
	timer := time.NewTimer(250 * time.Millisecond)
	defer timer.Stop()
	select {
	case <-process.done:
		return nil, errors.New("native OlcRTC process exited during startup")
	case <-ctx.Done():
		// The supervisor tracks this process and stops it during rollback.
		return process, ctx.Err()
	case <-timer.C:
		return process, nil
	}
}

func (p *nativeExecProcess) Running() bool {
	select {
	case <-p.done:
		return false
	default:
		return true
	}
}

func (p *nativeExecProcess) Stop(ctx context.Context) error {
	if !p.Running() {
		return nil
	}
	_ = p.process.Signal(syscall.SIGTERM)
	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
	select {
	case <-p.done:
		return nil
	case <-timer.C:
	case <-ctx.Done():
	}
	if err := p.process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
		return err
	}
	timer.Reset(3 * time.Second)
	select {
	case <-p.done:
		return nil
	case <-timer.C:
		return errors.New("native OlcRTC process did not exit after termination")
	}
}
