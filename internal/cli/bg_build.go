package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/ironpark/ggrep/internal/index"
)

const (
	internalBuildIndexFlag = "--internal-build-index"
	envCacheBG             = "GGREP_CACHE_BG"
)

type bgBuildRequest struct {
	Root     string      `json:"root"`
	CacheDir string      `json:"cache_dir,omitempty"`
	Scope    index.Scope `json:"scope"`
}

// bgBuildEnabled reports whether cold-start / compaction index builds should run in a
// detached one-shot child process so the current CLI invocation never blocks.
// Explicit --cache / --cache-rebuild stays synchronous for deterministic scripts & tests.
func bgBuildEnabled(explicit bool) bool {
	if explicit {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(os.Getenv(envCacheBG))) {
	case "0", "false", "no", "off":
		return false
	}
	return true
}

func isTestExecutable(exe string) bool {
	base := strings.ToLower(filepath.Base(exe))
	return strings.HasSuffix(base, ".test") || strings.HasSuffix(base, ".test.exe")
}

// spawnBackgroundIndexBuild launches a detached one-shot `gg --internal-build-index`
// child process with Stdin/Stdout/Stderr attached to /dev/null (never inheriting pipes)
// and deduplicated via .bg.lock.
func spawnBackgroundIndexBuild(root, cacheDir string, scope index.Scope, debug bool, stderr io.Writer) bool {
	absRoot, idxPath, err := index.ResolveIndexPath(root, cacheDir, scope)
	if err != nil {
		return false
	}
	if index.IsBackgroundBuildActive(idxPath) {
		if debug && stderr != nil {
			fmt.Fprintln(stderr, "DEBUG: background index build already in progress")
		}
		return false
	}

	exe := strings.TrimSpace(os.Getenv("GGREP_BG_BIN"))
	if exe == "" {
		exe, err = os.Executable()
		if err != nil || exe == "" {
			return false
		}
		// Never re-exec a `go test` binary unless explicitly overridden via GGREP_BG_BIN.
		if isTestExecutable(exe) {
			return false
		}
	}

	payload, err := json.Marshal(bgBuildRequest{
		Root:     absRoot,
		CacheDir: cacheDir,
		Scope:    scope,
	})
	if err != nil {
		return false
	}

	cmd := exec.Command(exe, internalBuildIndexFlag, string(payload))
	cmd.Stdin = nil
	cmd.Stdout = nil
	cmd.Stderr = nil
	setDetachedSysProcAttr(cmd)

	if err := cmd.Start(); err != nil {
		if debug && stderr != nil {
			fmt.Fprintf(stderr, "DEBUG: background index spawn failed (%v)\n", err)
		}
		return false
	}
	pid := cmd.Process.Pid
	_ = cmd.Process.Release()
	if debug && stderr != nil {
		fmt.Fprintf(stderr, "DEBUG: spawned background index builder (pid=%d)\n", pid)
	}
	return true
}

func runInternalBuildIndex(argv []string) int {
	if len(argv) == 0 {
		return 2
	}
	var req bgBuildRequest
	if err := json.Unmarshal([]byte(argv[0]), &req); err != nil || req.Root == "" {
		return 2
	}
	absRoot, idxPath, err := index.ResolveIndexPath(req.Root, req.CacheDir, req.Scope)
	if err != nil {
		return 1
	}
	_ = index.BuildIndexBackground(context.Background(), index.BuildConfig{
		Root:      absRoot,
		IndexPath: idxPath,
		Scope:     req.Scope,
	})
	return 0
}
