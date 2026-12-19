package cli

import (
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

func rgBinaryName() string {
	if runtime.GOOS == "windows" {
		return "rg.exe"
	}
	return "rg"
}

// resolveSelfExecutable returns the resolved real path of the currently running gg binary.
func resolveSelfExecutable() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("resolve executable: %w", err)
	}
	if real, err := filepath.EvalSymlinks(exe); err == nil {
		exe = real
	}
	return filepath.Abs(exe)
}

func linkRg(ggExe, targetDir string, force bool, stdout io.Writer) error {
	if ggExe == "" {
		var err error
		ggExe, err = resolveSelfExecutable()
		if err != nil {
			return err
		}
	}
	ggDir := filepath.Dir(ggExe)
	if targetDir == "" {
		targetDir = ggDir
	} else {
		absDir, err := filepath.Abs(targetDir)
		if err != nil {
			return err
		}
		targetDir = absDir
	}

	rgName := rgBinaryName()
	rgPath := filepath.Join(targetDir, rgName)

	if samePathString(rgPath, ggExe) {
		return fmt.Errorf("refusing to link %s onto itself", rgPath)
	}

	if err := os.MkdirAll(targetDir, 0o755); err != nil {
		return fmt.Errorf("create directory %s: %w", targetDir, err)
	}

	if _, err := os.Lstat(rgPath); err == nil {
		if !isLinkedToGG(rgPath, ggExe) && !force {
			return fmt.Errorf("%s already exists and is not linked to gg (re-run with --force-rg to replace)", rgPath)
		}
		if err := os.Remove(rgPath); err != nil {
			return fmt.Errorf("remove existing %s: %w", rgPath, err)
		}
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("stat %s: %w", rgPath, err)
	}

	if runtime.GOOS == "windows" {
		if err := os.Link(ggExe, rgPath); err == nil {
			fmt.Fprintf(stdout, "linked %s -> %s (hardlink)\n", rgPath, ggExe)
		} else {
			if cerr := copyExecutable(ggExe, rgPath); cerr != nil {
				return fmt.Errorf("link/copy %s -> %s: %w", ggExe, rgPath, cerr)
			}
			fmt.Fprintf(stdout, "copied %s -> %s\n", ggExe, rgPath)
		}
	} else {
		linkTarget := ggExe
		if samePathString(targetDir, ggDir) {
			linkTarget = filepath.Base(ggExe)
		}
		if err := os.Symlink(linkTarget, rgPath); err != nil {
			return fmt.Errorf("symlink %s -> %s: %w", rgPath, linkTarget, err)
		}
		fmt.Fprintf(stdout, "linked %s -> %s\n", rgPath, linkTarget)
	}

	if active, err := exec.LookPath(rgName); err != nil {
		fmt.Fprintf(stdout, "\nNOTE: %s is not in your PATH.\n", targetDir)
		if runtime.GOOS == "windows" {
			fmt.Fprintf(stdout, "      Add %s to your User PATH to run 'rg'.\n", targetDir)
		} else {
			fmt.Fprintf(stdout, "      Add it to your shell profile: export PATH=%q\n", targetDir+":$PATH")
		}
	} else {
		activeAbs, _ := filepath.Abs(active)
		if !samePathString(activeAbs, rgPath) {
			fmt.Fprintf(stdout, "\nNOTE: PATH currently resolves '%s' to %s before %s.\n", rgName, activeAbs, rgPath)
			if runtime.GOOS == "windows" {
				fmt.Fprintf(stdout, "      Move %s earlier in your User PATH so 'rg' invokes gg.\n", targetDir)
			} else {
				fmt.Fprintf(stdout, "      Put %s earlier in PATH so 'rg' invokes gg: export PATH=%q\n", targetDir, targetDir+":$PATH")
			}
		}
	}

	return nil
}

func unlinkRg(ggExe, targetDir string, stdout io.Writer) error {
	if ggExe == "" {
		var err error
		ggExe, err = resolveSelfExecutable()
		if err != nil {
			return err
		}
	}
	if targetDir == "" {
		targetDir = filepath.Dir(ggExe)
	} else {
		absDir, err := filepath.Abs(targetDir)
		if err != nil {
			return err
		}
		targetDir = absDir
	}

	rgPath := filepath.Join(targetDir, rgBinaryName())
	if samePathString(rgPath, ggExe) {
		return fmt.Errorf("refusing to remove %s: it is the active gg executable itself", rgPath)
	}

	if _, err := os.Lstat(rgPath); err != nil {
		if os.IsNotExist(err) {
			fmt.Fprintf(stdout, "nothing to unlink: %s does not exist\n", rgPath)
			return nil
		}
		return fmt.Errorf("stat %s: %w", rgPath, err)
	}

	if !isLinkedToGG(rgPath, ggExe) {
		return fmt.Errorf("refusing to remove %s: it is not linked to gg", rgPath)
	}
	if err := os.Remove(rgPath); err != nil {
		return fmt.Errorf("remove %s: %w", rgPath, err)
	}
	fmt.Fprintf(stdout, "removed %s\n", rgPath)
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
