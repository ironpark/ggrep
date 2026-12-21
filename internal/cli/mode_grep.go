package cli

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"

	"github.com/ironpark/ggrep/internal/ignore"
	"github.com/ironpark/ggrep/internal/matcher"
	"github.com/ironpark/ggrep/internal/printer"
	"github.com/ironpark/ggrep/internal/searcher"
	"github.com/ironpark/ggrep/internal/simdsearch"
	"github.com/ironpark/ggrep/internal/walker"
)

type grepRegexMode int

const (
	grepBRE grepRegexMode = iota
	grepERE
	grepFixed
	grepPCRE
)

type grepOptions struct {
	Patterns       []string
	PatternFiles   []string
	Paths          []string
	ExplicitPat    bool
	RegexMode      grepRegexMode
	IgnoreCase     bool
	InvertMatch    bool
	WordRegexp     bool
	LineRegexp     bool
	NullData       bool
	Count          bool
	FilesWithMatch bool
	FilesNoMatch   bool
	OnlyMatching   bool
	Quiet          bool
	LineNumber     bool
	ByteOffset     bool
	WithFilename   *bool
	NullSep        bool
	MaxCount       int
	BeforeContext  int
	AfterContext   int
	Color          string // "auto", "always", "never"
	BinaryMode     searcher.BinaryMode
	NoMessages     bool
	Recursive      bool
	FollowSymlinks bool
	DirAction      string // "read", "recurse", "skip"
	DeviceAction   string // "read", "skip"
	InitialTab     bool
	Includes       []string
	Excludes       []string
	ExcludeDirs    []string
	Label          string
	Threads        int
	LineBuffered   bool
	UseCache       *bool
	CacheDir       string
	CacheRebuild   bool
	TrustIndex     bool
	ShowHelp       bool
	ShowVer        bool
}

// breToERE translates a POSIX Basic Regular Expression (with GNU extensions
// \+, \?, \|, \<, \>) into an Extended Regular Expression compatible with Go RE2.
func breToERE(pat string) string {
	var b strings.Builder
	b.Grow(len(pat) + 16)

	inBracket := false
	bracketStart := 0
	// atExprStart tracks positions where '^' or '*' are special/literal in BRE
	// (start of pattern, immediately after \( or \|).
	atExprStart := true

	for i := 0; i < len(pat); i++ {
		c := pat[i]

		if inBracket {
			b.WriteByte(c)
			if c == '[' && i+1 < len(pat) && (pat[i+1] == ':' || pat[i+1] == '.' || pat[i+1] == '=') {
				delim := pat[i+1]
				b.WriteByte(delim)
				i += 2
				for i < len(pat) {
					b.WriteByte(pat[i])
					if pat[i] == delim && i+1 < len(pat) && pat[i+1] == ']' {
						i++
						b.WriteByte(']')
						break
					}
					i++
				}
				continue
			}
			if c == ']' {
				// ']' right after '[' or '[^' is literal inside the bracket class
				isFirst := i == bracketStart+1 || (i == bracketStart+2 && pat[bracketStart+1] == '^')
				if !isFirst {
					inBracket = false
					atExprStart = false
				}
			}
			continue
		}

		if c == '[' {
			inBracket = true
			bracketStart = i
			b.WriteByte('[')
			continue
		}

		if c == '\\' && i+1 < len(pat) {
			next := pat[i+1]
			i++
			switch next {
			case '(':
				b.WriteByte('(')
				atExprStart = true
			case ')':
				b.WriteByte(')')
				atExprStart = false
			case '|':
				b.WriteByte('|')
				atExprStart = true
			case '{':
				b.WriteByte('{')
				// GNU BRE allows \{,m\} (omitted lower bound); Go RE2 requires {0,m}.
				if i+1 < len(pat) && pat[i+1] == ',' {
					b.WriteByte('0')
				}
				atExprStart = false
			case '+', '?', '}':
				b.WriteByte(next)
				atExprStart = false
			case '<', '>':
				b.WriteString(`\b`)
				atExprStart = false
			default:
				b.WriteByte('\\')
				b.WriteByte(next)
				atExprStart = false
			}
			continue
		}

		switch c {
		case '(', ')', '{', '}', '+', '?', '|':
			// Literal in BRE; escape for ERE.
			b.WriteByte('\\')
			b.WriteByte(c)
			atExprStart = false
		case '^':
			if atExprStart {
				b.WriteByte('^')
			} else {
				b.WriteString(`\^`)
			}
			atExprStart = false
		case '$':
			// Special only at end of pattern or before \) or \|
			isEnd := i == len(pat)-1 ||
				(i+2 < len(pat) && pat[i+1] == '\\' && (pat[i+2] == ')' || pat[i+2] == '|'))
			if isEnd {
				b.WriteByte('$')
			} else {
				b.WriteString(`\$`)
			}
			atExprStart = false
		case '*':
			if atExprStart {
				b.WriteString(`\*`)
			} else {
				b.WriteByte('*')
			}
			atExprStart = false
		default:
			b.WriteByte(c)
			atExprStart = false
		}
	}

	return b.String()
}

