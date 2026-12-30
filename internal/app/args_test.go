package app

import (
	"reflect"
	"strings"
	"testing"
)

func TestParseArgs(t *testing.T) {
	tests := []struct {
		name string
		args []string
		want invocation
	}{
		{"no args", nil, invocation{kind: kindShell}},
		{"command", []string{"ls", "-la"}, invocation{kind: kindRun, command: []string{"ls", "-la"}}},
		{"workspace flag", []string{"-w", "/x", "ls"}, invocation{kind: kindRun, workspace: "/x", hasWorkspace: true, command: []string{"ls"}}},
		{"workspace shell", []string{"-w", "x"}, invocation{kind: kindShell, workspace: "x", hasWorkspace: true}},
		{"w after command belongs to command", []string{"grep", "-w", "foo"}, invocation{kind: kindRun, command: []string{"grep", "-w", "foo"}}},
		{"w after subcommand name is unknown", []string{"-i", "vim", "-w", "x"}, invocation{kind: kindRun, interactive: true, command: []string{"vim", "-w", "x"}}},
		{"interactive", []string{"-i", "vim", "a.txt"}, invocation{kind: kindRun, interactive: true, command: []string{"vim", "a.txt"}}},
		{"interactive without command", []string{"-i"}, invocation{kind: kindShell, interactive: true}},
		{"flags combined", []string{"-i", "-w", "d", "claude"}, invocation{kind: kindRun, interactive: true, workspace: "d", hasWorkspace: true, command: []string{"claude"}}},
		{"ps", []string{"ps"}, invocation{kind: kindPs}},
		{"ps all", []string{"-w", "d", "ps", "--all"}, invocation{kind: kindPs, workspace: "d", hasWorkspace: true, all: true}},
		{"stop", []string{"stop"}, invocation{kind: kindStop}},
		{"stop name", []string{"stop", "web"}, invocation{kind: kindStop, name: "web"}},
		{"stop all", []string{"stop", "--all"}, invocation{kind: kindStop, all: true}},
		{"rm yes all", []string{"rm", "-y", "--all"}, invocation{kind: kindRm, all: true, yes: true}},
		{"rmv name yes", []string{"rmv", "web", "--yes"}, invocation{kind: kindRmv, name: "web", yes: true}},
		{"logs", []string{"logs"}, invocation{kind: kindLogs}},
		{"help word", []string{"help"}, invocation{kind: kindHelp}},
		{"help flag", []string{"-h"}, invocation{kind: kindHelp}},
		{"long help flag", []string{"--help"}, invocation{kind: kindHelp}},
		{"version", []string{"--version"}, invocation{kind: kindVersion}},
		{"reserved word only first", []string{"echo", "ps"}, invocation{kind: kindRun, command: []string{"echo", "ps"}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parseArgs(tt.args)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("got %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestParseArgsErrors(t *testing.T) {
	tests := []struct {
		name string
		args []string
		want string
	}{
		{"w without value", []string{"-w"}, "-w requires a path"},
		{"w without value after i", []string{"-i", "-w"}, "-w requires a path"},
		{"unknown leading flag", []string{"-x", "ls"}, `unknown flag "-x"`},
		{"unknown long leading flag", []string{"--foo"}, `unknown flag "--foo"`},
		{"ps unknown flag", []string{"ps", "--bogus"}, "unknown flag \"--bogus\"\n" + usagePs},
		{"ps positional", []string{"ps", "x"}, usagePs},
		{"stop unknown flag", []string{"stop", "-y"}, "unknown flag \"-y\"\n" + usageStop},
		{"stop two names", []string{"stop", "a", "b"}, usageStop},
		{"stop name and all", []string{"stop", "a", "--all"}, usageStop},
		{"rm unknown flag", []string{"rm", "-f"}, "unknown flag \"-f\"\n" + usageRm},
		{"rm two names", []string{"rm", "a", "b"}, usageRm},
		{"rmv name and all", []string{"rmv", "--all", "a"}, usageRmv},
		{"logs unknown flag", []string{"logs", "-f"}, "unknown flag \"-f\"\n" + usageLogs},
		{"logs positional", []string{"logs", "x"}, usageLogs},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := parseArgs(tt.args)
			if err == nil {
				t.Fatal("expected error")
			}
			if !strings.HasPrefix(err.Error(), tt.want) {
				t.Errorf("got %q, want prefix %q", err.Error(), tt.want)
			}
		})
	}
}
