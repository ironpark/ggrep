package cli

import (
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
)

// allLinkTools lists every tool name gg can drop-in replace via argv[0] dispatch.
var allLinkTools = []string{"rg", "grep", "egrep", "fgrep", "find", "fd"}

func toolBinaryName(tool string) string {
	if runtime.GOOS == "windows" {
		return tool + ".exe"
	}
	return tool
}

func rgBinaryName() string {
	return toolBinaryName("rg")
}

// parseLinkTools parses a comma-separated list of tool names (or "all").
func parseLinkTools(spec string) ([]string, error) {
	if strings.TrimSpace(spec) == "" {
		return nil, fmt.Errorf("empty tool list (valid: rg, grep, egrep, fgrep, find, fd, all)")
	}
	var out []string
	for raw := range strings.SplitSeq(spec, ",") {
		name := strings.ToLower(strings.TrimSpace(raw))
		if name == "" {
			continue
		}
		if name == "all" {
			for _, t := range allLinkTools {
				if !slices.Contains(out, t) {
					out = append(out, t)
				}
			}
			continue
		}
		if !slices.Contains(allLinkTools, name) {
			return nil, fmt.Errorf("unsupported link target %q (valid: rg, grep, egrep, fgrep, find, fd, all)", raw)
		}
		if !slices.Contains(out, name) {
			out = append(out, name)
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("empty tool list (valid: rg, grep, egrep, fgrep, find, fd, all)")
	}
	return out, nil
}

func isBrewCellarPath(p string) (prefix string, ok bool) {
	sl := filepath.ToSlash(p)
	idx := strings.Index(sl, "/Cellar/")
	if idx < 0 {
		return "", false
	}
	return filepath.FromSlash(sl[:idx]), true
}

// stableGGExecutable returns the preferred symlink target for gg and whether it lives
// inside a Homebrew Cellar (so callers avoid targeting versioned Cellar paths or linking
// into Cellar/brew bin where `brew upgrade` would break or clobber links).
func stableGGExecutable(absExe string) (string, bool) {
	real := absExe
	if r, err := filepath.EvalSymlinks(absExe); err == nil {
		real = r
	}
	brewPrefix, isBrew := isBrewCellarPath(real)
	if runtime.GOOS == "windows" {
		return real, false
	}
	// Preserve a stable symlink named "gg" outside Cellar (e.g. /opt/homebrew/bin/gg).
	if strings.EqualFold(filepath.Base(absExe), "gg") {
		if _, inCellar := isBrewCellarPath(absExe); !inCellar {
			return absExe, isBrew
		}
	}
	// On Linux (/proc/self/exe resolves symlinks), map <prefix>/Cellar/<pkg>/<ver>/bin/gg
	// back to <prefix>/bin/gg when it resolves to the same binary.
	if isBrew && brewPrefix != "" {
		candidate := filepath.Join(brewPrefix, "bin", "gg")
		if rfi, err1 := os.Stat(real); err1 == nil {
			if cfi, err2 := os.Stat(candidate); err2 == nil && os.SameFile(rfi, cfi) {
				return candidate, true
			}
		}
	}
	return real, isBrew
}

// resolveSelfExecutable returns the preferred path of the currently running gg binary
// and whether it is installed via Homebrew.
func resolveSelfExecutable() (string, bool, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", false, fmt.Errorf("resolve executable: %w", err)
	}
	absExe, err := filepath.Abs(exe)
	if err != nil {
		return "", false, fmt.Errorf("resolve executable: %w", err)
	}
	target, isBrew := stableGGExecutable(absExe)
	return target, isBrew, nil
}

func resolveLinkTargetDir(ggExe, targetDir string) (string, string, error) {
	isBrew := false
	if ggExe == "" {
		var err error
		ggExe, isBrew, err = resolveSelfExecutable()
		if err != nil {
			return "", "", err
		}
	}
	if targetDir == "" {
		// For Homebrew installs, default to ~/.local/bin so links survive `brew upgrade ggrep`,
		// stay on PATH, and avoid being clobbered by `brew upgrade ripgrep` / `fd`.
		if isBrew && runtime.GOOS != "windows" {
			if home, herr := os.UserHomeDir(); herr == nil && home != "" {
				targetDir = filepath.Join(home, ".local", "bin")
			} else {
				targetDir = filepath.Dir(ggExe)
			}
		} else {
			targetDir = filepath.Dir(ggExe)
		}
	} else {
		absDir, err := filepath.Abs(targetDir)
		if err != nil {
			return "", "", err
		}
		targetDir = absDir
	}
	return ggExe, targetDir, nil
}