func parseGrepArgs(argv []string) (grepOptions, error) {
	opts := grepOptions{
		Color:      "never",
		BinaryMode: searcher.BinaryAuto,
		DirAction:  "read",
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
					return "", fmt.Errorf("option --%s requires an argument", name)
				}
				i++
				return argv[i], nil
			}
			if err := applyGrepLongFlag(&opts, name, val, hasEq, nextVal); err != nil {
				return opts, err
			}
			continue
		}

		// GNU grep shortcut: -NUM sets -C NUM (e.g. -3)
		if len(arg) >= 2 && arg[1] >= '0' && arg[1] <= '9' {
			if n, err := strconv.Atoi(arg[1:]); err == nil && n >= 0 {
				opts.BeforeContext = n
				opts.AfterContext = n
				continue
			}
		}

		cluster := arg[1:]
		for j := 0; j < len(cluster); j++ {
			ch := cluster[j]
			rest := cluster[j+1:]
			nextVal := func() (string, error) {
				if len(rest) > 0 {
					v := rest
					j = len(cluster)
					return v, nil
				}
				if i+1 >= len(argv) {
					return "", fmt.Errorf("option -%c requires an argument", ch)
				}
				i++
				return argv[i], nil
			}
			if err := applyGrepShortFlag(&opts, ch, nextVal); err != nil {
				return opts, err
			}
		}
	}

	if opts.DirAction == "recurse" {
		opts.Recursive = true
	}

	for _, pf := range opts.PatternFiles {
		pats, err := readPatternFile(pf)
		if err != nil {
			return opts, fmt.Errorf("%s: %w", pf, err)
		}
		opts.Patterns = append(opts.Patterns, pats...)
		opts.ExplicitPat = true
	}

	if opts.ShowHelp || opts.ShowVer {
		return opts, nil
	}

	if opts.ExplicitPat {
		opts.Paths = positionals
	} else {
		if len(positionals) == 0 {
			return opts, fmt.Errorf("missing search pattern (use --help for usage)")
		}
		opts.Patterns = append(opts.Patterns, positionals[0])
		opts.Paths = positionals[1:]
	}

	return opts, nil
}

