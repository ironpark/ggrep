package main

import (
	"os"
	"runtime/debug"

	"github.com/ironpark/ggrep/internal/cli"
)

func main() {
	// For short-lived CLI runs, avoid repeated STW GC cycles on small live heaps
	// while bounding peak Go heap memory safely via GOMEMLIMIT (unless overridden).
	if os.Getenv("GOGC") == "" && os.Getenv("GOMEMLIMIT") == "" {
		debug.SetGCPercent(-1)
		debug.SetMemoryLimit(256 << 20) // 256 MiB soft cap
	}
	os.Exit(cli.RunWithProgram(os.Args[0], os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}
