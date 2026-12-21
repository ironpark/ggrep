package cli

import (
	"io"
	"path/filepath"
	"strings"

	"github.com/ironpark/ggrep/internal/index"
)

// RunWithProgram executes ggrep using explicit leading mode flags, argv[0] multi-call
// dispatch, or the configured default mode (GGREP_MODE / ~/.config/ggrep/config / "rg").
//
// Precedence:
//  1. Leading mode flag: --rg, --grep, --egrep, --fgrep, --find, --fd
//  2. Program basename (case-insensitive, .exe stripped):
//     - rg           -> ripgrep mode
//     - grep         -> POSIX/GNU grep mode
//     - egrep        -> grep -E mode
//     - fgrep        -> grep -F mode
//     - find         -> POSIX/GNU find mode
//     - fd, fdfind   -> modern fd mode
//  3. gg management commands (--cache-clear, --set-mode, --generate, --link*, --unlink*) -> ripgrep/gg
//  4. GGREP_MODE env var > config file mode (unless --no-config) > ripgrep mode ("rg")
func RunWithProgram(prog string, argv []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if code, handled := dispatchLeadingModeFlag(argv, stdin, stdout, stderr); handled {
		return code
	}

	base := strings.ToLower(filepath.Base(prog))
	base = strings.TrimSuffix(base, ".exe")
	switch base {
	case "rg":
		return runRipgrep(argv, stdin, stdout, stderr)
	case "grep", "egrep", "fgrep", "find", "fd", "fdfind":
		return dispatchByMode(base, argv, stdin, stdout, stderr)
	default:
		return dispatchDefault(argv, stdin, stdout, stderr)
	}
}

func dispatchLeadingModeFlag(argv []string, stdin io.Reader, stdout, stderr io.Writer) (int, bool) {
	if len(argv) == 0 {
		return 0, false
	}
	switch argv[0] {
	case internalBuildIndexFlag:
		return runInternalBuildIndex(argv[1:]), true
	case "--rg":
		return runRipgrep(argv[1:], stdin, stdout, stderr), true
	case "--grep":
		return runGrep(argv[1:], stdin, stdout, stderr), true
	case "--egrep":
		return dispatchByMode("egrep", argv[1:], stdin, stdout, stderr), true
	case "--fgrep":
		return dispatchByMode("fgrep", argv[1:], stdin, stdout, stderr), true
	case "--find":
		return runFind(argv[1:], stdin, stdout, stderr), true
	case "--fd":
		return runFd(argv[1:], stdin, stdout, stderr), true
	default:
		return 0, false
	}
}

func dispatchDefault(argv []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if isGGManagementCommand(argv) {
		return runRipgrep(argv, stdin, stdout, stderr)
	}
	mode := index.ResolveDefaultMode(hasNoConfigArg(argv))
	return dispatchByMode(mode, argv, stdin, stdout, stderr)
}

func dispatchByMode(mode string, argv []string, stdin io.Reader, stdout, stderr io.Writer) int {
	switch mode {
	case "grep":
		return runGrep(argv, stdin, stdout, stderr)
	case "egrep":
		args := make([]string, 0, len(argv)+1)
		args = append(args, "-E")
		args = append(args, argv...)
		return runGrep(args, stdin, stdout, stderr)
	case "fgrep":
		args := make([]string, 0, len(argv)+1)
		args = append(args, "-F")
		args = append(args, argv...)
		return runGrep(args, stdin, stdout, stderr)
	case "find":
		return runFind(argv, stdin, stdout, stderr)
	case "fd", "fdfind":
		return runFd(argv, stdin, stdout, stderr)
	default:
		return runRipgrep(argv, stdin, stdout, stderr)
	}
}

func hasNoConfigArg(argv []string) bool {
	for _, a := range argv {
		if a == "--" {
			return false
		}
		if a == "--no-config" {
			return true
		}
	}
	return false
}

// isGGManagementCommand reports whether argv invokes a gg-only management command
// (--cache-clear, --generate, --link*, --unlink*) so users cannot lock themselves out
// of management operations when default mode is set to grep/find/fd.
func isGGManagementCommand(argv []string) bool {
	if len(argv) == 0 {
		return false
	}
	if isDirectManagementFlag(argv[0]) {
		return true
	}
	if isManagementModifierFlag(argv[0]) {
		for _, a := range argv[1:] {
			if a == "--" {
				return false
			}
			if isDirectManagementFlag(a) {
				return true
			}
		}
	}
	return false
}

func isDirectManagementFlag(a string) bool {
	return a == "--cache-clear" ||
		a == "--set-mode" || strings.HasPrefix(a, "--set-mode=") ||
		a == "--generate" || strings.HasPrefix(a, "--generate=") ||
		a == "--link" || strings.HasPrefix(a, "--link=") || strings.HasPrefix(a, "--link-") ||
		a == "--unlink" || strings.HasPrefix(a, "--unlink=") || strings.HasPrefix(a, "--unlink-")
}

func isManagementModifierFlag(a string) bool {
	return a == "--cache-dir" || strings.HasPrefix(a, "--cache-dir=") ||
		a == "--force-link" || a == "--force-rg"
}
