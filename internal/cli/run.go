package cli

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"sync"

	"github.com/ironpark/ggrep/internal/ignore"
	"github.com/ironpark/ggrep/internal/index"
	"github.com/ironpark/ggrep/internal/matcher"
	"github.com/ironpark/ggrep/internal/printer"
	"github.com/ironpark/ggrep/internal/searcher"
	"github.com/ironpark/ggrep/internal/simdsearch"
	"github.com/ironpark/ggrep/internal/types"
	"github.com/ironpark/ggrep/internal/walker"
)

// Version is set at build time via -ldflags="-X github.com/ironpark/ggrep/internal/cli.Version=...".
// When unset ("dev"), resolvedVersion falls back to Go module build info (e.g. go install ...@v0.1.0).
var Version = "dev"

func resolvedVersion() string {
	if Version != "" && Version != "dev" {
		return Version
	}
	if bi, ok := debug.ReadBuildInfo(); ok && bi.Main.Version != "" && bi.Main.Version != "(devel)" {
		return bi.Main.Version
	}
	return Version
}

// Run executes gg with the given arguments and streams, returning a ripgrep-compatible exit code:
// 0 = match found (or info command succeeded), 1 = no match found, 2 = error.
// Leading --rg, --grep, --egrep, --fgrep, --find, or --fd selects the mode explicitly;
// otherwise the default mode is resolved from GGREP_MODE, config file, or ripgrep ("rg").
func Run(argv []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if code, handled := dispatchLeadingModeFlag(argv, stdin, stdout, stderr); handled {
		return code
	}
	return dispatchDefault(argv, stdin, stdout, stderr)
}

