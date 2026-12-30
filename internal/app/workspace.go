package app

import (
	"crypto/md5"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
)

func hash8(s string) string {
	sum := md5.Sum([]byte(s))
	return hex.EncodeToString(sum[:])[:8]
}

func resolveWorkspace(flag string, hasFlag bool, cwd string) (string, error) {
	dir := cwd
	if hasFlag {
		dir = flag
		if dir == "" {
			return "", fmt.Errorf("-w requires a path")
		}
		if !filepath.IsAbs(dir) {
			dir = filepath.Join(cwd, dir)
		}
	}

	resolved, err := filepath.EvalSymlinks(dir)
	if err == nil {
		resolved, err = filepath.Abs(resolved)
	}
	if err != nil {
		if hasFlag {
			return "", fmt.Errorf("workspace %q: %w", flag, unwrapPathError(err))
		}
		return "", fmt.Errorf("resolve current directory: %w", err)
	}

	info, err := os.Stat(resolved)
	if err != nil || !info.IsDir() {
		return "", fmt.Errorf("workspace %q is not a directory", dir)
	}

	dc, err := os.Stat(filepath.Join(resolved, ".devcontainer"))
	if err != nil || !dc.IsDir() {
		if hasFlag {
			return "", fmt.Errorf("no .devcontainer directory in %s", resolved)
		}
		return "", fmt.Errorf("no .devcontainer directory in %s; run dev from a workspace directory or use -w <path>", resolved)
	}
	return resolved, nil
}

func unwrapPathError(err error) error {
	if pe, ok := err.(*os.PathError); ok {
		return pe.Err
	}
	return err
}
