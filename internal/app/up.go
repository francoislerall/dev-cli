package app

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"syscall"
	"time"
)

const (
	reasonNotRunning    = "not running"
	reasonConfigChanged = "config changed"
)

type startDecision struct {
	up      bool
	rebuild bool
	reason  string
}

func decideStart(c *devContainer, stored, current string) startDecision {
	switch {
	case c == nil:
		return startDecision{up: true, reason: reasonNotRunning}
	case stored == "" || stored != current:
		return startDecision{up: true, rebuild: true, reason: reasonConfigChanged}
	case !c.running():
		return startDecision{up: true, reason: reasonNotRunning}
	}
	return startDecision{}
}

// The startup lock is held only for this call.
func (a *App) ensureContainer(ctx context.Context, api DockerAPI, ws string) error {
	st := a.workspaceState(ws)
	if err := st.ensureDir(); err != nil {
		return err
	}
	unlock, err := st.lock()
	if err != nil {
		return err
	}
	defer unlock()

	cfg, err := loadUserConfig(a.configPath())
	if err != nil {
		return err
	}
	a.remoteEnv = expandRemoteEnv(cfg.RemoteEnv, a.Getenv)
	mounts := expandMounts(cfg.Mounts, a.Home, a.Getenv)
	current, err := configHash(ws, cfg.AdditionalFeatures, cfg.RemoteEnv, cfg.Mounts)
	if err != nil {
		return err
	}

	cs, err := listDevContainers(ctx, api, true)
	if err != nil {
		return err
	}
	existing := findWorkspaceContainer(cs, ws)
	d := decideStart(existing, st.storedHash(), current)
	if !d.up {
		return nil
	}

	fmt.Fprintf(a.Stderr, "dev: starting devcontainer for %s (%s); log: %s\n", ws, d.reason, st.logPath())
	if d.rebuild && existing != nil && existing.running() {
		fmt.Fprintf(a.Stderr, "dev: warning: running container %s will be removed; it and its open sessions will be terminated\n", existing.Name)
	}

	if err := a.runUp(ws, st, cfg.AdditionalFeatures, a.remoteEnv, mounts, d); err != nil {
		return err
	}
	return st.storeHash(current)
}

func (a *App) runUp(ws string, st workspaceState, features string, remoteEnv, mounts []string, d startDecision) error {
	args := []string{"up", "--workspace-folder", ws}
	if features != "" {
		args = append(args, "--additional-features", features)
	}
	for _, kv := range remoteEnv {
		args = append(args, "--remote-env", kv)
	}
	for _, m := range mounts {
		args = append(args, "--mount", m)
	}
	if d.rebuild {
		args = append(args, "--remove-existing-container")
	}

	logFile, err := os.OpenFile(st.logPath(), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("open startup log: %w", err)
	}
	defer logFile.Close()
	fmt.Fprintf(logFile, "=== %s devcontainer up (%s) ===\n", a.Now().Format(time.RFC3339), d.reason)

	cmd := exec.Command(devcontainerBin, args...)
	cmd.Env = a.ep.subprocessEnv(a.Environ)
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start devcontainer: %w", err)
	}

	sig, err := a.waitInterruptible(cmd)
	if sig != nil {
		return interrupted(sig)
	}
	if err != nil {
		tail, _ := tailLog(st.logPath(), logTailLines)
		return fmt.Errorf("devcontainer up failed (%v); last %d lines of %s:\n%s",
			err, logTailLines, st.logPath(), tail)
	}
	return nil
}

const interruptGrace = 10 * time.Second

// Forwards signals to cmd and returns the first one received, if any.
func (a *App) waitInterruptible(cmd *exec.Cmd) (os.Signal, error) {
	sigs, stop := notifySignals()
	defer stop()

	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()

	var got os.Signal
	var kill <-chan time.Time
	for {
		select {
		case err := <-done:
			return got, err
		case s := <-sigs:
			if got == nil {
				got = s
				kill = time.After(interruptGrace)
			}
			cmd.Process.Signal(s)
		case <-kill:
			cmd.Process.Signal(syscall.SIGKILL)
			kill = nil
		}
	}
}