func linkRg(ggExe, targetDir string, force bool, stdout io.Writer) error {
	return linkTools(ggExe, []string{"rg"}, targetDir, force, stdout)
}

func unlinkRg(ggExe, targetDir string, stdout io.Writer) error {
	return unlinkTools(ggExe, []string{"rg"}, targetDir, stdout)
}

func dedupeTools(tools []string) []string {
	out := make([]string, 0, len(tools))
	for _, t := range tools {
		if !slices.Contains(out, t) {
			out = append(out, t)
		}
	}
	return out
}

func linkTools(ggExe string, tools []string, targetDir string, force bool, stdout io.Writer) error {
	tools = dedupeTools(tools)
	ggExe, targetDir, err := resolveLinkTargetDir(ggExe, targetDir)
	if err != nil {
		return err
	}
	ggDir := filepath.Dir(ggExe)

	if err := os.MkdirAll(targetDir, 0o755); err != nil {
		return fmt.Errorf("create directory %s: %w", targetDir, err)
	}

	var pathNotes []string
	for _, tool := range tools {
		binName := toolBinaryName(tool)
		dstPath := filepath.Join(targetDir, binName)

		if samePathString(dstPath, ggExe) {
			return fmt.Errorf("refusing to link %s onto itself", dstPath)
		}

		if _, err := os.Lstat(dstPath); err == nil {
			if !isLinkedToGG(dstPath, ggExe) && !force {
				forceHint := "--force-link"
				if tool == "rg" {
					forceHint = "--force-rg or --force-link"
				}
				return fmt.Errorf("%s already exists and is not linked to gg (re-run with %s to replace)", dstPath, forceHint)
			}
			if err := os.Remove(dstPath); err != nil {
				return fmt.Errorf("remove existing %s: %w", dstPath, err)
			}
		} else if !os.IsNotExist(err) {
			return fmt.Errorf("stat %s: %w", dstPath, err)
		}

		if runtime.GOOS == "windows" {
			if err := os.Link(ggExe, dstPath); err == nil {
				fmt.Fprintf(stdout, "linked %s -> %s (hardlink)\n", dstPath, ggExe)
			} else {
				if cerr := copyExecutable(ggExe, dstPath); cerr != nil {
					return fmt.Errorf("link/copy %s -> %s: %w", ggExe, dstPath, cerr)
				}
				fmt.Fprintf(stdout, "copied %s -> %s\n", dstPath, ggExe)
			}
		} else {
			linkTarget := ggExe
			if samePathString(targetDir, ggDir) {
				linkTarget = filepath.Base(ggExe)
			}
			if err := os.Symlink(linkTarget, dstPath); err != nil {
				return fmt.Errorf("symlink %s -> %s: %w", dstPath, linkTarget, err)
			}
			fmt.Fprintf(stdout, "linked %s -> %s\n", dstPath, linkTarget)
		}

		if active, err := exec.LookPath(binName); err != nil {
			pathNotes = append(pathNotes, fmt.Sprintf("  - '%s': %s is not in PATH", binName, targetDir))
		} else {
			activeAbs, _ := filepath.Abs(active)
			if !samePathString(activeAbs, dstPath) {
				pathNotes = append(pathNotes, fmt.Sprintf("  - '%s': PATH currently resolves to %s before %s", binName, activeAbs, dstPath))
			}
		}
	}

	if len(pathNotes) > 0 {
		fmt.Fprintln(stdout, "\nNOTE:")
		for _, note := range pathNotes {
			fmt.Fprintln(stdout, note)
		}
		if runtime.GOOS == "windows" {
			fmt.Fprintf(stdout, "  Put %s earlier in your User PATH so linked commands invoke gg.\n", targetDir)
		} else {
			fmt.Fprintf(stdout, "  Put %s earlier in PATH: export PATH=%q\n", targetDir, targetDir+":$PATH")
		}
	}
	if runtime.GOOS != "windows" {
		if fi, err := os.Stat(filepath.Join(filepath.Dir(targetDir), "Cellar")); err == nil && fi.IsDir() {
			fmt.Fprintf(stdout, "\nTIP: %s appears to be a Homebrew bin directory; `brew upgrade` may overwrite links there.\n", targetDir)
			fmt.Fprintln(stdout, "  Prefer ~/.local/bin (the default for Homebrew gg installs) so Homebrew formulas remain intact.")
		}
	}
	return nil
}