func applyGrepLongFlag(o *grepOptions, name, eqVal string, hasEq bool, nextVal func() (string, error)) error {
	switch name {
	case "help":
		o.ShowHelp = true
	case "version":
		o.ShowVer = true
	case "basic-regexp":
		o.RegexMode = grepBRE
	case "extended-regexp":
		o.RegexMode = grepERE
	case "fixed-strings":
		o.RegexMode = grepFixed
	case "perl-regexp":
		o.RegexMode = grepPCRE
	case "regexp":
		v, err := nextVal()
		if err != nil {
			return err
		}
		o.Patterns = append(o.Patterns, v)
		o.ExplicitPat = true
	case "file":
		v, err := nextVal()
		if err != nil {
			return err
		}
		o.PatternFiles = append(o.PatternFiles, v)
	case "ignore-case":
		o.IgnoreCase = true
	case "no-ignore-case":
		o.IgnoreCase = false
	case "invert-match":
		o.InvertMatch = true
	case "word-regexp":
		o.WordRegexp = true
	case "line-regexp":
		o.LineRegexp = true
	case "null-data":
		o.NullData = true
	case "count":
		o.Count = true
	case "files-with-matches":
		o.FilesWithMatch = true
	case "files-without-match":
		o.FilesNoMatch = true
	case "only-matching":
		o.OnlyMatching = true
	case "quiet", "silent":
		o.Quiet = true
	case "line-number":
		o.LineNumber = true
	case "byte-offset":
		o.ByteOffset = true
	case "with-filename":
		o.WithFilename = new(true)
	case "no-filename":
		o.WithFilename = new(false)
	case "null":
		o.NullSep = true
	case "max-count":
		v, err := nextVal()
		if err != nil {
			return err
		}
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			return fmt.Errorf("invalid max-count: %s", v)
		}
		o.MaxCount = n
	case "after-context":
		v, err := nextVal()
		if err != nil {
			return err
		}
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			return fmt.Errorf("invalid after-context: %s", v)
		}
		o.AfterContext = n
	case "before-context":
		v, err := nextVal()
		if err != nil {
			return err
		}
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			return fmt.Errorf("invalid before-context: %s", v)
		}
		o.BeforeContext = n
	case "context":
		v, err := nextVal()
		if err != nil {
			return err
		}
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			return fmt.Errorf("invalid context: %s", v)
		}
		o.BeforeContext = n
		o.AfterContext = n
	case "color", "colour":
		if hasEq {
			o.Color = eqVal
		} else {
			o.Color = "auto"
		}
	case "text":
		o.BinaryMode = searcher.BinaryText
	case "binary-files":
		v, err := nextVal()
		if err != nil {
			return err
		}
		switch v {
		case "binary":
			o.BinaryMode = searcher.BinaryAuto
		case "without-match":
			o.BinaryMode = searcher.BinarySkip
		case "text":
			o.BinaryMode = searcher.BinaryText
		default:
			return fmt.Errorf("invalid --binary-files value %q", v)
		}
	case "no-messages":
		o.NoMessages = true
	case "recursive":
		o.Recursive = true
	case "dereference-recursive":
		o.Recursive = true
		o.FollowSymlinks = true
	case "directories":
		v, err := nextVal()
		if err != nil {
			return err
		}
		switch v {
		case "read", "recurse", "skip":
			o.DirAction = v
		default:
			return fmt.Errorf("invalid --directories value %q", v)
		}
	case "devices":
		v, err := nextVal()
		if err != nil {
			return err
		}
		switch v {
		case "read", "skip":
			o.DeviceAction = v
		default:
			return fmt.Errorf("invalid --devices value %q", v)
		}
	case "initial-tab":
		o.InitialTab = true
	case "include":
		v, err := nextVal()
		if err != nil {
			return err
		}
		o.Includes = append(o.Includes, v)
	case "exclude":
		v, err := nextVal()
		if err != nil {
			return err
		}
		o.Excludes = append(o.Excludes, v)
	case "exclude-from":
		v, err := nextVal()
		if err != nil {
			return err
		}
		lines, err := readPatternFile(v)
		if err != nil {
			return fmt.Errorf("%s: %w", v, err)
		}
		o.Excludes = append(o.Excludes, lines...)
	case "exclude-dir":
		v, err := nextVal()
		if err != nil {
			return err
		}
		o.ExcludeDirs = append(o.ExcludeDirs, v)
	case "label":
		v, err := nextVal()
		if err != nil {
			return err
		}
		o.Label = v
	case "line-buffered":
		o.LineBuffered = true
	case "threads":
		v, err := nextVal()
		if err != nil {
			return err
		}
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			return fmt.Errorf("invalid threads: %s", v)
		}
		o.Threads = n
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
	case "binary", "mmap", "no-mmap":
		// Accepted for GNU grep compatibility.
	default:
		return fmt.Errorf("unrecognized grep option --%s", name)
	}
	return nil
}