func runRipgrep(argv []string, stdin io.Reader, stdout, stderr io.Writer) int {
	opts, err := ParseArgs(argv)
	if err != nil {
		fmt.Fprintf(stderr, "gg: %v\n", err)
		return 2
	}

	if opts.ShowHelp {
		fmt.Fprint(stdout, helpText)
		return 0
	}
	if opts.ShowVer {
		fmt.Fprintf(stdout, "gg %s (ggrep, %s, Go %s)\n", resolvedVersion(), simdsearch.SIMDBackend, runtime.Version())
		return 0
	}
	if opts.ShowPCRE2Ver {
		fmt.Fprintln(stderr, "PCRE2 is not available in this build of gg/ggrep (uses linear-time SIMD + Lazy DFA + Go RE2 engine).")
		return 1
	}
	if opts.Generate != "" {
		if err := generateOutput(opts.Generate, stdout); err != nil {
			fmt.Fprintf(stderr, "gg: %v\n", err)
			return 2
		}
		return 0
	}
	if opts.CacheClear {
		removed, freed, dir, err := clearCache(opts.CacheDir)
		if err != nil {
			fmt.Fprintf(stderr, "gg: cache-clear %s: %v\n", dir, err)
			return 2
		}
		fmt.Fprintf(stdout, "cleared %d cache file(s) (%d bytes) from %s\n", removed, freed, dir)
		return 0
	}
	if opts.SetMode != "" {
		canonical, cfgPath, err := index.SaveDefaultMode(opts.SetMode)
		if err != nil {
			fmt.Fprintf(stderr, "gg: %v\n", err)
			return 2
		}
		fmt.Fprintf(stdout, "default mode set to %s (%s)\n", canonical, cfgPath)
		if envMode, ok := index.NormalizeMode(os.Getenv(index.EnvMode)); ok && envMode != canonical {
			fmt.Fprintf(stdout, "note: %s=%s is currently set in your environment and overrides the config file\n", index.EnvMode, envMode)
		}
		return 0
	}
	if len(opts.LinkTools) > 0 && len(opts.UnlinkTools) > 0 {
		fmt.Fprintln(stderr, "gg: cannot combine --link* and --unlink*")
		return 2
	}
	if len(opts.LinkTools) > 0 {
		if err := linkTools("", opts.LinkTools, opts.LinkRgDir, opts.ForceRg, stdout); err != nil {
			fmt.Fprintf(stderr, "gg: %v\n", err)
			return 2
		}
		if opts.LinkStatus {
			fmt.Fprintln(stdout)
			if err := linkStatus("", opts.LinkRgDir, stdout); err != nil {
				fmt.Fprintf(stderr, "gg: %v\n", err)
				return 2
			}
		}
		return 0
	}
	if len(opts.UnlinkTools) > 0 {
		if err := unlinkTools("", opts.UnlinkTools, opts.LinkRgDir, stdout); err != nil {
			fmt.Fprintf(stderr, "gg: %v\n", err)
			return 2
		}
		if opts.LinkStatus {
			fmt.Fprintln(stdout)
			if err := linkStatus("", opts.LinkRgDir, stdout); err != nil {
				fmt.Fprintf(stderr, "gg: %v\n", err)
				return 2
			}
		}
		return 0
	}
	if opts.LinkStatus {
		if err := linkStatus("", opts.LinkRgDir, stdout); err != nil {
			fmt.Fprintf(stderr, "gg: %v\n", err)
			return 2
		}
		return 0
	}

	hyperlinkCfg, err := printer.NewHyperlinkConfig(opts.HyperlinkFormat, opts.HostnameBin)
	if err != nil {
		fmt.Fprintf(stderr, "gg: %v\n", err)
		return 2
	}

	// Build file type registry
	typeReg := types.NewRegistry()
	for _, clr := range opts.TypeClear {
		delete(typeReg, clr)
	}
	for _, addSpec := range opts.TypeAdd {
		if err := types.ApplyTypeAdd(typeReg, addSpec); err != nil {
			fmt.Fprintf(stderr, "gg: %v\n", err)
			return 2
		}
	}
	if opts.TypeList {
		fmt.Fprint(stdout, types.FormatTypeList(typeReg))
		return 0
	}

	typeFilter, err := types.Build(typeReg, opts.Types, opts.TypesNot)
	if err != nil {
		fmt.Fprintf(stderr, "gg: %v\n", err)
		return 2
	}

	globFilter := ignore.NewCLIGlobFilter(opts.Globs, opts.IGlobs, opts.GlobNots, opts.GlobCaseInsensitive)

	threads := opts.Threads
	if threads <= 0 {
		threads = min(runtime.GOMAXPROCS(0), 20)
	}

	// Wrap stdout in a large buffered writer for high throughput, flushed before exit.
	outBuf := bufio.NewWriterSize(stdout, 64*1024)
	defer outBuf.Flush()

	isOutTTY := isTTY(stdout)

	// Handle --files mode (list files that would be searched)
	if opts.Files {
		pCfg := printer.Config{
			Color:         resolveColor(opts, isOutTTY),
			Colors:        buildColors(opts),
			Hyperlink:     hyperlinkCfg,
			NullAfterPath: opts.NullAfterPath,
		}
		if handled, found := tryListFilesWithIndex(opts, pCfg, threads, globFilter, typeFilter, outBuf, stderr); handled {
			if found {
				return 0
			}
			return 1
		}

		sep := opts.PathSeparator
		if sep == "" {
			sep = string(os.PathSeparator)
		}
		termByte := byte('\n')
		if pCfg.NullAfterPath {
			termByte = 0
		}
		useHyperlink := pCfg.Color && pCfg.Hyperlink.Format != ""
		colorStart := ""
		colorReset := ""
		if pCfg.Color && pCfg.Colors.Path != "" {
			colorStart = pCfg.Colors.Path
			colorReset = pCfg.Colors.Reset
		}

		wCfg := buildWalkerConfig(opts, threads, globFilter, typeFilter, stderr)
		numWorkers := max(wCfg.Threads, 1)
		localBufs := make([][]byte, numWorkers)
		for i := range localBufs {
			localBufs[i] = make([]byte, 0, 32*1024)
		}
		var outMu sync.Mutex
		var anyFound bool
		flushWorker := func(wid int) {
			if len(localBufs[wid]) > 0 {
				outMu.Lock()
				anyFound = true
				_, _ = outBuf.Write(localBufs[wid])
				outMu.Unlock()
				localBufs[wid] = localBufs[wid][:0]
			}
		}

		walker.WalkFast(wCfg, func(wid int, ent *walker.FileEntry) bool {
			if wid < 0 || wid >= len(localBufs) {
				wid = 0
			}
			buf := localBufs[wid]
			if useHyperlink {
				var tmp bytes.Buffer
				pCfg.WritePathLine(&tmp, ent.DisplayPath())
				buf = append(buf, tmp.Bytes()...)
			} else {
				if colorStart != "" {
					buf = append(buf, colorStart...)
				}
				if ent.Explicit {
					buf = append(buf, ent.DisplayDir...)
				} else {
					if ent.DisplayDir != "" {
						buf = append(buf, ent.DisplayDir...)
						if !hasSuffixStr(ent.DisplayDir, sep) {
							buf = append(buf, sep...)
						}
					}
					buf = append(buf, ent.NameBytes...)
				}
				if colorReset != "" {
					buf = append(buf, colorReset...)
				}
				buf = append(buf, termByte)
			}
			localBufs[wid] = buf
			if len(buf) >= 32*1024 {
				flushWorker(wid)
			}
			return true
		})
		for wid := range localBufs {
			flushWorker(wid)
		}
		if anyFound {
			return 0
		}
		return 1
	}

	// Compile SIMD-accelerated pattern matcher
	m, err := matcher.Compile(matcher.Config{
		Patterns:        opts.Patterns,
		FixedStrings:    opts.FixedStrings,
		IgnoreCase:      opts.IgnoreCase,
		SmartCase:       opts.SmartCase,
		WordRegexp:      opts.WordRegexp,
		LineRegexp:      opts.LineRegexp,
		Multiline:       opts.Multiline,
		MultilineDotall: opts.MultilineDotall,
		CRLF:            opts.CRLF,
		NullData:        opts.NullData,
		NoUnicode:       opts.NoUnicode,
		Replace:         opts.Replace,
	})
	if err != nil {
		fmt.Fprintf(stderr, "gg: %v\n", err)
		return 2
	}

	if opts.Debug {
		fmt.Fprintf(stderr, "DEBUG: backend=%s strategy=%s threads=%d", simdsearch.SIMDBackend, m.StrategyName(), threads)
		if hyperlinkCfg.Format != "" {
			fmt.Fprintf(stderr, " hyperlink=%q", hyperlinkCfg.Format)
		}
		fmt.Fprintln(stderr)
	}

	// With no paths, search stdin if it looks like real input; otherwise search ".".
	readStdin := len(opts.Paths) == 0 && !opts.StdinConsumed && isReadableStdin(stdin)

	// Resolve ripgrep-compatible output defaults
	pCfg := buildPrinterConfig(opts, m, isOutTTY, readStdin, hyperlinkCfg)

	var preMatcher func(string) bool
	if opts.Pre != "" && len(opts.PreGlobs) > 0 {
		preGlobFilter := ignore.NewCLIGlobFilter(opts.PreGlobs, nil, nil, opts.GlobCaseInsensitive)
		if preGlobFilter != nil {
			preMatcher = func(diskPath string) bool {
				return preGlobFilter.Match(filepath.ToSlash(diskPath), filepath.Base(diskPath), false) != ignore.Ignored
			}
		}
	}

	lineBuffered := opts.LineBuffered || (isOutTTY && !opts.BlockBuffered)

	// Match ripgrep's mmap heuristic: enable mmap automatically for explicit single-file
	// searches (zero-copy on huge files), and default to read() into reusable worker
	// buffers for recursive directory / multi-file searches to avoid TLB shootdowns.
	singleFile := len(opts.Paths) == 1 && isRegularFile(opts.Paths[0])
	useMmap := singleFile
	if opts.UseMmap != nil {
		useMmap = *opts.UseMmap
	}

	binMode := searcher.BinarySkip
	if opts.Text {
		binMode = searcher.BinaryText
	} else if opts.Binary {
		binMode = searcher.BinaryAuto
	} else if singleFile {
		// Ripgrep searches explicitly-passed single files with binary auto-detection
		binMode = searcher.BinaryAuto
	}

	if opts.Encoding != "" {
		if _, ok := searcher.ParseEncoding(opts.Encoding); !ok {
			fmt.Fprintf(stderr, "gg: unsupported encoding %q (supported: auto, none, utf-8, utf-16, utf-16le, utf-16be, latin1, windows-1252)\n", opts.Encoding)
			return 2
		}
	}
	enc, _ := searcher.ParseEncoding(opts.Encoding)

	s := searcher.New(searcher.Config{
		Matcher: m,
		Printer: pCfg,
		Threads: threads,
		// An explicit -j caps intra-file parallelism too; otherwise use every core,
		// since splitting one file has none of the walker's VFS lock contention.
		IntraFileThreads: opts.Threads,
		UseMmap:          useMmap,
		Binary:           binMode,
		Encoding:         enc,
		InvertMatch:      opts.InvertMatch,
		Passthru:         opts.Passthru,
		BeforeContext:    opts.BeforeContext,
		AfterContext:     opts.AfterContext,
		MaxCount:         opts.MaxCount,
		MaxBytes:         opts.MaxBytes,
		StopOnNonMatch:   opts.StopOnNonMatch,
		SearchZip:        opts.SearchZip,
		Pre:              opts.Pre,
		PreMatcher:       preMatcher,
		LineBuffered:     lineBuffered,
		Stats:            opts.Stats,
		NoMessages:       opts.NoMessages,
		OutWriter:        outBuf,
		ErrWriter:        stderr,
	})

	if readStdin {
		s.SearchReader(stdin, "<stdin>")
	} else {
		// Separate explicit "-" stdin args from filesystem paths
		var fsPaths []string
		hasDash := false
		for _, p := range opts.Paths {
			if p == "-" {
				hasDash = true
			} else {
				fsPaths = append(fsPaths, p)
			}
		}
		if hasDash && stdin != nil {
			s.SearchReader(stdin, "<stdin>")
		}
		if !hasDash || len(fsPaths) > 0 {
			if !trySearchWithIndex(opts, fsPaths, m, s, threads, globFilter, typeFilter, stderr) {
				wCfg := buildWalkerConfig(opts, threads, globFilter, typeFilter, stderr)
				wCfg.Paths = fsPaths
				walker.WalkFast(wCfg, func(workerID int, ent *walker.FileEntry) bool {
					return s.SearchFileEntry(workerID, ent)
				})
			}
		}
	}

	s.WriteSummary()
	_ = outBuf.Flush()

	if s.FoundAny() {
		return 0
	}
	return 1
}

