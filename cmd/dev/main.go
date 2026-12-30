// Command dev manages repository-specific Dev Containers.
package main

import (
	"os"
	"runtime/debug"

	"github.com/francoislerall/dev-cli/internal/app"
)

// Set with -ldflags "-X main.version=...".
var version = ""

func main() {
	os.Exit(app.New(buildVersion()).Run(os.Args[1:]))
}

func buildVersion() string {
	if version != "" {
		return version
	}
	if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" && info.Main.Version != "(devel)" {
		return info.Main.Version
	}
	return "dev"
}
