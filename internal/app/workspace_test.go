package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestResolveWorkspace(t *testing.T) {
	root, _ := filepath.EvalSymlinks(t.TempDir())
	ws := filepath.Join(root, "proj")
	os.MkdirAll(filepath.Join(ws, ".devcontainer"), 0o755)
	os.MkdirAll(filepath.Join(root, "bare"), 0o755)
	os.WriteFile(filepath.Join(root, "file"), nil, 0o644)
	os.Symlink(ws, filepath.Join(root, "link"))

	tests := []struct {
		name    string
		flag    string
		hasFlag bool
		cwd     string
		want    string
		errPart string
	}{
		{name: "cwd", cwd: ws, want: ws},
		{name: "cwd without devcontainer", cwd: filepath.Join(root, "bare"), errPart: "run dev from a workspace directory or use -w <path>"},
		{name: "absolute flag", flag: ws, hasFlag: true, cwd: "/", want: ws},
		{name: "relative flag", flag: "proj", hasFlag: true, cwd: root, want: ws},
		{name: "symlink resolved", flag: "link", hasFlag: true, cwd: root, want: ws},
		{name: "flag without devcontainer", flag: "bare", hasFlag: true, cwd: root, errPart: "no .devcontainer"},
		{name: "flag missing dir", flag: "nope", hasFlag: true, cwd: root, errPart: "nope"},
		{name: "flag is file", flag: "file", hasFlag: true, cwd: root, errPart: "not a directory"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := resolveWorkspace(tt.flag, tt.hasFlag, tt.cwd)
			if tt.errPart != "" {
				if err == nil || !strings.Contains(err.Error(), tt.errPart) {
					t.Fatalf("got err %v, want %q", err, tt.errPart)
				}
				return
			}
			if err != nil || got != tt.want {
				t.Fatalf("got %q, %v; want %q", got, err, tt.want)
			}
		})
	}
}

func TestHash8(t *testing.T) {
	// md5("") = d41d8cd98f00b204e9800998ecf8427e
	if got := hash8(""); got != "d41d8cd9" {
		t.Errorf("got %s", got)
	}
}