func buildWalkerConfig(opts Options, threads int, globFilter *ignore.CLIGlobFilter, typeFilter *types.Matcher, stderr io.Writer) walker.Config {
	return walker.Config{
		Paths:                opts.Paths,
		Threads:              threads,
		Hidden:               opts.Hidden,
		FollowSymlinks:       opts.FollowSymlinks,
		MaxDepth:             opts.MaxDepth,
		MaxFilesize:          opts.MaxFilesize,
		OneFileSystem:        opts.OneFileSystem,
		NoIgnore:             opts.NoIgnore,
		NoIgnoreDot:          opts.NoIgnoreDot,
		NoIgnoreVCS:          opts.NoIgnoreVCS,
		NoIgnoreParent:       opts.NoIgnoreParent,
		NoIgnoreGlobal:       opts.NoIgnoreGlobal,
		NoIgnoreExclude:      opts.NoIgnoreExclude,
		NoIgnoreFiles:        opts.NoIgnoreFiles,
		NoRequireGit:         opts.NoRequireGit,
		IgnoreFileCaseInsens: opts.IgnoreFileCaseInsens,
		ExtraIgnoreFiles:     opts.ExtraIgnoreFiles,
		GlobFilter:           globFilter,
		TypeFilter:           typeFilter,
		SortBy:               opts.SortBy,
		SortReverse:          opts.SortReverse,
		NoMessages:           opts.NoMessages,
		PathSeparator:        opts.PathSeparator,
		ErrWriter:            stderr,
	}
}