func unlinkTools(ggExe string, tools []string, targetDir string, stdout io.Writer) error {
	tools = dedupeTools(tools)
	ggExe, targetDir, err := resolveLinkTargetDir(ggExe, targetDir)
	if err != nil {
		return err
	}

	for _, tool := range tools {
		dstPath := filepath.Join(targetDir, toolBinaryName(tool))
		if samePathString(dstPath, ggExe) {
			return fmt.Errorf("refusing to remove %s: it is the active gg executable itself", dstPath)
		}
		if _, err := os.Lstat(dstPath); err != nil {
			if os.IsNotExist(err) {
				fmt.Fprintf(stdout, "nothing to unlink: %s does not exist\n", dstPath)
				continue
			}
			return fmt.Errorf("stat %s: %w", dstPath, err)
		}
		if !isLinkedToGG(dstPath, ggExe) {
			return fmt.Errorf("refusing to remove %s: it is not linked to gg", dstPath)
		}
		if err := os.Remove(dstPath); err != nil {
			return fmt.Errorf("remove %s: %w", dstPath, err)
		}
		fmt.Fprintf(stdout, "removed %s\n", dstPath)
	}
	return nil
}

func linkStatus(ggExe, targetDir string, stdout io.Writer) error {
	ggExe, targetDir, err := resolveLinkTargetDir(ggExe, targetDir)
	if err != nil {
		return err
	}
	fmt.Fprintf(stdout, "gg executable: %s\n", ggExe)
	fmt.Fprintf(stdout, "link directory: %s\n\n", targetDir)
	fmt.Fprintf(stdout, "%-8s %-14s %s\n", "TOOL", "STATUS", "ACTIVE IN PATH")
	for _, tool := range allLinkTools {
		binName := toolBinaryName(tool)
		dstPath := filepath.Join(targetDir, binName)
		status := "not linked"
		if _, serr := os.Lstat(dstPath); serr == nil {
			if isLinkedToGG(dstPath, ggExe) {
				status = "linked -> gg"
			} else {
				status = "other binary"
			}
		}
		active := "(not in PATH)"
		if p, perr := exec.LookPath(binName); perr == nil {
			if absP, aerr := filepath.Abs(p); aerr == nil {
				active = absP
			} else {
				active = p
			}
		}
		fmt.Fprintf(stdout, "%-8s %-14s %s\n", tool, status, active)
	}
	return nil
}

func isLinkedToGG(rgPath, ggExe string) bool {
	lfi, err := os.Lstat(rgPath)
	if err != nil {
		return false
	}

	// Symlink check (Unix or Windows Developer Mode)
	if lfi.Mode()&os.ModeSymlink != 0 {
		target, err := os.Readlink(rgPath)
		if err != nil {
			return false
		}
		if !filepath.IsAbs(target) {
			target = filepath.Join(filepath.Dir(rgPath), target)
		}
		if realTarget, err := filepath.EvalSymlinks(target); err == nil {
			target = realTarget
		}
		if samePathString(target, ggExe) {
			return true
		}
		base := strings.ToLower(filepath.Base(target))
		if base == "gg" || base == "gg.exe" {
			return true
		}
		return false
	}

	// SameFile check (handles NTFS / POSIX hardlinks)
	if ggStat, err := os.Stat(ggExe); err == nil {
		if rgStat, err := os.Stat(rgPath); err == nil && os.SameFile(rgStat, ggStat) {
			return true
		}
	}

	// Windows copy fallback: compare SHA-256 digests
	if runtime.GOOS == "windows" {
		h1, err1 := fileSHA256(rgPath)
		h2, err2 := fileSHA256(ggExe)
		if err1 == nil && err2 == nil && h1 == h2 {
			return true
		}
	}

	return false
}

func samePathString(a, b string) bool {
	ca, cb := filepath.Clean(a), filepath.Clean(b)
	if runtime.GOOS == "windows" {
		return strings.EqualFold(ca, cb)
	}
	return ca == cb
}

func fileSHA256(path string) ([32]byte, error) {
	var zero [32]byte
	f, err := os.Open(path)
	if err != nil {
		return zero, err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return zero, err
	}
	var out [32]byte
	copy(out[:], h.Sum(nil))
	return out, nil
}

func copyExecutable(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()

	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		_ = os.Remove(dst)
		return err
	}
	return out.Close()
}
