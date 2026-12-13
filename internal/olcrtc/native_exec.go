package olcrtc

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"
)

type nativeExecDriver struct {
	engine string
	root   string
}

type nativeExecProcess struct {
	process    *os.Process
	done       chan struct{}
	generation string
	port       int
}

func (p *nativeExecProcess) measurementIdentity() (string, int) {
	return p.generation, p.port
}

func (p *nativeExecProcess) ownsStatsListener() bool {
	return p != nil && p.process != nil && p.Running() &&
		nativeProcessOwnsLoopbackListener(p.process.Pid, p.port)
}

func allocateNativeStatsPort(ctx context.Context) (int, error) {
	listener, err := (&net.ListenConfig{}).Listen(ctx, "tcp4", "127.0.0.1:0")
	if err != nil {
		return 0, errors.New("cannot allocate OlcRTC loopback statistics port")
	}
	port := listener.Addr().(*net.TCPAddr).Port
	if err := listener.Close(); err != nil {
		return 0, errors.New("cannot release OlcRTC statistics port")
	}
	return port, nil
}

func withNativeStatsListen(config []byte, port int) ([]byte, error) {
	if port < 1 || port > 65535 {
		return nil, errors.New("invalid OlcRTC statistics port")
	}
	if err := validateRoomDocumentKeys(config); err != nil {
		return nil, errors.New("invalid native OlcRTC room configuration")
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(config, &fields); err != nil || fields == nil {
		return nil, errors.New("native OlcRTC room configuration must be an object")
	}
	for key := range fields {
		if strings.EqualFold(key, "stats") {
			return nil, errors.New("native OlcRTC statistics listener is already configured")
		}
	}
	stats, err := json.Marshal(struct {
		Listen string `json:"listen"`
	}{Listen: net.JoinHostPort("127.0.0.1", strconv.Itoa(port))})
	if err != nil {
		return nil, err
	}
	fields["stats"] = stats
	updated, err := json.MarshalIndent(fields, "", "  ")
	if err != nil {
		return nil, errors.New("cannot encode native OlcRTC configuration")
	}
	return updated, nil
}

func nativeRoomKeyFromConfig(config []byte) (string, error) {
	var room struct {
		Crypto struct {
			Key string `json:"key"`
		} `json:"crypto"`
	}
	if err := json.Unmarshal(config, &room); err != nil {
		return "", errors.New("invalid native OlcRTC room configuration")
	}
	if _, err := nativeStatsKeyID(room.Crypto.Key); err != nil {
		return "", errors.New("native OlcRTC room configuration has no valid statistics key")
	}
	return room.Crypto.Key, nil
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
	roomKey, err := nativeRoomKeyFromConfig(plan.config)
	if err != nil {
		return nil, err
	}
	port, err := allocateNativeStatsPort(ctx)
	if err != nil {
		return nil, err
	}
	generation, err := randomHex(16)
	if err != nil {
		return nil, errors.New("cannot create OlcRTC process generation")
	}
	config, err := withNativeStatsListen(plan.config, port)
	if err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp(d.root, "room-")
	if err != nil {
		return nil, err
	}
	configFile := filepath.Join(dir, "room.json")
	if err := os.WriteFile(configFile, config, 0o600); err != nil {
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
	process := &nativeExecProcess{
		process: cmd.Process, done: make(chan struct{}),
		generation: generation, port: port,
	}
	go func() {
		_ = cmd.Wait()
		_ = os.RemoveAll(dir)
		close(process.done)
	}()
	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	for {
		if !process.Running() {
			return nil, errors.New("native OlcRTC process exited during startup")
		}
		if process.ownsStatsListener() {
			probeCtx, cancel := context.WithTimeout(ctx, 250*time.Millisecond)
			_, probeErr := pollNativeEngineStats(probeCtx, port, roomKey)
			cancel()
			if probeErr == nil && process.ownsStatsListener() {
				return process, nil
			}
		}
		select {
		case <-ctx.Done():
			return process, ctx.Err()
		case <-process.done:
			return nil, errors.New("native OlcRTC process exited during startup")
		case <-deadline.C:
			stopCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 4*time.Second)
			stopErr := process.Stop(stopCtx)
			cancel()
			if stopErr != nil {
				return process, errors.New("native OlcRTC statistics listener did not become ready; process cleanup is pending")
			}
			return nil, errors.New("native OlcRTC statistics listener did not become ready")
		case <-ticker.C:
		}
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
