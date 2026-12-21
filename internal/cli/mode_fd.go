package cli

import (
	"bufio"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ironpark/ggrep/internal/ignore"
	"github.com/ironpark/ggrep/internal/simdsearch"
	"github.com/ironpark/ggrep/internal/walker"
	ggregexp "github.com/ironpark/ggrep/regexp"
)

type fdSizeFilter struct {
	op    cmpKind
	bytes int64
}

type fdOwnerFilter struct {
	hasUID bool
	uid    uint32
	negUID bool
	hasGID bool
	gid    uint32
	negGID bool
}

type fdOptions struct {
	Pattern        string
	HasPattern     bool
	AndPatterns    []string
	Paths          []string
	Hidden         bool
	NoIgnore       bool
	NoIgnoreVCS    bool
	NoIgnoreParent bool
	IgnoreCase     bool
	CaseSensitive  bool
	FixedStrings   bool
	Glob           bool
	FullPath       bool
	Follow         bool
	OneFS          bool
	AbsolutePath   bool
	ListDetails    bool
	Prune          bool
	ShowErrors     bool
	BaseDirectory  string
	StripCwdPrefix string // "auto", "always", "never"
	Format         string
	IgnoreFiles    []string
	Owner          *fdOwnerFilter
	BatchSize      int
	Print0         bool
	Quiet          bool
	Color          string // "auto", "always", "never"
	MaxDepth       int    // 0 = unlimited
	MinDepth       int    // 1 default
	MaxResults     int    // 0 = unlimited
	Threads        int
	Types          map[byte]bool
	Extensions     []string
	Excludes       []string
	Sizes          []fdSizeFilter
	ChangedWithin  time.Time // zero = unset
	ChangedBefore  time.Time // zero = unset
	ExecCmd        []string  // -x per-match
	ExecBatchCmd   []string  // -X batched
	UseCache       *bool     // --cache / --no-cache (nil = consult GGREP_CACHE)
	CacheDir       string    // --cache-dir
	CacheRebuild   bool      // --cache-rebuild
	TrustIndex     bool      // --trust-index
	ShowHelp       bool
	ShowVer        bool
}

func parseFdArgs(argv []string) (fdOptions, error) {
	opts := fdOptions{
		Color:    "auto",
		MinDepth: 1,
	}

	var positionals []string
	afterDoubleDash := false

	for i := 0; i < len(argv); i++ {
		arg := argv[i]
		if afterDoubleDash || !strings.HasPrefix(arg, "-") || arg == "-" {
			positionals = append(positionals, arg)
			continue
		}
		if arg == "--" {
			afterDoubleDash = true
			continue
		}

		if strings.HasPrefix(arg, "--") {
			name := arg[2:]
			val := ""
			hasEq := false
			if eq := strings.IndexByte(name, '='); eq >= 0 {
				val = name[eq+1:]
				name = name[:eq]
				hasEq = true
			}
			nextVal := func() (string, error) {
				if hasEq {
					return val, nil
				}
				if i+1 >= len(argv) {
					return "", fmt.Errorf("option --%s requires a value", name)
				}
				i++
				return argv[i], nil
			}

			if name == "exec" || name == "exec-batch" {
				var cmd []string
				for i+1 < len(argv) {
					i++
					if argv[i] == ";" {
						break
					}
					cmd = append(cmd, argv[i])
				}
				if len(cmd) == 0 {
					return opts, fmt.Errorf("option --%s requires a command", name)
				}
				if name == "exec" {
					opts.ExecCmd = cmd
				} else {
					opts.ExecBatchCmd = cmd
				}
				continue
			}

			if err := applyFdLongFlag(&opts, name, val, hasEq, nextVal); err != nil {
				return opts, err
			}
			continue
		}

		cluster := arg[1:]
		for j := 0; j < len(cluster); j++ {
			ch := cluster[j]
			rest := cluster[j+1:]

			if ch == 'x' || ch == 'X' {
				var cmd []string
				if len(rest) > 0 {
					cmd = append(cmd, rest)
					j = len(cluster)
				}
				for i+1 < len(argv) {
					i++
					if argv[i] == ";" {
						break
					}
					cmd = append(cmd, argv[i])
				}
				if len(cmd) == 0 {
					return opts, fmt.Errorf("option -%c requires a command", ch)
				}
				if ch == 'x' {
					opts.ExecCmd = cmd
				} else {
					opts.ExecBatchCmd = cmd
				}
				break
			}

			nextVal := func() (string, error) {
				if len(rest) > 0 {
					v := rest
					j = len(cluster)
					return v, nil
				}
				if i+1 >= len(argv) {
					return "", fmt.Errorf("option -%c requires a value", ch)
				}
				i++
				return argv[i], nil
			}
			if err := applyFdShortFlag(&opts, ch, nextVal); err != nil {
				return opts, err
			}
		}
	}

	if opts.ShowHelp || opts.ShowVer {
		return opts, nil
	}

	if len(positionals) >= 1 {
		opts.Pattern = positionals[0]
		opts.HasPattern = opts.Pattern != ""
		if len(positionals) > 1 {
			opts.Paths = append(opts.Paths, positionals[1:]...)
		}
	}
	if len(opts.Paths) == 0 {
		opts.Paths = []string{"."}
	}

	return opts, nil
}

