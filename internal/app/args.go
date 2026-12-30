package app

import (
	"errors"
	"fmt"
	"strings"
)

type commandKind int

const (
	kindShell commandKind = iota
	kindRun
	kindPs
	kindStop
	kindRm
	kindRmv
	kindLogs
	kindHelp
	kindVersion
)

const (
	usagePs   = "usage: dev ps [--all]"
	usageStop = "usage: dev stop [<repository-or-container-name> | --all]"
	usageRm   = "usage: dev rm [-y] [<repository-or-container-name> | --all]"
	usageRmv  = "usage: dev rmv [-y] [<repository-or-container-name> | --all]"
	usageLogs = "usage: dev logs"
)

const helpText = `dev - manage repository-specific Dev Containers

Usage:
  dev [-w <path>]                      Start or reuse the workspace container and open a bash shell
  dev [-w <path>] <command...>         Run a command in the workspace container
  dev [-w <path>] -i <command...>      Run a command interactively (keeps the TTY; for editors, agents)
  dev ps [--all]                       List Dev Containers (--all includes stopped ones)
  dev stop [<name> | --all]            Stop a Dev Container
  dev rm [-y] [<name> | --all]         Remove Dev Containers, keeping their volumes
  dev rmv [-y] [<name> | --all]        Remove Dev Containers and their anonymous volumes
  dev logs                             Print the workspace startup log
  dev help | -h | --help               Show this help
  dev --version                        Show the version

Options:
  -w <path>   Use <path> as the workspace instead of the current directory.
              The directory must contain .devcontainer. Only accepted before the
              command; later arguments belong to the command run in the container.
  -i          Run the command interactively (no PID file, watchdog or cleanup).

Commands:
  ps          Lists Dev Containers with status, CPU, memory, workspace and age.
  stop        Without arguments, stops the current workspace container.
              "stop --all" stops all running Dev Containers.
  rm, rmv     Without arguments, remove the current workspace container.
              "rm --all" and "rmv --all" remove all Dev Containers after a
              confirmation prompt (-y skips it). rmv also removes anonymous volumes.
  logs        Prints the startup log of the current workspace.

<name> is a repository (workspace directory) name, a container name or a
container ID prefix. Short or ambiguous names require the full container name
or ID.

Environment:
  DOCKER_HOST, DOCKER_CONTEXT   Docker endpoint selection
  DEV_WATCHDOG                  Maximum run time of in-container commands (default 12h, 0 disables)
`

type invocation struct {
	kind         commandKind
	workspace    string
	hasWorkspace bool
	interactive  bool
	command      []string
	name         string
	all          bool
	yes          bool
}

// Printed as "dev: <message>".
type usageError struct{ msg string }

func (e *usageError) Error() string { return e.msg }

func unknownFlag(flag, usage string) error {
	return &usageError{fmt.Sprintf("unknown flag %q\n%s", flag, usage)}
}

var reservedWords = map[string]commandKind{
	"ps":   kindPs,
	"stop": kindStop,
	"rm":   kindRm,
	"rmv":  kindRmv,
	"logs": kindLogs,
	"help": kindHelp,
}

// -w and -i are only recognised in leading position.
func parseArgs(args []string) (invocation, error) {
	var inv invocation
	i := 0
leading:
	for ; i < len(args); i++ {
		switch a := args[i]; a {
		case "-w":
			if i+1 >= len(args) {
				return inv, &usageError{"-w requires a path"}
			}
			i++
			inv.workspace = args[i]
			inv.hasWorkspace = true
		case "-i":
			inv.interactive = true
		case "-h", "--help":
			inv.kind = kindHelp
			return inv, nil
		case "--version":
			inv.kind = kindVersion
			return inv, nil
		default:
			if strings.HasPrefix(a, "-") && a != "-" {
				return inv, &usageError{fmt.Sprintf("unknown flag %q\n%s", a, strings.TrimRight(helpText, "\n"))}
			}
			break leading
		}
	}

	rest := args[i:]
	if len(rest) == 0 {
		inv.kind = kindShell
		return inv, nil
	}

	kind, reserved := reservedWords[rest[0]]
	if !reserved {
		inv.kind = kindRun
		inv.command = rest
		return inv, nil
	}
	inv.kind = kind
	sub := rest[1:]

	switch kind {
	case kindHelp:
		return inv, nil
	case kindPs:
		return inv, parsePs(&inv, sub)
	case kindLogs:
		if len(sub) > 0 {
			if a := sub[0]; strings.HasPrefix(a, "-") && a != "-" {
				return inv, unknownFlag(a, usageLogs)
			}
			return inv, &usageError{usageLogs}
		}
		return inv, nil
	case kindStop:
		return inv, parseTarget(&inv, sub, false, usageStop)
	case kindRm:
		return inv, parseTarget(&inv, sub, true, usageRm)
	case kindRmv:
		return inv, parseTarget(&inv, sub, true, usageRmv)
	}
	return inv, errors.New("unreachable")
}

func parsePs(inv *invocation, args []string) error {
	for _, a := range args {
		switch {
		case a == "--all":
			inv.all = true
		case strings.HasPrefix(a, "-") && a != "-":
			return unknownFlag(a, usagePs)
		default:
			return &usageError{usagePs}
		}
	}
	return nil
}

func parseTarget(inv *invocation, args []string, allowYes bool, usage string) error {
	for _, a := range args {
		switch {
		case a == "--all":
			inv.all = true
		case allowYes && (a == "-y" || a == "--yes"):
			inv.yes = true
		case strings.HasPrefix(a, "-") && a != "-":
			return unknownFlag(a, usage)
		case inv.name != "":
			return &usageError{usage}
		default:
			inv.name = a
		}
	}
	if inv.all && inv.name != "" {
		return &usageError{usage}
	}
	return nil
}
