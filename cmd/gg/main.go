package main

import (
	"os"
	"runtime/debug"

	"github.com/ironpark/ggrep/internal/cli"
)

func main() {
	// Reduce GC frequency during short-lived CLI runs unless the user explicitly set GOGC.
	if os.Getenv("GOGC") == "" {
		debug.SetGCPercent(400)
	}
	os.Exit(cli.RunWithProgram(os.Args[0], os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}