func applyGrepShortFlag(o *grepOptions, ch byte, nextVal func() (string, error)) error {
	switch ch {
	case 'G':
		o.RegexMode = grepBRE
	case 'E':
		o.RegexMode = grepERE
	case 'F':
		o.RegexMode = grepFixed
	case 'P':
		o.RegexMode = grepPCRE
	case 'e':
		v, err := nextVal()
		if err != nil {
			return err
		}
		o.Patterns = append(o.Patterns, v)
		o.ExplicitPat = true
	case 'f':
		v, err := nextVal()
		if err != nil {
			return err
		}
		o.PatternFiles = append(o.PatternFiles, v)
	case 'i', 'y':
		o.IgnoreCase = true
	case 'v':
		o.InvertMatch = true
	case 'w':
		o.WordRegexp = true
	case 'x':
		o.LineRegexp = true
	case 'z':
		o.NullData = true
	case 'c':
		o.Count = true
	case 'l':
		o.FilesWithMatch = true
	case 'L':
		o.FilesNoMatch = true
	case 'o':
		o.OnlyMatching = true
	case 'q':
		o.Quiet = true
	case 'n':
		o.LineNumber = true
	case 'b':
		o.ByteOffset = true
	case 'H':
		o.WithFilename = new(true)
	case 'h':
		o.WithFilename = new(false)
	case 'Z':
		o.NullSep = true
	case 'm':
		v, err := nextVal()
		if err != nil {
			return err
		}
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			return fmt.Errorf("invalid max-count: %s", v)
		}
		o.MaxCount = n
	case 'A':
		v, err := nextVal()
		if err != nil {
			return err
		}
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			return fmt.Errorf("invalid after-context: %s", v)
		}
		o.AfterContext = n
	case 'B':
		v, err := nextVal()
		if err != nil {
			return err
		}
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			return fmt.Errorf("invalid before-context: %s", v)
		}
		o.BeforeContext = n
	case 'C':
		v, err := nextVal()
		if err != nil {
			return err
		}
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			return fmt.Errorf("invalid context: %s", v)
		}
		o.BeforeContext = n
		o.AfterContext = n
	case 'a':
		o.BinaryMode = searcher.BinaryText
	case 'I':
		o.BinaryMode = searcher.BinarySkip
	case 's':
		o.NoMessages = true
	case 'r':
		o.Recursive = true
	case 'R':
		o.Recursive = true
		o.FollowSymlinks = true
	case 'd':
		v, err := nextVal()
		if err != nil {
			return err
		}
		switch v {
		case "read", "recurse", "skip":
			o.DirAction = v
		default:
			return fmt.Errorf("invalid -d action %q", v)
		}
	case 'D':
		v, err := nextVal()
		if err != nil {
			return err
		}
		switch v {
		case "read", "skip":
			o.DeviceAction = v
		default:
			return fmt.Errorf("invalid -D action %q", v)
		}
	case 'T':
		o.InitialTab = true
	case 'V':
		o.ShowVer = true
	case 'U', 'u':
		// Accepted for GNU grep compatibility.
	default:
		return fmt.Errorf("invalid grep option -%c", ch)
	}
	return nil
}

