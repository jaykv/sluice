// Sluice is a software factory for coding agents. See README.md.
package main

import (
	"embed"
	"os"
	"runtime/debug"

	"github.com/jaykv/sluice/internal/cli"
)

// What `sluice init` lays down in a project.
//
//go:embed all:.agents evals projects template
var assets embed.FS

// version is set when a release is built.
var version = ""

func main() {
	if version == "" {
		version = "dev"
		if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" {
			version = info.Main.Version
		}
	}
	os.Exit(cli.Main(cli.App{Version: version, Assets: assets}, os.Args[1:]))
}
