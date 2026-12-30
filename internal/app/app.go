// Package app implements the dev command-line tool.
package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"os/signal"
	"syscall"
	"time"

	"golang.org/x/term"
)

const devcontainerBin = "devcontainer"

// App holds the process environment so that it can be replaced in tests.
type App struct {
	Stdin   io.Reader
	Stdout  io.Writer
	Stderr  io.Writer
	Getenv  func(string) string
	Environ []string
	Home    string
	Getwd   func() (string, error)
	Now     func() time.Time
	Version string

	LookPath func(string) (string, error)
	Connect  func(ctx context.Context) (DockerAPI, endpoint, error)

	ep endpoint

	// Expanded "NAME=VALUE" pairs, set by ensureContainer, used by exec.
	remoteEnv []string
}

// New returns an App wired to the real process environment.
func New(version string) *App {
	home, _ := os.UserHomeDir()
	a := &App{
		Stdin:    os.Stdin,
		Stdout:   os.Stdout,
		Stderr:   os.Stderr,
		Getenv:   os.Getenv,
		Environ:  os.Environ(),
		Home:     home,
		Getwd:    os.Getwd,
		Now:      time.Now,
		Version:  version,
		LookPath: exec.LookPath,
	}
	a.Connect = func(ctx context.Context) (DockerAPI, endpoint, error) {
		return connectDocker(ctx, a.Getenv, a.Home)
	}
	return a
}

// Empty msg means silent exit.
type exitError struct {
	code int
	msg  string
}

func (e *exitError) Error() string { return e.msg }

func interrupted(sig os.Signal) error {
	s, _ := sig.(syscall.Signal)
	return &exitError{code: 128 + int(s), msg: "interrupted"}
}

// Run executes dev with args (without program name) and returns the exit code.
func (a *App) Run(args []string) int {
	inv, err := parseArgs(args)
	if err != nil {
		return a.report(err)
	}
	switch inv.kind {
	case kindHelp:
		fmt.Fprint(a.Stdout, helpText)
		return 0
	case kindVersion:
		fmt.Fprintf(a.Stdout, "dev %s\n", a.Version)
		return 0
	}
	return a.report(a.run(context.Background(), inv))
}

func (a *App) report(err error) int {
	if err == nil {
		return 0
	}
	var ee *exitError
	if errors.As(err, &ee) {
		if ee.msg != "" {
			fmt.Fprintf(a.Stderr, "dev: %s\n", ee.msg)
		}
		return ee.code
	}
	fmt.Fprintf(a.Stderr, "dev: %v\n", err)
	return 1
}

func (a *App) run(ctx context.Context, inv invocation) error {
	if _, err := a.LookPath(devcontainerBin); err != nil {
		return fmt.Errorf("%q not found in PATH", devcontainerBin)
	}
	api, ep, err := a.Connect(ctx)
	if err != nil {
		return err
	}
	a.ep = ep

	switch inv.kind {
	case kindPs:
		return a.runPs(ctx, api, inv.all)
	case kindStop:
		return a.runStop(ctx, api, inv)
	case kindRm:
		return a.runRemove(ctx, api, inv, false)
	case kindRmv:
		return a.runRemove(ctx, api, inv, true)
	case kindLogs:
		return a.runLogs(inv)
	case kindShell, kindRun:
		ws, err := a.workspace(inv)
		if err != nil {
			return err
		}
		if err := a.ensureContainer(ctx, api, ws); err != nil {
			return err
		}
		switch {
		case inv.kind == kindShell:
			return a.runShell(ws)
		case inv.interactive:
			return a.runInteractive(ws, commandString(inv.command))
		default:
			return a.runCommand(ws, commandString(inv.command))
		}
	}
	return fmt.Errorf("unsupported command")
}

func (a *App) workspace(inv invocation) (string, error) {
	cwd, err := a.Getwd()
	if err != nil {
		return "", fmt.Errorf("get current directory: %w", err)
	}
	return resolveWorkspace(inv.workspace, inv.hasWorkspace, cwd)
}

func (a *App) runLogs(inv invocation) error {
	ws, err := a.workspace(inv)
	if err != nil {
		return err
	}
	data, err := os.ReadFile(a.workspaceState(ws).logPath())
	if errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("no startup log yet for %s", ws)
	}
	if err != nil {
		return fmt.Errorf("read startup log: %w", err)
	}
	_, err = a.Stdout.Write(data)
	return err
}

func isTerminal(r io.Reader) bool {
	f, ok := r.(*os.File)
	return ok && term.IsTerminal(int(f.Fd()))
}

// Default signal behaviour applies outside these windows, so a blocked startup
// lock stays interruptible.
func notifySignals() (<-chan os.Signal, func()) {
	ch := make(chan os.Signal, 8)
	signal.Notify(ch, syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
	return ch, func() { signal.Stop(ch) }
}