func runGrep(argv []string, stdin io.Reader, stdout, stderr io.Writer) int {
	opts, err := parseGrepArgs(argv)
	if err != nil {
		fmt.Fprintf(stderr, "gg --grep: %v\n", err)
		return 2
	}
	if opts.ShowHelp {
		fmt.Fprint(stdout, grepHelpText)
		return 0
	}
	if opts.ShowVer {
		fmt.Fprintf(stdout, "gg --grep %s (ggrep, %s, Go %s)\n", resolvedVersion(), simdsearch.SIMDBackend, runtime.Version())
		return 0
	}

	// POSIX/GNU grep splits patterns on '\n' into multiple OR patterns (e.g. -e $'a\nb').
	var patterns []string
	for _, raw := range opts.Patterns {
		for p := range strings.SplitSeq(raw, "\n") {
			if opts.RegexMode == grepBRE {
				p = breToERE(p)
			}
			patterns = append(patterns, p)
		}
	}

	// An empty pattern list (e.g. -f /dev/null) matches nothing and exits 1 (or 2 on I/O error).
	if len(patterns) == 0 {
		hadErr := false
		if !opts.Recursive {
			for _, p := range opts.Paths {
				if p == "-" {
					continue
				}
				fi, serr := os.Stat(p)
				if serr != nil {
					if !opts.NoMessages {
						fmt.Fprintf(stderr, "gg --grep: %s: %v\n", p, serr)
					}
					hadErr = true
				} else if fi.IsDir() && opts.DirAction != "skip" {
					if !opts.NoMessages {
						fmt.Fprintf(stderr, "gg --grep: %s: Is a directory\n", p)
					}
					hadErr = true
				}
			}
		}
		if hadErr {
			return 2
		}
		return 1
	}

	m, err := matcher.Compile(matcher.Config{
		Patterns:     patterns,
		FixedStrings: opts.RegexMode == grepFixed,
		IgnoreCase:   opts.IgnoreCase,
		WordRegexp:   opts.WordRegexp,
		LineRegexp:   opts.LineRegexp,
		NullData:     opts.NullData,
	})
	if err != nil {
		fmt.Fprintf(stderr, "gg --grep: %v\n", err)
		return 2
	}

	// Determine input sources: grep defaults to stdin when no paths and not -r/-R.
	searchStdin := len(opts.Paths) == 0 && !opts.Recursive
	paths := opts.Paths
	if opts.Recursive && len(paths) == 0 {
		paths = []string{"."}
	}

	withFilename := opts.Recursive || len(paths) > 1
	if searchStdin {
		withFilename = false
	}
	if opts.WithFilename != nil {
		withFilename = *opts.WithFilename
	}

	mode := printer.ModeStandard
	switch {
	case opts.Quiet:
		mode = printer.ModeQuiet
	case opts.FilesWithMatch:
		mode = printer.ModeFilesWithMatches
	case opts.FilesNoMatch:
		mode = printer.ModeFilesWithoutMatch
	case opts.Count:
		mode = printer.ModeCount
	}

	useColor := false
	switch opts.Color {
	case "always", "yes", "force":
		useColor = true
	case "auto", "tty":
		useColor = isTTY(stdout)
	}

	threads := opts.Threads
	if threads <= 0 {
		threads = runtime.GOMAXPROCS(0)
	}
	// Preserve deterministic file order when explicit non-recursive files are passed.
	if !opts.Recursive {
		threads = 1
	}

	fieldMatchSep := ":"
	fieldContextSep := "-"
	if opts.InitialTab {
		fieldMatchSep = ":\t"
		fieldContextSep = "-\t"
	}

	pCfg := printer.Config{
		Mode:             mode,
		WithFilename:     withFilename,
		LineNumber:       opts.LineNumber,
		ByteOffset:       opts.ByteOffset,
		OnlyMatching:     opts.OnlyMatching,
		NullAfterPath:    opts.NullSep,
		LineTerm:         m.LineTerm(),
		IncludeZero:      opts.Count, // GNU/BSD grep -c prints 0 for non-matching files
		Color:            useColor,
		Colors:           printer.DefaultColorSpec(),
		ContextSeparator: "--",
		FieldMatchSep:    fieldMatchSep,
		FieldContextSep:  fieldContextSep,
	}

	var outBuf *bufio.Writer
	outWriter := stdout
	if !opts.LineBuffered {
		outBuf = bufio.NewWriterSize(stdout, 64*1024)
		outWriter = outBuf
	}

	s := searcher.New(searcher.Config{
		Matcher:           m,
		Printer:           pCfg,
		Threads:           threads,
		IntraFileThreads:  runtime.GOMAXPROCS(0),
		UseMmap:           true,
		Binary:            opts.BinaryMode,
		GrepBinaryMessage: true,
		InvertMatch:       opts.InvertMatch,
		BeforeContext:    opts.BeforeContext,
		AfterContext:     opts.AfterContext,
		MaxCount:         opts.MaxCount,
		LineBuffered:     opts.LineBuffered,
		NoMessages:       opts.NoMessages,
		OutWriter:        outWriter,
		ErrWriter:        stderr,
	})

	var hadError atomic.Bool

	stdinLabel := "(standard input)"
	if opts.Label != "" {
		stdinLabel = opts.Label
	}

	if searchStdin {
		label := stdinLabel
		if !withFilename {
			label = ""
		}
		if stdin != nil {
			s.SearchReader(stdin, label)
		}
	} else if !opts.Recursive {
		for _, p := range paths {
			if p == "-" {
				label := stdinLabel
				if !withFilename {
					label = ""
				}
				if stdin != nil {
					s.SearchReader(stdin, label)
				}
				continue
			}
			fi, serr := os.Stat(p)
			if serr != nil {
				if !opts.NoMessages {
					fmt.Fprintf(stderr, "gg --grep: %s: %v\n", p, serr)
				}
				hadError.Store(true)
				continue
			}
			if fi.IsDir() {
				if opts.DirAction == "skip" {
					continue
				}
				if !opts.NoMessages {
					fmt.Fprintf(stderr, "gg --grep: %s: Is a directory\n", p)
				}
				hadError.Store(true)
				continue
			}
			if opts.DeviceAction == "skip" && !fi.Mode().IsRegular() {
				continue
			}
			s.SearchFile(0, p, p)
			if outBuf != nil {
		_ = outBuf.Flush()
	}

	if opts.Quiet && s.FoundAny() {
				break
			}
		}
	} else {
		var globs []string
		for _, inc := range opts.Includes {
			globs = append(globs, inc)
		}
		for _, exc := range opts.Excludes {
			globs = append(globs, "!"+exc)
		}
		for _, ed := range opts.ExcludeDirs {
			d := strings.TrimSuffix(ed, "/")
			globs = append(globs, "!"+d+"/", "!**/"+d+"/")
		}
		var globFilter *ignore.CLIGlobFilter
		if len(globs) > 0 {
			globFilter = ignore.NewCLIGlobFilter(globs, nil, nil, false)
		}

		var filePaths []string
		for _, p := range paths {
			if p == "-" {
				if stdin != nil {
					s.SearchReader(stdin, stdinLabel)
				}
				continue
			}
			filePaths = append(filePaths, p)
		}

		if len(filePaths) > 0 {
			if !tryRunGrepWithCache(opts, filePaths, m, s, threads, globFilter) {
				wCfg := walker.Config{
					Paths:          filePaths,
					Threads:        threads,
					Hidden:         true, // grep searches dotfiles
					IncludeGitDir:  true, // grep -r traverses .git
					FollowSymlinks: opts.FollowSymlinks,
					NoIgnore:       true, // grep ignores .gitignore
					GlobFilter:     globFilter,
					NoMessages:     opts.NoMessages,
					ErrWriter:      stderr,
					OnErr: func(string, error) {
						hadError.Store(true)
					},
				}
				walker.WalkFast(wCfg, func(workerID int, ent *walker.FileEntry) bool {
					if opts.Quiet && s.FoundAny() {
						return false
					}
					return s.SearchFileEntry(workerID, ent) && !(opts.Quiet && s.FoundAny())
				})
			}
		}
	}

	if outBuf != nil {
		_ = outBuf.Flush()
	}

	if opts.Quiet && s.FoundAny() {
		return 0
	}
	if hadError.Load() {
		return 2
	}
	if s.FoundAny() {
		return 0
	}
	return 1
}