func applyFdLongFlag(o *fdOptions, name, eqVal string, hasEq bool, nextVal func() (string, error)) error {
	switch name {
	case "help":
		o.ShowHelp = true
	case "version":
		o.ShowVer = true
	case "hidden":
		o.Hidden = true
	case "no-hidden":
		o.Hidden = false
	case "no-ignore":
		o.NoIgnore = true
	case "no-ignore-vcs":
		o.NoIgnoreVCS = true
	case "no-ignore-parent":
		o.NoIgnoreParent = true
	case "and":
		v, err := nextVal()
		if err != nil {
			return err
		}
		o.AndPatterns = append(o.AndPatterns, v)
	case "unrestricted":
		o.Hidden = true
		o.NoIgnore = true
	case "ignore-case":
		o.IgnoreCase = true
		o.CaseSensitive = false
	case "case-sensitive":
		o.CaseSensitive = true
		o.IgnoreCase = false
	case "fixed-strings":
		o.FixedStrings = true
	case "glob":
		o.Glob = true
	case "full-path":
		o.FullPath = true
	case "follow":
		o.Follow = true
	case "one-file-system":
		o.OneFS = true
	case "absolute-path":
		o.AbsolutePath = true
	case "print0":
		o.Print0 = true
	case "quiet":
		o.Quiet = true
	case "color":
		v, err := nextVal()
		if err != nil {
			return err
		}
		o.Color = v
	case "type":
		v, err := nextVal()
		if err != nil {
			return err
		}
		return addFdType(o, v)
	case "extension":
		v, err := nextVal()
		if err != nil {
			return err
		}
		ext := strings.ToLower(strings.TrimPrefix(v, "."))
		o.Extensions = append(o.Extensions, ext)
	case "exclude":
		v, err := nextVal()
		if err != nil {
			return err
		}
		o.Excludes = append(o.Excludes, v)
	case "search-path":
		v, err := nextVal()
		if err != nil {
			return err
		}
		o.Paths = append(o.Paths, v)
	case "max-depth":
		v, err := nextVal()
		if err != nil {
			return err
		}
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			return fmt.Errorf("invalid --max-depth: %s", v)
		}
		o.MaxDepth = n
	case "min-depth":
		v, err := nextVal()
		if err != nil {
			return err
		}
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			return fmt.Errorf("invalid --min-depth: %s", v)
		}
		o.MinDepth = n
	case "exact-depth":
		v, err := nextVal()
		if err != nil {
			return err
		}
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			return fmt.Errorf("invalid --exact-depth: %s", v)
		}
		o.MinDepth = n
		o.MaxDepth = n
	case "size":
		v, err := nextVal()
		if err != nil {
			return err
		}
		sf, err := parseFdSize(v)
		if err != nil {
			return err
		}
		o.Sizes = append(o.Sizes, sf)
	case "changed-within":
		v, err := nextVal()
		if err != nil {
			return err
		}
		t, err := parseFdTimeBound(v, time.Now())
		if err != nil {
			return err
		}
		o.ChangedWithin = t
	case "changed-before":
		v, err := nextVal()
		if err != nil {
			return err
		}
		t, err := parseFdTimeBound(v, time.Now())
		if err != nil {
			return err
		}
		o.ChangedBefore = t
	case "max-results":
		v, err := nextVal()
		if err != nil {
			return err
		}
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			return fmt.Errorf("invalid --max-results: %s", v)
		}
		o.MaxResults = n
	case "threads":
		v, err := nextVal()
		if err != nil {
			return err
		}
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			return fmt.Errorf("invalid --threads: %s", v)
		}
		o.Threads = n
	case "strip-cwd-prefix":
		if hasEq {
			o.StripCwdPrefix = eqVal
		} else {
			o.StripCwdPrefix = "always"
		}
	case "list-details":
		o.ListDetails = true
	case "prune":
		o.Prune = true
	case "show-errors":
		o.ShowErrors = true
	case "cache":
		o.UseCache = new(true)
	case "no-cache":
		o.UseCache = new(false)
	case "cache-dir":
		v, err := nextVal()
		if err != nil {
			return err
		}
		o.CacheDir = v
	case "cache-rebuild":
		o.CacheRebuild = true
		o.UseCache = new(true)
	case "trust-index":
		o.TrustIndex = true
	case "base-directory":
		v, err := nextVal()
		if err != nil {
			return err
		}
		o.BaseDirectory = v
	case "format":
		v, err := nextVal()
		if err != nil {
			return err
		}
		o.Format = v
	case "ignore-file":
		v, err := nextVal()
		if err != nil {
			return err
		}
		o.IgnoreFiles = append(o.IgnoreFiles, v)
	case "owner":
		v, err := nextVal()
		if err != nil {
			return err
		}
		of, err := parseFdOwner(v)
		if err != nil {
			return err
		}
		o.Owner = of
	case "batch-size":
		v, err := nextVal()
		if err != nil {
			return err
		}
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			return fmt.Errorf("invalid --batch-size: %s", v)
		}
		o.BatchSize = n
	default:
		return fmt.Errorf("unrecognized fd option --%s", name)
	}
	return nil
}

func applyFdShortFlag(o *fdOptions, ch byte, nextVal func() (string, error)) error {
	switch ch {
	case 'h':
		o.ShowHelp = true
	case 'V':
		o.ShowVer = true
	case 'H':
		o.Hidden = true
	case 'I':
		o.NoIgnore = true
	case 'u':
		o.Hidden = true
		o.NoIgnore = true
	case 'i':
		o.IgnoreCase = true
		o.CaseSensitive = false
	case 's':
		o.CaseSensitive = true
		o.IgnoreCase = false
	case 'F':
		o.FixedStrings = true
	case 'g':
		o.Glob = true
	case 'p':
		o.FullPath = true
	case 'L':
		o.Follow = true
	case 'a':
		o.AbsolutePath = true
	case 'l':
		o.ListDetails = true
	case '0':
		o.Print0 = true
	case 'q':
		o.Quiet = true
	case '1':
		o.MaxResults = 1
	case 'c':
		v, err := nextVal()
		if err != nil {
			return err
		}
		o.Color = v
	case 't':
		v, err := nextVal()
		if err != nil {
			return err
		}
		return addFdType(o, v)
	case 'e':
		v, err := nextVal()
		if err != nil {
			return err
		}
		o.Extensions = append(o.Extensions, strings.ToLower(strings.TrimPrefix(v, ".")))
	case 'E':
		v, err := nextVal()
		if err != nil {
			return err
		}
		o.Excludes = append(o.Excludes, v)
	case 'd':
		v, err := nextVal()
		if err != nil {
			return err
		}
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			return fmt.Errorf("invalid -d: %s", v)
		}
		o.MaxDepth = n
	case 'S':
		v, err := nextVal()
		if err != nil {
			return err
		}
		sf, err := parseFdSize(v)
		if err != nil {
			return err
		}
		o.Sizes = append(o.Sizes, sf)
	case 'j':
		v, err := nextVal()
		if err != nil {
			return err
		}
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			return fmt.Errorf("invalid -j: %s", v)
		}
		o.Threads = n
	default:
		return fmt.Errorf("invalid fd option -%c", ch)
	}
	return nil
}

func addFdType(o *fdOptions, v string) error {
	if o.Types == nil {
		o.Types = make(map[byte]bool, 4)
	}
	switch strings.ToLower(v) {
	case "f", "file":
		o.Types['f'] = true
	case "d", "dir", "directory":
		o.Types['d'] = true
	case "l", "symlink":
		o.Types['l'] = true
	case "x", "executable":
		o.Types['x'] = true
	case "e", "empty":
		o.Types['e'] = true
	case "s", "socket":
		o.Types['s'] = true
	case "p", "pipe":
		o.Types['p'] = true
	default:
		return fmt.Errorf("invalid --type %q (expected f, d, l, x, e, s, p)", v)
	}
	return nil
}