func buildPrinterConfig(opts Options, m *matcher.Matcher, isOutTTY bool, readStdin bool, hyperlinkCfg printer.HyperlinkConfig) printer.Config {
	mode := printer.ModeStandard
	switch {
	case opts.Quiet:
		mode = printer.ModeQuiet
	case opts.JSON:
		mode = printer.ModeJSON
	case opts.Vimgrep:
		mode = printer.ModeVimgrep
	case opts.FilesWithMatches:
		mode = printer.ModeFilesWithMatches
	case opts.FilesWithoutMatch:
		mode = printer.ModeFilesWithoutMatch
	case opts.CountMatches:
		mode = printer.ModeCountMatches
	case opts.Count:
		mode = printer.ModeCount
	}

	// Determine WithFilename default:
	// true if searching directory or multiple paths; false if single file or stdin.
	withFilename := true
	if readStdin {
		withFilename = false
	} else if len(opts.Paths) == 1 && (opts.Paths[0] == "-" || isRegularFile(opts.Paths[0])) {
		withFilename = false
	}
	if opts.WithFilename != nil {
		withFilename = *opts.WithFilename
	}

	// Determine Color, Heading, LineNumber defaults (exact ripgrep TTY semantics)
	color := resolveColor(opts, isOutTTY)
	heading := isOutTTY
	lineNumber := isOutTTY

	if opts.Pretty {
		color = true
		heading = true
		lineNumber = true
	}
	if opts.Heading != nil {
		heading = *opts.Heading
	}
	if opts.LineNumber != nil {
		lineNumber = *opts.LineNumber
	}

	column := false
	if opts.Column != nil {
		column = *opts.Column
		if column && opts.LineNumber == nil {
			lineNumber = true // ripgrep enables line numbers when --column is requested
		}
	}
	if opts.Vimgrep {
		lineNumber = true
		column = true
		heading = false
		color = false
		if opts.WithFilename == nil && !readStdin {
			withFilename = true
		}
	}

	return printer.Config{
		Mode:               mode,
		WithFilename:       withFilename,
		LineNumber:         lineNumber,
		Column:             column,
		ByteOffset:         opts.ByteOffset,
		Heading:            heading,
		Color:              color,
		Colors:             buildColors(opts),
		Hyperlink:          hyperlinkCfg,
		OnlyMatching:       opts.OnlyMatching,
		NullAfterPath:      opts.NullAfterPath,
		ContextSeparator:   opts.ContextSeparator,
		NoContextSeparator: opts.NoContextSeparator,
		FieldMatchSep:      opts.FieldMatchSep,
		FieldContextSep:    opts.FieldContextSep,
		MaxColumns:         opts.MaxColumns,
		MaxColumnsPreview:  opts.MaxColumnsPreview,
		Trim:               opts.Trim,
		IncludeZero:        opts.IncludeZero,
		LineTerm:           m.LineTerm(),
	}
}

