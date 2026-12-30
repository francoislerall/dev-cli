package app

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"syscall"
	"time"
)

const (
	defaultWatchdog = 12 * time.Hour
	cleanupTimeout  = 60 * time.Second
	watchdogExit    = 124
)

// dev_kill <pidfile> [token] kills the process group recorded in the PID file
// (pid, start time, token) if it is still the same live group leader, then
// removes the file. With a token, only a matching record is touched, so a
// command restarted from another terminal survives the old one's cleanup.
const killFunc = `dev_kill() {
  local pf=$1 want=$2 pid start tok s f i
  [ -f "$pf" ] || return 0
  read -r pid start tok <"$pf"
  if [ -n "$want" ] && [ "$tok" != "$want" ]; then return 0; fi
  if [[ $pid =~ ^[0-9]+$ ]] && [ -r "/proc/$pid/stat" ]; then
    s=$(</proc/$pid/stat)
    read -ra f <<<"${s##*) }"
    if [ "${f[2]}" = "$pid" ] && [ "${f[19]}" = "$start" ]; then
      kill -TERM -- "-$pid" 2>/dev/null
      for i in 1 2 3 4 5 6 7 8 9 10; do
        kill -0 -- "-$pid" 2>/dev/null || break
        sleep 0.5
      done
      if kill -0 -- "-$pid" 2>/dev/null; then kill -KILL -- "-$pid" 2>/dev/null; fi
    fi
  fi
  rm -f "$pf"
}
`

// Args: $1 PID file, $2 command, $3 token. Kills any leftover from the PID file,
// then starts the command in a new session. The inner shell records its PID
// (group leader) and start time (field 22 of /proc/<pid>/stat); exec keeps both.
const runScript = killFunc + `dev_kill "$1" ""
inner='pf=$1; cmd=$2; tok=$3
s=$(</proc/$$/stat); read -ra f <<<"${s##*) }"
echo "$$ ${f[19]} $tok" >"$pf"
exec bash -lc "$cmd"'
exec setsid --wait bash -c "$inner" dev "$1" "$2" "$3"
`

const cleanupScript = killFunc + `dev_kill "$1" "$2"
`

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// A single argument is used verbatim; several are quoted and joined.
func commandString(args []string) string {
	if len(args) == 1 {
		return args[0]
	}
	quoted := make([]string, len(args))
	for i, a := range args {
		quoted[i] = shellQuote(a)
	}
	return strings.Join(quoted, " ")
}

func pidFilePath(command string) string { return "/tmp/dev-" + hash8(command) + ".pid" }

// DEV_WATCHDOG: unset or invalid gives the default, 0 disables.
func watchdogDuration(getenv func(string) string) time.Duration {
	v := getenv("DEV_WATCHDOG")
	if v == "" {
		return defaultWatchdog
	}
	d, err := time.ParseDuration(v)
	if err != nil || d < 0 {
		return defaultWatchdog
	}
	return d
}

func (a *App) devcontainerExec(ws string, args ...string) *exec.Cmd {
	full := append([]string{"exec", "--workspace-folder", ws}, a.remoteEnvArgs()...)
	full = append(full, args...)
	cmd := exec.Command(devcontainerBin, full...)
	cmd.Env = a.ep.subprocessEnv(a.Environ)
	return cmd
}

func (a *App) remoteEnvArgs() []string {
	if len(a.remoteEnv) == 0 {
		return nil
	}
	args := make([]string, 0, len(a.remoteEnv)*2)
	for _, kv := range a.remoteEnv {
		args = append(args, "--remote-env", kv)
	}
	return args
}

func exitStatus(err error) error {
	if err == nil {
		return nil
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		if ws, ok := ee.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
			return &exitError{code: 128 + int(ws.Signal())}
		}
		return &exitError{code: ee.ExitCode()}
	}
	return err
}

func (a *App) runShell(ws string) error {
	return a.runForeground(a.devcontainerExec(ws, "bash"))
}

// Inherits stdio and TTY: no PID file, watchdog or cleanup.
func (a *App) runInteractive(ws, command string) error {
	return a.runForeground(a.devcontainerExec(ws, "bash", "-lc", command))
}

func (a *App) runForeground(cmd *exec.Cmd) error {
	cmd.Stdin, cmd.Stdout, cmd.Stderr = a.Stdin, a.Stdout, a.Stderr
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start devcontainer: %w", err)
	}

	sigs, stop := notifySignals()
	defer stop()
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	for {
		select {
		case err := <-done:
			return exitStatus(err)
		case s := <-sigs:
			// SIGINT reaches the child via the terminal and the exit status is the
			// remote one, so do not abort on signals.
			if s != syscall.SIGINT {
				cmd.Process.Signal(s)
			}
		}
	}
}

func (a *App) runCommand(ws, command string) error {
	pidFile := pidFilePath(command)
	token, err := newToken()
	if err != nil {
		return err
	}

	cmd := a.devcontainerExec(ws, "bash", "-c", runScript, "dev", pidFile, command, token)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = a.Stdin, a.Stdout, a.Stderr

	sigs, stop := notifySignals()
	defer stop()

	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start devcontainer: %w", err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()

	var watchdog <-chan time.Time
	if d := watchdogDuration(a.Getenv); d > 0 {
		t := time.NewTimer(d)
		defer t.Stop()
		watchdog = t.C
	}

	finish := func() {
		select {
		case <-done:
		case <-time.After(interruptGrace):
			cmd.Process.Signal(syscall.SIGKILL)
			<-done
		}
	}

	select {
	case err := <-done:
		a.remoteCleanup(ws, pidFile, token)
		return exitStatus(err)
	case s := <-sigs:
		cmd.Process.Signal(s)
		finish()
		a.remoteCleanup(ws, pidFile, token)
		return interrupted(s)
	case <-watchdog:
		fmt.Fprintf(a.Stderr, "dev: watchdog expired after %s; stopping command\n", watchdogDuration(a.Getenv))
		a.remoteCleanup(ws, pidFile, token)
		cmd.Process.Signal(syscall.SIGTERM)
		finish()
		return &exitError{code: watchdogExit, msg: "server watchdog expired"}
	}
}

func (a *App) remoteCleanup(ws, pidFile, token string) {
	ctx, cancel := context.WithTimeout(context.Background(), cleanupTimeout)
	defer cancel()
	full := []string{"exec", "--workspace-folder", ws, "bash", "-c", cleanupScript, "dev", pidFile, token}
	cmd := exec.CommandContext(ctx, devcontainerBin, full...)
	cmd.Env = a.ep.subprocessEnv(a.Environ)
	cmd.Stdout, cmd.Stderr = nil, nil
	cmd.Run()
}

func newToken() (string, error) {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("generate token: %w", err)
	}
	return hex.EncodeToString(b), nil
}