const grepHelpText = `gg --grep - POSIX/GNU grep-compatible mode powered by ggrep's SIMD + Lazy DFA engine

USAGE:
  gg --grep [OPTIONS] PATTERN [FILE ...]
  gg --grep [OPTIONS] -e PATTERN ... [FILE ...]
  gg --grep [OPTIONS] -f FILE ... [FILE ...]

PATTERN SELECTION:
  -G, --basic-regexp         PATTERN is a basic regular expression (default, BRE->ERE)
  -E, --extended-regexp      PATTERN is an extended regular expression (ERE)
  -F, --fixed-strings        PATTERN is a set of literal strings (SIMD Memmem/Teddy)
  -P, --perl-regexp          Accepted for compatibility (uses linear-time RE2/DFA)
  -e, --regexp=PATTERN       Use PATTERN for matching (repeatable)
  -f, --file=FILE            Obtain patterns from FILE, one per line
  -i, --ignore-case          Ignore case distinctions
  -w, --word-regexp          Force PATTERN to match only whole words
  -x, --line-regexp          Force PATTERN to match only whole lines
  -v, --invert-match         Select non-matching lines
  -z, --null-data            A data line ends in 0 byte, not newline

OUTPUT CONTROL:
  -c, --count                Print only a count of matching lines per FILE
  -l, --files-with-matches   Print only names of FILEs with matching lines
  -L, --files-without-match  Print only names of FILEs with no matches
  -o, --only-matching        Show only non-empty matching parts of lines
  -q, --quiet, --silent      Suppress normal output; exit 0 on first match
  -n, --line-number          Prefix each line of output with 1-based line number
  -b, --byte-offset          Print 0-based byte offset with output lines
  -H, --with-filename        Print file name with output lines
  -h, --no-filename          Suppress file name prefix on output
  -Z, --null                 Print 0 byte after FILE name
  -m, --max-count=NUM        Stop after NUM matching lines per file
  -A, --after-context=NUM    Print NUM lines of trailing context
  -B, --before-context=NUM   Print NUM lines of leading context
  -C, --context=NUM, -NUM    Print NUM lines of output context
      --color[=WHEN]         Use markers to highlight matches (never, always, auto)

FILE & DIRECTORY SELECTION:
  -r, --recursive            Recursively search directories (without .gitignore)
  -R, --dereference-recursive  Like -r, also follow symlinks
  -d, --directories=ACTION   How to handle directories (read, recurse, skip)
      --include=GLOB         Search only files matching GLOB
      --exclude=GLOB         Skip files matching GLOB
      --exclude-dir=GLOB     Skip directories matching GLOB
  -a, --text                 Process binary files as text
  -I                         Skip binary files (--binary-files=without-match)
      --binary-files=TYPE    Assume binary files are TYPE (binary, without-match, text)
  -s, --no-messages          Suppress error messages about nonexistent/unreadable files
  -V, --version              Print version information
      --help                 Display this help and exit
`