func resolveColor(opts Options, isOutTTY bool) bool {
	if opts.Pretty {
		return true
	}
	switch opts.ColorWhen {
	case "always", "ansi":
		return true
	case "never":
		return false
	default: // "auto"
		return isOutTTY
	}
}

func buildColors(opts Options) printer.ColorSpec {
	c := printer.DefaultColorSpec()
	for _, spec := range opts.ColorSpecs {
		c.ApplyColorFlag(spec)
	}
	return c
}

func isTTY(v any) bool {
	f, ok := v.(*os.File)
	if !ok {
		return false
	}
	fi, err := f.Stat()
	if err != nil {
		return false
	}
	return (fi.Mode() & os.ModeCharDevice) != 0
}

// isReadableStdin mirrors ripgrep's heuristic for searching stdin when no path is
// given: stdin must be a regular file, a FIFO or a socket. A terminal, /dev/null or
// another device, a directory or a closed descriptor means "search the current
// directory" instead. Readers that are not files (embedding, tests) count as input.
//
// Like ripgrep, this cannot tell a pipe that will never be written or closed (as some
// process launchers leave behind) from a slow producer, so such a pipe is still read;
// pass a path or redirect stdin from /dev/null in that case.
func isReadableStdin(r io.Reader) bool {
	if r == nil {
		return false
	}
	f, ok := r.(*os.File)
	if !ok {
		return true
	}
	fi, err := f.Stat()
	if err != nil {
		return false
	}
	m := fi.Mode()
	return m.IsRegular() || m&os.ModeNamedPipe != 0 || m&os.ModeSocket != 0
}