func parseFdSize(s string) (fdSizeFilter, error) {
	if s == "" {
		return fdSizeFilter{}, fmt.Errorf("empty --size value")
	}
	op := cmpEq
	if s[0] == '+' {
		op = cmpGt
		s = s[1:]
	} else if s[0] == '-' {
		op = cmpLt
		s = s[1:]
	}
	sLower := strings.ToLower(s)
	var mult int64 = 1
	numStr := sLower
	suffixes := []struct {
		sfx  string
		mult int64
	}{
		{"ti", 1 << 40},
		{"gi", 1 << 30},
		{"mi", 1 << 20},
		{"ki", 1 << 10},
		{"tb", 1_000_000_000_000},
		{"gb", 1_000_000_000},
		{"mb", 1_000_000},
		{"kb", 1_000},
		{"t", 1_000_000_000_000},
		{"g", 1_000_000_000},
		{"m", 1_000_000},
		{"k", 1_000},
		{"b", 1},
	}
	for _, item := range suffixes {
		if strings.HasSuffix(sLower, item.sfx) {
			numStr = strings.TrimSuffix(sLower, item.sfx)
			mult = item.mult
			break
		}
	}
	n, err := strconv.ParseInt(numStr, 10, 64)
	if err != nil || n < 0 {
		return fdSizeFilter{}, fmt.Errorf("invalid --size value %q", s)
	}
	return fdSizeFilter{op: op, bytes: n * mult}, nil
}

func parseFdTimeBound(s string, now time.Time) (time.Time, error) {
	// Try ISO date/datetime formats first.
	for _, layout := range []string{time.RFC3339, "2006-01-02 15:04:05", "2006-01-02"} {
		if t, err := time.ParseInLocation(layout, s, time.Local); err == nil {
			return t, nil
		}
	}
	// Try Go/fd duration shorthands: 10s, 5min, 2h, 7d, 2w
	low := strings.ToLower(strings.TrimSpace(s))
	var d time.Duration
	switch {
	case strings.HasSuffix(low, "min"):
		n, err := strconv.ParseFloat(strings.TrimSuffix(low, "min"), 64)
		if err != nil {
			return time.Time{}, fmt.Errorf("invalid duration %q", s)
		}
		d = time.Duration(n * float64(time.Minute))
	case strings.HasSuffix(low, "sec"):
		n, err := strconv.ParseFloat(strings.TrimSuffix(low, "sec"), 64)
		if err != nil {
			return time.Time{}, fmt.Errorf("invalid duration %q", s)
		}
		d = time.Duration(n * float64(time.Second))
	case strings.HasSuffix(low, "d"):
		n, err := strconv.ParseFloat(strings.TrimSuffix(low, "d"), 64)
		if err != nil {
			return time.Time{}, fmt.Errorf("invalid duration %q", s)
		}
		d = time.Duration(n * float64(24*time.Hour))
	case strings.HasSuffix(low, "w"):
		n, err := strconv.ParseFloat(strings.TrimSuffix(low, "w"), 64)
		if err != nil {
			return time.Time{}, fmt.Errorf("invalid duration %q", s)
		}
		d = time.Duration(n * float64(7*24*time.Hour))
	default:
		parsed, err := time.ParseDuration(low)
		if err != nil {
			return time.Time{}, fmt.Errorf("invalid time/duration %q", s)
		}
		d = parsed
	}
	return now.Add(-d), nil
}

