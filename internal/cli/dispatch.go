package cli

import (
	"io"
	"path/filepath"
	"strings"
)

// RunWithProgram executes ggrep using argv[0] multi-call dispatch unless an explicit
// leading mode flag (--grep, --find, --fd) is present in argv.
//
// Supported program basenames (case-insensitive, .exe stripped):
//   - grep         -> POSIX/GNU grep mode
//   - egrep        -> grep -E mode
//   - fgrep        -> grep -F mode
//   - find         -> POSIX/GNU find mode
//   - fd, fdfind   -> modern fd mode
//   - gg, rg, etc. -> ripgrep mode (default)
func RunWithProgram(prog string, argv []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(argv) > 0 {
		switch argv[0] {
		case "--grep":
			return runGrep(argv[1:], stdin, stdout, stderr)
		case "--find":
			return runFind(argv[1:], stdin, stdout, stderr)
		case "--fd":
			return runFd(argv[1:], stdin, stdout, stderr)
		}
	}

	base := strings.ToLower(filepath.Base(prog))
	base = strings.TrimSuffix(base, ".exe")
	switch base {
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