func isRegularFile(path string) bool {
	fi, err := os.Stat(path)
	return err == nil && !fi.IsDir()
}

func hasSuffixStr(s, suffix string) bool {
	return len(s) >= len(suffix) && s[len(s)-len(suffix):] == suffix
}

const helpText = `gg (ggrep) - fast SIMD-accelerated drop-in replacement for ripgrep (Go 1.27+ GOEXPERIMENT=simd)

USAGE:
  gg [OPTIONS] PATTERN [PATH ...]
  gg [OPTIONS] -e PATTERN ... [PATH ...]
  gg [OPTIONS] -f PATTERNFILE ... [PATH ...]
  gg [OPTIONS] --files [PATH ...]
  gg --rg [RG_OPTIONS] PATTERN [PATH ...]       (explicit ripgrep mode)
  gg --grep [GREP_OPTIONS] PATTERN [PATH ...]   (POSIX/GNU grep mode; also --egrep, --fgrep)
  gg --find [PATH ...] [FIND_EXPRESSION]        (POSIX/GNU find mode)
  gg --fd [FD_OPTIONS] [PATTERN] [PATH ...]     (modern fd mode)
  (Default mode: rg; override with GGREP_MODE or mode = "..." in ~/.config/ggrep/config)

SEARCH OPTIONS:
  -e, --regexp=PATTERN       A pattern to search for (repeatable)
  -f, --file=PATTERNFILE     Search for patterns from the given file
  -F, --fixed-strings        Treat patterns as literal strings (SIMD Memmem / Teddy)
  -i, --ignore-case          Case-insensitive search
  -s, --case-sensitive       Case-sensitive search (default)
  -S, --smart-case           Case-insensitive if pattern is all lowercase
  -v, --invert-match         Invert matching
  -w, --word-regexp          Only show matches surrounded by word boundaries
  -x, --line-regexp          Only show matches surrounded by line boundaries
  -U, --multiline            Enable matching across multiple lines
      --multiline-dotall     Allow '.' to match newlines
      --crlf                 Use CRLF line terminators
      --null-data            Use NUL as line terminator
  -a, --text                 Search binary files as text
      --binary               Search binary files (report matches)
  -m, --max-count=NUM        Limit matching lines per file
      --max-bytes=NUM        Limit bytes examined per file
      --mmap / --no-mmap     Enable or disable memory-mapped file I/O
  -z, --search-zip           Search inside gzip/bzip2 compressed files
      --pre=COMMAND          Run COMMAND on each file and search its stdout
      --pre-glob=GLOB        Restrict --pre to files matching GLOB
  -j, --threads=NUM          Number of worker threads

FILTER OPTIONS:
  -., --hidden               Search hidden files and directories
  -L, --follow               Follow symbolic links
  -g, --glob=GLOB            Include or exclude files/directories matching GLOB
      --iglob=GLOB           Case-insensitive --glob
  -G, --glob-not=GLOB        Exclude files/directories matching GLOB
  -d, --max-depth=NUM        Descend at most NUM directories
      --max-filesize=NUM     Ignore files larger than NUM (supports K, M, G)
      --no-ignore            Don't respect .gitignore/.ignore/.rgignore
  -t, --type=TYPE            Only search files matching TYPE
  -T, --type-not=TYPE        Do not search files matching TYPE
      --type-add=NAME:GLOB   Add custom file type glob
      --type-list            List all supported file types
  -u, --unrestricted         -u: no ignore, -uu: +hidden, -uuu: +binary

OUTPUT OPTIONS:
  -A, --after-context=NUM    Show NUM lines after each match
  -B, --before-context=NUM   Show NUM lines before each match
  -C, --context=NUM          Show NUM lines before and after each match
  -b, --byte-offset          Print 0-based byte offset of each matching line
      --color=WHEN           Colorize output (auto, always, never, ansi)
      --colors=SPEC          Customize ANSI colors
      --column               Show 1-based column numbers
      --heading / --no-heading
      --hyperlink-format=FMT Emit OSC 8 terminal hyperlinks (file, vscode, cursor, ...)
      --hostname-bin=CMD     Command to determine hostname for hyperlinks
      --line-buffered        Flush output after each chunk/line
      --block-buffered       Use block buffering for output
  -n, --line-number          Show 1-based line numbers
  -N, --no-line-number       Suppress line numbers
  -M, --max-columns=NUM      Omit lines longer than NUM bytes
  -0, --null                 Print NUL byte after file paths
  -o, --only-matching        Print only matched parts of a line
      --passthru             Print both matching and non-matching lines
  -p, --pretty               Alias for --color=always --heading --line-number
  -q, --quiet                Do not print anything; exit 0 on first match
  -r, --replace=TEXT         Replace matches with TEXT
      --sort=path|modified   Sort results ascending
      --sortr=path|modified  Sort results descending
      --trim                 Trim leading ASCII whitespace
      --vimgrep              Print vim-compatible results
  -H, --with-filename        Always print file path
  -I, --no-filename          Never print file path

OUTPUT MODES:
  -c, --count                Show count of matching lines per file
      --count-matches        Show count of individual matches per file
  -l, --files-with-matches   Print only paths with at least one match
      --files-without-match  Print only paths with zero matches
      --json                 Print results in ripgrep-compatible JSON Lines
      --files                Print each file that would be searched
      --stats                Print search statistics
      --cache / --no-cache   Enable/disable persistent mmap index cache (default: on; env: GGREP_CACHE=0)
                             (cold starts build in background by default; set GGREP_CACHE_BG=0 for sync)
      --trust-index          Skip per-run metadata refresh and trust existing index (env: GGREP_TRUST_INDEX=1)
      --cache-dir=PATH       Override index cache directory (env: GGREP_CACHE_DIR)
      --cache-rebuild        Force full index rebuild
      --cache-clear          Delete ggrep index cache files from cache directory
                             (LRU cap env: GGREP_CACHE_MAX_SIZE, e.g. 512M, 2G, unlimited; default 1G;
                              config: ~/.config/ggrep/config or GGREP_CONFIG_PATH)
      --set-mode=MODE        Set default CLI mode in config (rg, grep, egrep, fgrep, find, fd)
      --link-rg[=DIR]        Link rg -> gg in DIR (default: ~/.local/bin for Homebrew, else gg dir)
      --link-grep[=DIR]      Link grep -> gg in DIR
      --link-find[=DIR]      Link find -> gg in DIR
      --link-fd[=DIR]        Link fd -> gg in DIR
      --link-all[=DIR]       Link rg, grep, egrep, fgrep, find, fd -> gg in DIR
      --link=TOOLS           Link comma-separated tools (rg,grep,egrep,fgrep,find,fd,all)
      --unlink=TOOLS         Safely remove links created by gg (or --unlink-rg/-grep/-find/-fd/-all)
      --link-dir=DIR         Target directory for --link / --unlink / --link-status
      --link-status[=DIR]    Show link status and active PATH resolution for all tools
      --force-link           Allow --link* to overwrite existing non-gg binaries (alias: --force-rg)
      --generate=KIND        Generate man page or shell completions
      --pcre2-version        Print PCRE2 availability
  -V, --version              Show version and SIMD backend
  -h, --help                 Show this help
`