func runFd(argv []string, _ io.Reader, stdout, stderr io.Writer) int {
	opts, err := parseFdArgs(argv)
	if err != nil {
		fmt.Fprintf(stderr, "gg --fd: %v\n", err)
		return 1
	}
	if opts.ShowHelp {
		fmt.Fprint(stdout, fdHelpText)
		return 0
	}
	if opts.ShowVer {
		fmt.Fprintf(stdout, "gg --fd %s (ggrep, %s, Go %s)\n", resolvedVersion(), simdsearch.SIMDBackend, runtime.Version())
		return 0
	}

	buildPatternMatcher := func(pat string) (func(string) bool, error) {
		pci := opts.IgnoreCase
		if !opts.IgnoreCase && !opts.CaseSensitive {
			hasUpper := false
			for i := 0; i < len(pat); i++ {
				if pat[i] >= 'A' && pat[i] <= 'Z' {
					hasUpper = true
					break
				}
			}
			pci = !hasUpper
		}
		if opts.FixedStrings {
			needle := pat
			if pci {
				needle = strings.ToLower(needle)
				return func(s string) bool { return strings.Contains(strings.ToLower(s), needle) }, nil
			}
			return func(s string) bool { return strings.Contains(s, needle) }, nil
		}
		if opts.Glob {
			p := pat
			if p == "*" {
				return nil, nil
			}
			return func(s string) bool { return fnmatchGlob(p, s, pci) }, nil
		}
		if pat == "" || pat == "." || pat == ".*" {
			if pat == "." {
				return func(s string) bool { return len(s) > 0 && (len(s) > 1 || s[0] != '\n') }, nil
			}
			return nil, nil
		}
		p := pat
		if pci {
			p = "(?i)" + p
		}
		re, err := ggregexp.Compile(p)
		if err != nil {
			return nil, err
		}
		return func(s string) bool { return re.MatchString(s) }, nil
	}

	var matchers []func(string) bool
	if opts.HasPattern {
		fn, err := buildPatternMatcher(opts.Pattern)
		if err != nil {
			fmt.Fprintf(stderr, "gg --fd: invalid pattern %q: %v\n", opts.Pattern, err)
			return 1
		}
		if fn != nil {
			matchers = append(matchers, fn)
		}
	}
	for _, ap := range opts.AndPatterns {
		fn, err := buildPatternMatcher(ap)
		if err != nil {
			fmt.Fprintf(stderr, "gg --fd: invalid --and pattern %q: %v\n", ap, err)
			return 1
		}
		if fn != nil {
			matchers = append(matchers, fn)
		}
	}
	var matchFn func(string) bool
	switch len(matchers) {
	case 0:
		matchFn = nil
	case 1:
		matchFn = matchers[0]
	default:
		matchFn = func(s string) bool {
			for _, fn := range matchers {
				if !fn(s) {
					return false
				}
			}
			return true
		}
	}

	var excludeFilter *ignore.CLIGlobFilter
	if len(opts.Excludes) > 0 {
		var negs []string
		for _, e := range opts.Excludes {
			negs = append(negs, "!"+e)
		}
		excludeFilter = ignore.NewCLIGlobFilter(negs, nil, nil, false)
	}

	useColor := false
	switch opts.Color {
	case "always":
		useColor = true
	case "auto":
		useColor = isTTY(stdout) && !opts.Print0 && len(opts.ExecCmd) == 0 && len(opts.ExecBatchCmd) == 0
	}

	threads := opts.Threads
	if threads <= 0 {
		threads = runtime.GOMAXPROCS(0)
	}

	type fdDirJob struct {
		diskPath    string
		displayPath string
		depth       int
		scope       *ignore.Scope
		inGitRepo   bool
		rootDev     uint64
		hasRootDev  bool
	}

	type fdWorkerDeque struct {
		mu   sync.Mutex
		jobs []fdDirJob
		_pad [40]byte // avoid false sharing across worker deques
	}
	deques := make([]fdWorkerDeque, threads)
	var pending atomic.Int64
	var idleWorkers atomic.Int64
	wakeup := make(chan struct{}, threads)
	doneCh := make(chan struct{})
	var closeDoneOnce sync.Once
	closeDone := func() {
		closeDoneOnce.Do(func() { close(doneCh) })
	}
	var stop atomic.Bool
	var matchCount atomic.Int64
	var hadError atomic.Bool
	var visitedDirs sync.Map // canonical dir path -> struct{} when opts.Follow is true

	bw := bufio.NewWriterSize(stdout, 64*1024)
	var outMu sync.Mutex
	var execBatchPaths []string
	var execWg sync.WaitGroup
	execSem := make(chan struct{}, threads)

	triggerStop := func() {
		stop.Store(true)
		closeDone()
	}

	signalWake := func() {
		if idleWorkers.Load() > 0 {
			select {
			case wakeup <- struct{}{}:
			default:
			}
		}
	}

	emitMatch := func(diskPath, displayPath string, mode fs.FileMode, fi os.FileInfo) {
		if opts.MaxResults > 0 {
			n := matchCount.Add(1)
			if int(n) > opts.MaxResults {
				triggerStop()
				return
			}
			if int(n) == opts.MaxResults {
				triggerStop()
			}
		} else {
			matchCount.Add(1)
		}

		if opts.Quiet {
			triggerStop()
			return
		}

		outPath := displayPath
		if opts.AbsolutePath {
			outPath = diskPath
		}

		if len(opts.ExecCmd) > 0 {
			execWg.Add(1)
			execSem <- struct{}{}
			go func(p string) {
				defer execWg.Done()
				defer func() { <-execSem }()
				argv := expandFdPlaceholders(opts.ExecCmd[1:], p)
				c := exec.Command(opts.ExecCmd[0], argv...)
				if opts.BaseDirectory != "" {
					c.Dir = opts.BaseDirectory
				}
				out, err := c.CombinedOutput()
				if len(out) > 0 {
					outMu.Lock()
					_, _ = bw.Write(out)
					outMu.Unlock()
				}
				if err != nil {
					hadError.Store(true)
				}
			}(outPath)
			return
		}

		if len(opts.ExecBatchCmd) > 0 {
			outMu.Lock()
			execBatchPaths = append(execBatchPaths, outPath)
			outMu.Unlock()
			return
		}

		if opts.Format != "" {
			formatted := expandFdPlaceholders([]string{opts.Format}, outPath)[0]
			outMu.Lock()
			_, _ = bw.WriteString(formatted)
			if opts.Print0 {
				_ = bw.WriteByte(0)
			} else {
				_ = bw.WriteByte('\n')
			}
			outMu.Unlock()
			return
		}

		if opts.ListDetails && fi != nil {
			es := extractExtStat(fi)
			uname := lookupUserName(es.UID)
			gname := lookupGroupName(es.GID)
			mt := fi.ModTime().Format("Jan _2 15:04")
			line := fmt.Sprintf("%s %3d %-8s %-8s %8d %s %s",
				fi.Mode().String(), es.Nlink, uname, gname, fi.Size(), mt, outPath)
			if fi.Mode()&fs.ModeSymlink != 0 {
				if target, err := os.Readlink(diskPath); err == nil {
					line += " -> " + target
				}
			}
			outMu.Lock()
			_, _ = bw.WriteString(line)
			if opts.Print0 {
				_ = bw.WriteByte(0)
			} else {
				_ = bw.WriteByte('\n')
			}
			outMu.Unlock()
			return
		}

		outMu.Lock()
		if useColor && mode.IsDir() {
			_, _ = bw.WriteString("\x1b[1;34m")
			_, _ = bw.WriteString(outPath)
			_, _ = bw.WriteString("\x1b[0m")
		} else if useColor && mode&fs.ModeSymlink != 0 {
			_, _ = bw.WriteString("\x1b[36m")
			_, _ = bw.WriteString(outPath)
			_, _ = bw.WriteString("\x1b[0m")
		} else {
			_, _ = bw.WriteString(outPath)
		}
		if opts.Print0 {
			_ = bw.WriteByte(0)
		} else {
			_ = bw.WriteByte('\n')
		}
		outMu.Unlock()
	}

	fastPrint := opts.MaxResults == 0 && !opts.Quiet && len(opts.ExecCmd) == 0 && len(opts.ExecBatchCmd) == 0
	typeNeedsInfo := opts.Types != nil && (opts.Types['x'] || opts.Types['e'])
	needInfo := opts.ListDetails || opts.Owner != nil || len(opts.Sizes) > 0 ||
		!opts.ChangedWithin.IsZero() || !opts.ChangedBefore.IsZero() ||
		typeNeedsInfo
	needChildDiskAlways := opts.AbsolutePath || needInfo || opts.Follow
	pathSep := string(filepath.Separator)

	writeFormatted := func(dst *strings.Builder, diskPath, displayPath string, mode fs.FileMode, fi os.FileInfo) {
		outPath := displayPath
		if opts.AbsolutePath {
			outPath = diskPath
		}
		if opts.Format != "" {
			dst.WriteString(expandFdPlaceholders([]string{opts.Format}, outPath)[0])
		} else if opts.ListDetails && fi != nil {
			es := extractExtStat(fi)
			uname := lookupUserName(es.UID)
			gname := lookupGroupName(es.GID)
			mt := fi.ModTime().Format("Jan _2 15:04")
			fmt.Fprintf(dst, "%s %3d %-8s %-8s %8d %s %s",
				fi.Mode().String(), es.Nlink, uname, gname, fi.Size(), mt, outPath)
			if fi.Mode()&fs.ModeSymlink != 0 {
				if target, err := os.Readlink(diskPath); err == nil {
					dst.WriteString(" -> ")
					dst.WriteString(target)
				}
			}
		} else if useColor && mode.IsDir() {
			dst.WriteString("\x1b[1;34m")
			dst.WriteString(outPath)
			dst.WriteString("\x1b[0m")
		} else if useColor && mode&fs.ModeSymlink != 0 {
			dst.WriteString("\x1b[36m")
			dst.WriteString(outPath)
			dst.WriteString("\x1b[0m")
		} else {
			dst.WriteString(outPath)
		}
		if opts.Print0 {
			dst.WriteByte(0)
		} else {
			dst.WriteByte('\n')
		}
	}

	// Fast path: serve from shared persistent mmap index (--cache or GGREP_CACHE=1).
	if tryRunFdWithCache(
		opts,
		matchFn,
		excludeFilter,
		threads,
		fastPrint,
		typeNeedsInfo,
		needInfo,
		needChildDiskAlways,
		&stop,
		bw,
		&outMu,
		writeFormatted,
		emitMatch,
	) {
		execWg.Wait()
		if len(opts.ExecBatchCmd) > 0 && len(execBatchPaths) > 0 {
			chunk := opts.BatchSize
			if chunk <= 0 {
				chunk = len(execBatchPaths)
			}
			for start := 0; start < len(execBatchPaths); start += chunk {
				end := min(start+chunk, len(execBatchPaths))
				argv := expandFdBatchPlaceholders(opts.ExecBatchCmd[1:], execBatchPaths[start:end])
				c := exec.Command(opts.ExecBatchCmd[0], argv...)
				if opts.BaseDirectory != "" {
					c.Dir = opts.BaseDirectory
				}
				c.Stdout = bw
				c.Stderr = stderr
				if err := c.Run(); err != nil {
					hadError.Store(true)
				}
			}
		}
		_ = bw.Flush()
		if opts.Quiet {
			if matchCount.Load() > 0 {
				return 0
			}
			return 1
		}
		if hadError.Load() {
			return 1
		}
		return 0
	}

	var globalScope *ignore.Scope
	if !opts.NoIgnore && !opts.NoIgnoreVCS {
		if rules := ignore.LoadGlobalGitignore(false); len(rules) > 0 {
			globalScope = ignore.NewScope(nil, "", rules)
		}
	}
	for _, igf := range opts.IgnoreFiles {
		if rules, rerr := ignore.ParseFile(igf, false); rerr == nil && len(rules) > 0 {
			globalScope = ignore.NewScope(globalScope, "", rules)
		}
	}

	baseAbs := ""
	if opts.BaseDirectory != "" {
		a, err := filepath.Abs(opts.BaseDirectory)
		if err != nil {
			fmt.Fprintf(stderr, "gg --fd: --base-directory %s: %v\n", opts.BaseDirectory, err)
			return 1
		}
		baseAbs = a
	}

	for _, root := range opts.Paths {
		diskRoot := root
		if baseAbs != "" && !filepath.IsAbs(root) {
			diskRoot = filepath.Join(baseAbs, root)
		}
		fi, serr := os.Stat(diskRoot)
		if serr != nil {
			fmt.Fprintf(stderr, "gg --fd: %s: %v\n", root, serr)
			hadError.Store(true)
			continue
		}
		if !fi.IsDir() {
			continue
		}
		absRoot := diskRoot
		if a, err := filepath.Abs(diskRoot); err == nil {
			absRoot = a
		}
		if opts.Follow {
			if realRoot, rerr := filepath.EvalSymlinks(absRoot); rerr == nil {
				visitedDirs.Store(realRoot, struct{}{})
			}
		}
		var rootDev uint64
		var hasRootDev bool
		if opts.OneFS {
			rootDev, hasRootDev = walker.DeviceID(absRoot, fi)
		}
		rootScope := globalScope
		inGit := false
		if !opts.NoIgnore {
			rootScope, inGit = loadFdAncestorScope(absRoot, globalScope, opts.NoIgnoreVCS, opts.NoIgnoreParent)
		}
		display := root
		if root == "." {
			if opts.StripCwdPrefix == "never" {
				display = "."
			} else {
				display = ""
			}
		} else {
			display = strings.TrimRight(root, "/\\")
		}
		pending.Add(1)
		deques[0].jobs = append(deques[0].jobs, fdDirJob{
			diskPath:    absRoot,
			displayPath: display,
			depth:       0,
			scope:       rootScope,
			inGitRepo:   inGit,
			rootDev:     rootDev,
			hasRootDev:  hasRootDev,
		})
	}

	// stealOne steals the shallowest (FIFO front) job from another worker's deque.
	stealOne := func(self int) (fdDirJob, bool) {
		for off := 1; off < threads; off++ {
			victim := (self + off) % threads
			d := &deques[victim]
			d.mu.Lock()
			if len(d.jobs) > 0 {
				j := d.jobs[0]
				// Shift slice head; reset backing array when empty to avoid unbounded growth.
				copy(d.jobs, d.jobs[1:])
				d.jobs = d.jobs[:len(d.jobs)-1]
				d.mu.Unlock()
				return j, true
			}
			d.mu.Unlock()
		}
		return fdDirJob{}, false
	}

	var wg sync.WaitGroup
	if pending.Load() > 0 {
		for wid := range threads {
			wg.Add(1)
			go func(id int) {
				defer wg.Done()
				myDeque := &deques[id]
				var slab walker.DirSlab
				var localOut strings.Builder
				localOut.Grow(32 * 1024)
				flushLocal := func() {
					if localOut.Len() > 0 {
						outMu.Lock()
						_, _ = bw.WriteString(localOut.String())
						outMu.Unlock()
						localOut.Reset()
					}
				}
				defer flushLocal()

				pushChild := func(j fdDirJob) {
					pending.Add(1)
					myDeque.mu.Lock()
					myDeque.jobs = append(myDeque.jobs, j)
					myDeque.mu.Unlock()
					signalWake()
				}

				popLocal := func() (fdDirJob, bool) {
					myDeque.mu.Lock()
					n := len(myDeque.jobs)
					if n == 0 {
						myDeque.mu.Unlock()
						return fdDirJob{}, false
					}
					j := myDeque.jobs[n-1]
					myDeque.jobs = myDeque.jobs[:n-1]
					myDeque.mu.Unlock()
					return j, true
				}

				for !stop.Load() {
					job, ok := popLocal()
					if !ok {
						job, ok = stealOne(id)
					}
					if !ok {
						flushLocal()
						idleWorkers.Add(1)
						// Double-check after advertising idle state to guarantee zero missed wakeups.
						if job, ok = popLocal(); !ok {
							job, ok = stealOne(id)
						}
						if ok {
							idleWorkers.Add(-1)
						} else if pending.Load() == 0 || stop.Load() {
							idleWorkers.Add(-1)
							closeDone()
							return
						} else {
							select {
							case <-wakeup:
								idleWorkers.Add(-1)
								continue
							case <-doneCh:
								idleWorkers.Add(-1)
								return
							}
						}
					}

					func() {
						defer func() {
							if pending.Add(-1) == 0 {
								closeDone()
							}
						}()
						if stop.Load() {
							return
						}

						nEntries, err := slab.ReadDir(job.diskPath)
						if err != nil {
							fmt.Fprintf(stderr, "gg --fd: %s: %v\n", job.diskPath, err)
							hadError.Store(true)
							return
						}

					diskPrefix := job.diskPath
					if !strings.HasSuffix(diskPrefix, pathSep) && !strings.HasSuffix(diskPrefix, "/") {
						diskPrefix += pathSep
					}
					dispPrefix := ""
					if job.displayPath != "" {
						dispPrefix = job.displayPath + pathSep
					}

					scope := job.scope
					inGit := job.inGitRepo
					if !opts.NoIgnore {
						// Detect ignore files from slab entries without extra ENOENT syscalls.
						var hasGitignore, hasIgnore, hasFdignore bool
						for ei := range nEntries {
							n := slab.Name(ei)
							if len(n) == 0 || n[0] != '.' {
								continue
							}
							switch n {
							case ".git":
								if !opts.NoIgnoreVCS {
									inGit = true
								}
							case ".gitignore":
								hasGitignore = true
							case ".ignore":
								hasIgnore = true
							case ".fdignore":
								hasFdignore = true
							}
						}
						if (hasGitignore && !opts.NoIgnoreVCS && inGit) || hasIgnore || hasFdignore {
							var dirRules []ignore.Rule
							if hasGitignore && !opts.NoIgnoreVCS && inGit {
								if r, rerr := ignore.ParseFile(diskPrefix+".gitignore", false); rerr == nil {
									dirRules = append(dirRules, r...)
								}
							}
							if hasIgnore {
								if r, rerr := ignore.ParseFile(diskPrefix+".ignore", false); rerr == nil {
									dirRules = append(dirRules, r...)
								}
							}
							if hasFdignore {
								if r, rerr := ignore.ParseFile(diskPrefix+".fdignore", false); rerr == nil {
									dirRules = append(dirRules, r...)
								}
							}
							if len(dirRules) > 0 {
								scope = ignore.NewScope(scope, job.diskPath, dirRules)
							}
						}
					}

					nextDepth := job.depth + 1
					for ei := range nEntries {
						if stop.Load() {
							break
						}
						name := slab.Name(ei)
						if len(name) == 0 {
							continue
						}
						isDot := name[0] == '.' || slab.Hidden(ei)
						if !opts.Hidden && isDot && (scope == nil || name == ".git") {
							continue
						}

						dType, typeKnown := slab.FileMode(ei)
						var childDisk string
						var fi os.FileInfo
						if !typeKnown {
							childDisk = diskPrefix + name
							if lfi, lerr := os.Lstat(childDisk); lerr == nil {
								fi = lfi
								dType = lfi.Mode()
							}
						}
						isLink := dType&fs.ModeSymlink != 0
						isDir := dType.IsDir()

						if opts.Follow && isLink {
							if childDisk == "" {
								childDisk = diskPrefix + name
							}
							if sfi, serr := os.Stat(childDisk); serr == nil {
								fi = sfi
								isDir = sfi.IsDir()
								dType = sfi.Mode()
							}
						}

						// Apply .gitignore / .ignore / .fdignore once (also handles hidden whitelists like !.gitignore).
						if scope != nil {
							igRes := scope.MatchSplit(job.diskPath, name, isDir)
							if igRes == ignore.Ignored {
								continue
							}
							if !opts.Hidden && isDot && igRes != ignore.Whitelisted {
								continue
							}
						} else if !opts.Hidden && isDot {
							continue
						}

						var childDisplay string
						if dispPrefix == "" {
							childDisplay = name
						} else {
							childDisplay = dispPrefix + name
						}

						// Apply --exclude
						if excludeFilter != nil {
							if excludeFilter.Match(filepath.ToSlash(childDisplay), name, isDir) == ignore.Ignored {
								continue
							}
						}

						// Evaluate match before deciding whether to prune directory descent when --prune is set.
						matchedEntry := false
						if nextDepth >= opts.MinDepth {
							ok := true
							if len(opts.Extensions) > 0 {
								if isDir {
									ok = false
								} else {
									dot := strings.LastIndexByte(name, '.')
									if dot < 0 || dot == len(name)-1 {
										ok = false
									} else {
										ext := name[dot+1:]
										matchedExt := false
										for _, want := range opts.Extensions {
											if strings.EqualFold(ext, want) {
												matchedExt = true
												break
											}
										}
										ok = matchedExt
									}
								}
							}
							if ok && opts.Types != nil && !typeNeedsInfo {
								ok = matchFdType("", name, dType, nil, opts.Types)
							}
							if ok && matchFn != nil {
								target := name
								if opts.FullPath {
									target = filepath.ToSlash(childDisplay)
								}
								ok = matchFn(target)
							}
							if ok && needInfo && fi == nil {
								if childDisk == "" {
									childDisk = diskPrefix + name
								}
								if opts.Follow && isLink {
									fi, _ = os.Stat(childDisk)
								} else {
									fi, _ = os.Lstat(childDisk)
								}
							}
							if ok && typeNeedsInfo {
								if childDisk == "" {
									childDisk = diskPrefix + name
								}
								ok = matchFdType(childDisk, name, dType, fi, opts.Types)
							}
							if ok && opts.Owner != nil {
								if fi == nil {
									ok = false
								} else {
									ok = matchFdOwner(extractExtStat(fi), opts.Owner)
								}
							}
							if ok && len(opts.Sizes) > 0 {
								if fi == nil || fi.IsDir() {
									ok = false
								} else {
									sz := fi.Size()
									for _, sf := range opts.Sizes {
										if !compareInt64(sz, sf.op, sf.bytes) {
											ok = false
											break
										}
									}
								}
							}
							if ok && !opts.ChangedWithin.IsZero() && (fi == nil || fi.ModTime().Before(opts.ChangedWithin)) {
								ok = false
							}
							if ok && !opts.ChangedBefore.IsZero() && (fi == nil || fi.ModTime().After(opts.ChangedBefore)) {
								ok = false
							}
							if ok {
								matchedEntry = true
								if needChildDiskAlways && childDisk == "" {
									childDisk = diskPrefix + name
								}
								if fastPrint {
									writeFormatted(&localOut, childDisk, childDisplay, dType, fi)
								} else {
									if childDisk == "" {
										childDisk = diskPrefix + name
									}
									ownedDisp := childDisplay
									if dispPrefix == "" {
										ownedDisp = strings.Clone(name)
									}
									emitMatch(childDisk, ownedDisp, dType, fi)
								}
							}
						}

						// Recurse into directories unless --prune matched this directory.
						if isDir && !(opts.Prune && matchedEntry) && (opts.MaxDepth == 0 || nextDepth < opts.MaxDepth) {
							if childDisk == "" {
								childDisk = diskPrefix + name
							}
							okDescend := true
							if opts.Follow {
								if realDir, rerr := filepath.EvalSymlinks(childDisk); rerr == nil {
									if _, loaded := visitedDirs.LoadOrStore(realDir, struct{}{}); loaded {
										okDescend = false
									}
								}
							}
							if okDescend && opts.OneFS && job.hasRootDev {
								if fi == nil {
									fi, _ = os.Lstat(childDisk)
								}
								if dev, ok := walker.DeviceID(childDisk, fi); ok && dev != job.rootDev {
									okDescend = false
								}
							}
							if okDescend {
								ownedDisp := childDisplay
								if dispPrefix == "" {
									ownedDisp = strings.Clone(name)
								}
								pushChild(fdDirJob{
									diskPath:    childDisk,
									displayPath: ownedDisp,
									depth:       nextDepth,
									scope:       scope,
									inGitRepo:   inGit,
									rootDev:     job.rootDev,
									hasRootDev:  job.hasRootDev,
								})
							}
						}
					}

						if localOut.Len() >= 24*1024 {
							flushLocal()
						}
					}()
				}
			}(wid)
		}
	}

	wg.Wait()
	execWg.Wait()

	if len(opts.ExecBatchCmd) > 0 && len(execBatchPaths) > 0 {
		chunk := opts.BatchSize
		if chunk <= 0 {
			chunk = len(execBatchPaths)
		}
		for start := 0; start < len(execBatchPaths); start += chunk {
			end := min(start+chunk, len(execBatchPaths))
			argv := expandFdBatchPlaceholders(opts.ExecBatchCmd[1:], execBatchPaths[start:end])
			c := exec.Command(opts.ExecBatchCmd[0], argv...)
			if opts.BaseDirectory != "" {
				c.Dir = opts.BaseDirectory
			}
			c.Stdout = bw
			c.Stderr = stderr
			if err := c.Run(); err != nil {
				hadError.Store(true)
			}
		}
	}

	_ = bw.Flush()

	if opts.Quiet {
		if matchCount.Load() > 0 {
			return 0
		}
		return 1
	}
	if hadError.Load() {
		return 1
	}
	return 0
}

