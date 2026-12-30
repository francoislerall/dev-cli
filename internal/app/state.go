package app

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
)

const logTailLines = 50

func (a *App) stateDir() string {
	base := a.Getenv("XDG_STATE_HOME")
	if base == "" {
		base = filepath.Join(a.Home, ".local", "state")
	}
	return filepath.Join(base, "dev")
}

func (a *App) configPath() string {
	base := a.Getenv("XDG_CONFIG_HOME")
	if base == "" {
		base = filepath.Join(a.Home, ".config")
	}
	return filepath.Join(base, "dev", "config.json")
}

type workspaceState struct {
	dir  string
	hash string
}

func (s workspaceState) logPath() string    { return filepath.Join(s.dir, "up-"+s.hash+".log") }
func (s workspaceState) lockPath() string   { return filepath.Join(s.dir, "up-"+s.hash+".lock") }
func (s workspaceState) configPath() string { return filepath.Join(s.dir, "config-"+s.hash) }

func (a *App) workspaceState(workspace string) workspaceState {
	return workspaceState{dir: a.stateDir(), hash: hash8(workspace)}
}

func (s workspaceState) ensureDir() error {
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return fmt.Errorf("create state directory: %w", err)
	}
	return nil
}

func (s workspaceState) storedHash() string {
	data, err := os.ReadFile(s.configPath())
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(data))
}

func (s workspaceState) storeHash(hash string) error {
	if err := os.WriteFile(s.configPath(), []byte(hash+"\n"), 0o600); err != nil {
		return fmt.Errorf("store config hash: %w", err)
	}
	return nil
}

func (s workspaceState) lock() (func(), error) {
	f, err := os.OpenFile(s.lockPath(), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open startup lock: %w", err)
	}
	for {
		err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX)
		if !errors.Is(err, syscall.EINTR) {
			break
		}
	}
	if err != nil {
		f.Close()
		return nil, fmt.Errorf("acquire startup lock: %w", err)
	}
	return func() {
		syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		f.Close()
	}, nil
}

var ansiPattern = regexp.MustCompile(`\x1b\[[0-9;?]*[ -/]*[@-~]|\x1b\][^\x07\x1b]*(?:\x07|\x1b\\)|\x1b[@-Z\\-_]`)

func stripANSI(s string) string { return ansiPattern.ReplaceAllString(s, "") }

func tailLog(path string, n int) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return "", nil
		}
		return "", err
	}
	text := stripANSI(strings.ReplaceAll(string(data), "\r\n", "\n"))
	// Bare carriage returns: keep each line's final state.
	lines := strings.Split(strings.TrimRight(text, "\n"), "\n")
	for i, l := range lines {
		if j := strings.LastIndexByte(l, '\r'); j >= 0 && j < len(l)-1 {
			lines[i] = l[j+1:]
		} else {
			lines[i] = strings.TrimRight(l, "\r")
		}
	}
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return string(bytes.TrimRight([]byte(strings.Join(lines, "\n")), "\n")), nil
}