// loadFdAncestorScope walks ancestor directories strictly above root to detect git
// repository membership and load parent .gitignore / .git/info/exclude / .ignore / .fdignore
// rules in outer-to-inner order (matching sharkdp/fd).
func loadFdAncestorScope(root string, base *ignore.Scope, noIgnoreVCS, noIgnoreParent bool) (*ignore.Scope, bool) {
	abs, err := filepath.Abs(root)
	if err != nil {
		return base, false
	}
	// Collect ancestors strictly above abs (innermost first), and find nearest .git.
	var ancestors []string
	gitRootIdx := -1
	if !noIgnoreVCS {
		if _, err := os.Lstat(filepath.Join(abs, ".git")); err == nil {
			gitRootIdx = -2 // root itself is the git root
		}
	}
	cur := filepath.Dir(abs)
	for cur != abs {
		ancestors = append(ancestors, cur)
		if !noIgnoreVCS && gitRootIdx == -1 {
			if _, err := os.Lstat(filepath.Join(cur, ".git")); err == nil {
				gitRootIdx = len(ancestors) - 1
			}
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		cur = parent
	}

	inGit := gitRootIdx != -1
	if noIgnoreParent || len(ancestors) == 0 {
		// Still load .git/info/exclude if root itself is the git root.
		if !noIgnoreVCS && gitRootIdx == -2 {
			if r, err := ignore.ParseFile(filepath.Join(abs, ".git", "info", "exclude"), false); err == nil && len(r) > 0 {
				base = ignore.NewScope(base, abs, r)
			}
		}
		return base, inGit
	}

	scope := base
	// Walk outermost -> innermost
	for i := len(ancestors) - 1; i >= 0; i-- {
		dir := ancestors[i]
		var rules []ignore.Rule
		if !noIgnoreVCS && gitRootIdx >= 0 && i == gitRootIdx {
			if r, err := ignore.ParseFile(filepath.Join(dir, ".git", "info", "exclude"), false); err == nil {
				rules = append(rules, r...)
			}
		}
		if !noIgnoreVCS && gitRootIdx >= 0 && i <= gitRootIdx {
			if r, err := ignore.ParseFile(filepath.Join(dir, ".gitignore"), false); err == nil {
				rules = append(rules, r...)
			}
		}
		for _, igName := range []string{".ignore", ".fdignore"} {
			if r, err := ignore.ParseFile(filepath.Join(dir, igName), false); err == nil {
				rules = append(rules, r...)
			}
		}
		if len(rules) > 0 {
			scope = ignore.NewScope(scope, dir, rules)
		}
	}
	if !noIgnoreVCS && gitRootIdx == -2 {
		if r, err := ignore.ParseFile(filepath.Join(abs, ".git", "info", "exclude"), false); err == nil && len(r) > 0 {
			scope = ignore.NewScope(scope, abs, r)
		}
	}
	return scope, inGit
}

func matchFdType(path, name string, mode fs.FileMode, fi os.FileInfo, allowed map[byte]bool) bool {
	// Base entry kinds (f, d, l, s, p) are ORed; modifier kinds (x, e) are ANDed with them (matching fd).
	hasBase := allowed['f'] || allowed['d'] || allowed['l'] || allowed['s'] || allowed['p']
	if hasBase {
		baseOK := (allowed['l'] && mode&fs.ModeSymlink != 0) ||
			(allowed['d'] && mode.IsDir()) ||
			(allowed['f'] && mode.IsRegular()) ||
			(allowed['s'] && mode&fs.ModeSocket != 0) ||
			(allowed['p'] && mode&fs.ModeNamedPipe != 0)
		if !baseOK {
			return false
		}
	}
	if allowed['x'] {
		if fi == nil || fi.IsDir() {
			return false
		}
		if runtime.GOOS == "windows" {
			ext := strings.ToLower(filepath.Ext(name))
			if ext != ".exe" && ext != ".bat" && ext != ".cmd" && ext != ".ps1" {
				return false
			}
		} else if fi.Mode().Perm()&0o111 == 0 {
			return false
		}
	}
	if allowed['e'] {
		if fi == nil {
			return false
		}
		if fi.IsDir() {
			f, err := os.Open(path)
			if err != nil {
				return false
			}
			names, rerr := f.Readdirnames(1)
			_ = f.Close()
			if len(names) != 0 || (rerr != nil && rerr != io.EOF) {
				return false
			}
		} else if !fi.Mode().IsRegular() || fi.Size() != 0 {
			return false
		}
	}
	return true
}

// expandFdPlaceholders replaces fd command placeholders:
// {} = path, {/} = basename, {//} = parent dir, {.} = path without ext, {/.} = basename without ext.
func expandFdPlaceholders(tmpl []string, path string) []string {
	base := filepath.Base(path)
	dir := filepath.Dir(path)
	ext := filepath.Ext(path)
	noExt := strings.TrimSuffix(path, ext)
	baseNoExt := strings.TrimSuffix(base, filepath.Ext(base))

	hasPlaceholder := false
	out := make([]string, len(tmpl))
	for i, a := range tmpl {
		r := a
		if strings.Contains(r, "{") {
			r = strings.ReplaceAll(r, "{/.}", baseNoExt)
			r = strings.ReplaceAll(r, "{//}", dir)
			r = strings.ReplaceAll(r, "{/}", base)
			r = strings.ReplaceAll(r, "{.}", noExt)
			r = strings.ReplaceAll(r, "{}", path)
			if r != a {
				hasPlaceholder = true
			}
		}
		out[i] = r
	}
	if !hasPlaceholder {
		out = append(out, path)
	}
	return out
}

func expandFdBatchPlaceholders(tmpl []string, paths []string) []string {
	var out []string
	hasPlaceholder := false
	for _, a := range tmpl {
		if strings.Contains(a, "{") {
			hasPlaceholder = true
			for _, p := range paths {
				out = append(out, expandFdPlaceholders([]string{a}, p)[0])
			}
		} else {
			out = append(out, a)
		}
	}
	if !hasPlaceholder {
		out = append(out, paths...)
	}
	return out
}

func parseFdOwner(spec string) (*fdOwnerFilter, error) {
	if spec == "" {
		return nil, fmt.Errorf("empty --owner specification")
	}
	f := &fdOwnerFilter{}
	neg := false
	if strings.HasPrefix(spec, "!") {
		neg = true
		spec = spec[1:]
	}
	userPart, groupPart, hasColon := strings.Cut(spec, ":")
	if userPart != "" {
		uid, err := resolveUserID(userPart)
		if err != nil {
			return nil, err
		}
		f.hasUID = true
		f.uid = uid
		f.negUID = neg
	}
	if hasColon && groupPart != "" {
		gid, err := resolveGroupID(groupPart)
		if err != nil {
			return nil, err
		}
		f.hasGID = true
		f.gid = gid
		f.negGID = neg
	}
	if !f.hasUID && !f.hasGID {
		return nil, fmt.Errorf("invalid --owner specification %q", spec)
	}
	return f, nil
}

func matchFdOwner(es extFileStat, f *fdOwnerFilter) bool {
	if !es.HasSys {
		return false
	}
	if f.hasUID {
		eq := es.UID == f.uid
		if f.negUID {
			if eq {
				return false
			}
		} else if !eq {
			return false
		}
	}
	if f.hasGID {
		eq := es.GID == f.gid
		if f.negGID {
			if eq {
				return false
			}
		} else if !eq {
			return false
		}
	}
	return true
}

const fdHelpText = `gg --fd - modern fd-compatible file finder respecting .gitignore

USAGE:
  gg --fd [OPTIONS] [PATTERN] [PATH ...]

OPTIONS:
  -H, --hidden               Search hidden files and directories
  -I, --no-ignore            Do not respect .(git|fd)ignore files
      --no-ignore-vcs        Do not respect .gitignore files
  -u, --unrestricted         Alias for --hidden --no-ignore
  -i, --ignore-case          Case-insensitive search
  -s, --case-sensitive       Case-sensitive search (default: smart-case)
  -F, --fixed-strings        Treat pattern as a literal string
  -g, --glob                 Glob-based search instead of regex
  -p, --full-path            Match pattern against full path instead of filename
  -t, --type=TYPE            Filter by type: f (file), d (dir), l (symlink), x (exec), e (empty), s, p
  -e, --extension=EXT        Filter by file extension (repeatable)
  -E, --exclude=GLOB         Exclude entries matching GLOB (repeatable)
  -d, --max-depth=NUM        Set maximum search depth
      --min-depth=NUM        Only show entries at least NUM levels deep
      --exact-depth=NUM      Only show entries at exactly NUM levels deep
  -S, --size=[+|-]N[UNIT]    Filter by file size (b, k, m, g, t, ki, mi, gi, ti)
      --changed-within=TIME  Filter by modification time (e.g. 10min, 2h, 7d, 2026-01-01)
      --changed-before=TIME  Filter by modification time before TIME
  -L, --follow               Follow symbolic links
      --one-file-system      Do not cross filesystem boundaries
  -a, --absolute-path        Show absolute paths
  -0, --print0               Separate results by NUL character
  -c, --color=WHEN           Colorize output (auto, always, never)
  -q, --quiet                Print nothing; exit 0 if at least one match is found
  -1, --max-results=NUM      Limit number of search results
  -x, --exec CMD [ARGS] [;]  Execute CMD for each match (supports {}, {/}, {//}, {.}, {/.})
  -X, --exec-batch CMD [;]   Execute CMD once with all matches
  -j, --threads=NUM          Number of worker threads
  -V, --version              Print version information
  -h, --help                 Display this help and exit
`
