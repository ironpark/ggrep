package cli

import (
	"bufio"
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/ironpark/ggrep/internal/index"
)

// Options holds all parsed ripgrep-compatible CLI flags and positional arguments.
type Options struct {
	// Patterns & Paths
	Patterns     []string
	PatternFiles []string
	Paths        []string
	InputFiles   []string
	InputFiles0  []string
	// StdinConsumed is set when -f - or --in - read stdin, so it must not
	// also be searched when no path is given.
	StdinConsumed bool

	// Search options
	FixedStrings    bool
	IgnoreCase      bool
	SmartCase       bool
	InvertMatch     bool
	WordRegexp      bool
	LineRegexp      bool
	Multiline       bool
	MultilineDotall bool
	CRLF            bool
	NullData        bool
	NoUnicode       bool
	Text            bool
	Binary          bool
	MaxCount        int
	MaxBytes        int64
	UseMmap         *bool
	StopOnNonMatch  bool
	SearchZip       bool
	Pre             string
	PreGlobs        []string
	Threads         int
	Replace         *string
	Encoding        string

	// Filter options
	Hidden               bool
	FollowSymlinks       bool
	Globs                []string
	IGlobs               []string
	GlobNots             []string
	GlobCaseInsensitive  bool
	ExtraIgnoreFiles     []string
	IgnoreFileCaseInsens bool
	MaxDepth             int
	MaxFilesize          int64
	NoIgnore             bool
	NoIgnoreDot          bool
	NoIgnoreExclude      bool
	NoIgnoreFiles        bool
	NoIgnoreGlobal       bool
	NoIgnoreParent       bool
	NoIgnoreVCS          bool
	NoRequireGit         bool
	OneFileSystem        bool
	Types                []string
	TypesNot             []string
	TypeAdd              []string
	TypeClear            []string
	Unrestricted         int

	// Output options
	AfterContext       int
	BeforeContext      int
	ByteOffset         bool
	ColorWhen          string // "auto", "always", "never", "ansi"
	ColorSpecs         []string
	Column             *bool
	ContextSeparator   string
	NoContextSeparator bool
	FieldMatchSep      string
	FieldContextSep    string
	Heading            *bool
	LineNumber         *bool
	MaxColumns         int
	MaxColumnsPreview  bool
	NullAfterPath      bool
	OnlyMatching       bool
	PathSeparator      string
	Passthru           bool
	Pretty             bool
	Quiet              bool
	SortBy             string
	SortReverse        bool
	Trim               bool
	Vimgrep            bool
	WithFilename       *bool
	IncludeZero        bool
	HyperlinkFormat    string
	HostnameBin        string
	LineBuffered       bool
	BlockBuffered      bool

	// Output modes
	Count             bool
	CountMatches      bool
	FilesWithMatches  bool
	FilesWithoutMatch bool
	JSON              bool
	Files             bool
	Stats             bool

	// Logging / Meta
	Debug        bool
	NoConfig     bool
	NoMessages   bool
	TypeList     bool
	Generate     string
	ShowHelp     bool
	ShowVer      bool
	ShowPCRE2Ver bool

	// Index cache, default mode & multi-call drop-in linking
	UseCache     *bool
	CacheDir     string
	CacheRebuild bool
	CacheClear   bool
	TrustIndex   bool
	SetMode      string
	LinkRg       bool
	UnlinkRg     bool
	LinkTools    []string
	UnlinkTools  []string
	LinkStatus   bool
	LinkRgDir    string
	ForceRg      bool

	// Internal tracking
	explicitPatterns bool
}

// DefaultOptions returns options initialized to ripgrep's exact defaults.
func DefaultOptions() Options {
	return Options{
		ColorWhen:        "auto",
		ContextSeparator: "--",
		FieldMatchSep:    ":",
		FieldContextSep:  "-",
	}
}

// ParseArgs parses ripgrep-compatible command line arguments (excluding argv[0]),
// optionally prepending arguments from RIPGREP_CONFIG_PATH unless --no-config is set.
func ParseArgs(argv []string) (Options, error) {
	opts := DefaultOptions()

	// Check if --no-config is present in argv
	noConfig := false
	for _, a := range argv {
		if a == "--" {
			break
		}
		if a == "--no-config" {
			noConfig = true
			break
		}
	}

	var allArgs []string
	if !noConfig {
		if cfg := index.LoadConfig(); len(cfg.RGArgs) > 0 {
			allArgs = append(allArgs, cfg.RGArgs...)
		}
		if cfgPath := os.Getenv("RIPGREP_CONFIG_PATH"); cfgPath != "" {
			if cfgArgs, err := readConfigFile(cfgPath); err == nil {
				allArgs = append(allArgs, cfgArgs...)
			}
		}
	}
	allArgs = append(allArgs, argv...)

	var positionals []string
	afterDashDash := false

	for i := 0; i < len(allArgs); i++ {
		arg := allArgs[i]
		if afterDashDash {
			positionals = append(positionals, arg)
			continue
		}
		if arg == "--" {
			afterDashDash = true
			continue
		}
		if arg == "-" || !strings.HasPrefix(arg, "-") {
			positionals = append(positionals, arg)
			continue
		}

		// Long option (--flag or --flag=value)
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
				if i+1 >= len(allArgs) {
					return "", fmt.Errorf("option --%s requires a value", name)
				}
				i++
				return allArgs[i], nil
			}
			if name == "link-rg" {
				opts.LinkRg = true
				opts.LinkTools = append(opts.LinkTools, "rg")
				if hasEq {
					opts.LinkRgDir = val
				}
				continue
			}
			if name == "unlink-rg" {
				opts.UnlinkRg = true
				opts.UnlinkTools = append(opts.UnlinkTools, "rg")
				if hasEq {
					opts.LinkRgDir = val
				}
				continue
			}
			switch name {
			case "link-grep", "link-find", "link-fd", "link-all":
				tool := strings.TrimPrefix(name, "link-")
				parsed, perr := parseLinkTools(tool)
				if perr != nil {
					return opts, perr
				}
				opts.LinkTools = append(opts.LinkTools, parsed...)
				if hasEq {
					opts.LinkRgDir = val
				}
				continue
			case "unlink-grep", "unlink-find", "unlink-fd", "unlink-all":
				tool := strings.TrimPrefix(name, "unlink-")
				parsed, perr := parseLinkTools(tool)
				if perr != nil {
					return opts, perr
				}
				opts.UnlinkTools = append(opts.UnlinkTools, parsed...)
				if hasEq {
					opts.LinkRgDir = val
				}
				continue
			case "link":
				v, verr := nextVal()
				if verr != nil {
					return opts, verr
				}
				parsed, perr := parseLinkTools(v)
				if perr != nil {
					return opts, perr
				}
				opts.LinkTools = append(opts.LinkTools, parsed...)
				continue
			case "unlink":
				v, verr := nextVal()
				if verr != nil {
					return opts, verr
				}
				parsed, perr := parseLinkTools(v)
				if perr != nil {
					return opts, perr
				}
				opts.UnlinkTools = append(opts.UnlinkTools, parsed...)
				continue
			case "link-dir":
				v, verr := nextVal()
				if verr != nil {
					return opts, verr
				}
				opts.LinkRgDir = v
				continue
			case "link-status":
				opts.LinkStatus = true
				if hasEq {
					opts.LinkRgDir = val
				}
				continue
			case "force-link":
				opts.ForceRg = true
				continue
			}
			if err := applyLongFlag(&opts, name, nextVal); err != nil {
				return opts, err
			}
			continue
		}

		// Short option cluster (-abc, -C3, -ePAT, -niF, -uuu)
		cluster := arg[1:]
		for j := 0; j < len(cluster); j++ {
			ch := cluster[j]
			rest := cluster[j+1:]
			nextVal := func() (string, error) {
				if len(rest) > 0 {
					v := rest
					j = len(cluster) // consume remainder of cluster
					return v, nil
				}
				if i+1 >= len(allArgs) {
					return "", fmt.Errorf("option -%c requires a value", ch)
				}
				i++
				return allArgs[i], nil
			}
			if err := applyShortFlag(&opts, ch, nextVal); err != nil {
				return opts, err
			}
		}
	}

	// Apply -u / -uu / -uuu unrestricted levels
	if opts.Unrestricted >= 1 {
		opts.NoIgnore = true
	}
	if opts.Unrestricted >= 2 {
		opts.Hidden = true
	}
	if opts.Unrestricted >= 3 {
		opts.Binary = true
	}

	// Load patterns from -f files
	for _, pf := range opts.PatternFiles {
		if pf == "-" {
			opts.StdinConsumed = true
		}
		pats, err := readPatternFile(pf)
		if err != nil {
			return opts, fmt.Errorf("failed to read pattern file %s: %w", pf, err)
		}
		opts.Patterns = append(opts.Patterns, pats...)
		opts.explicitPatterns = true
	}

	// Split positionals into PATTERN and PATHs
	if opts.ShowHelp || opts.ShowVer || opts.ShowPCRE2Ver || opts.TypeList || opts.Generate != "" || opts.CacheClear || opts.SetMode != "" || opts.LinkRg || opts.UnlinkRg || len(opts.LinkTools) > 0 || len(opts.UnlinkTools) > 0 || opts.LinkStatus {
		return opts, nil
	}
	if opts.Files {
		opts.Paths = positionals
	} else if opts.explicitPatterns {
		opts.Paths = positionals
	} else {
		if len(positionals) == 0 {
			return opts, fmt.Errorf("ripgrep/ggrep requires a pattern (use --help for usage)")
		}
		opts.Patterns = append(opts.Patterns, positionals[0])
		opts.Paths = positionals[1:]
	}

	// Append paths from --in / --in0
	for _, inPath := range opts.InputFiles {
		if inPath == "-" {
			opts.StdinConsumed = true
		}
		ps, err := readPatternFile(inPath)
		if err != nil {
			return opts, err
		}
		opts.Paths = append(opts.Paths, ps...)
	}
	for _, inPath := range opts.InputFiles0 {
		data, err := os.ReadFile(inPath)
		if err != nil {
			return opts, err
		}
		for p := range strings.SplitSeq(string(data), "\x00") {
			if p != "" {
				opts.Paths = append(opts.Paths, p)
			}
		}
	}

	return opts, nil
}

//go:fix inline
func applyLongFlag(o *Options, name string, nextVal func() (string, error)) error {
	switch name {
	case "help":
		o.ShowHelp = true
	case "version":
		o.ShowVer = true
	case "pcre2-version":
		o.ShowPCRE2Ver = true
	case "type-list":
		o.TypeList = true
	case "generate":
		v, err := nextVal()
		if err != nil {
			return err
		}
		o.Generate = v
	case "set-mode":
		v, err := nextVal()
		if err != nil {
			return fmt.Errorf("--set-mode requires a value (rg, grep, egrep, fgrep, find, fd)")
		}
		if strings.TrimSpace(v) == "" {
			return fmt.Errorf("invalid mode %q (expected one of: rg, grep, egrep, fgrep, find, fd)", v)
		}
		o.SetMode = v
	case "no-config":
		o.NoConfig = true
	case "debug", "trace":
		o.Debug = true
	case "no-messages", "no-ignore-messages":
		o.NoMessages = true

	// Input
	case "regexp":
		v, err := nextVal()
		if err != nil {
			return err
		}
		o.Patterns = append(o.Patterns, v)
		o.explicitPatterns = true
	case "file":
		v, err := nextVal()
		if err != nil {
			return err
		}
		o.PatternFiles = append(o.PatternFiles, v)
		o.explicitPatterns = true
	case "in":
		v, err := nextVal()
		if err != nil {
			return err
		}
		o.InputFiles = append(o.InputFiles, v)
	case "in0":
		v, err := nextVal()
		if err != nil {
			return err
		}
		o.InputFiles0 = append(o.InputFiles0, v)
	case "search-zip":
		o.SearchZip = true
	case "no-search-zip":
		o.SearchZip = false
	case "pre":
		v, err := nextVal()
		if err != nil {
			return err
		}
		o.Pre = v
	case "no-pre":
		o.Pre = ""
	case "pre-glob":
		v, err := nextVal()
		if err != nil {
			return err
		}
		o.PreGlobs = append(o.PreGlobs, v)

	// Search
	case "fixed-strings":
		o.FixedStrings = true
	case "no-fixed-strings":
		o.FixedStrings = false
	case "ignore-case":
		o.IgnoreCase = true
		o.SmartCase = false
	case "case-sensitive", "no-ignore-case":
		o.IgnoreCase = false
		o.SmartCase = false
	case "smart-case":
		o.SmartCase = true
		o.IgnoreCase = false
	case "no-smart-case":
		o.SmartCase = false
	case "invert-match":
		o.InvertMatch = true
	case "no-invert-match":
		o.InvertMatch = false
	case "word-regexp":
		o.WordRegexp = true
	case "no-word-regexp":
		o.WordRegexp = false
	case "line-regexp":
		o.LineRegexp = true
	case "no-line-regexp":
		o.LineRegexp = false
	case "multiline":
		o.Multiline = true
	case "no-multiline":
		o.Multiline = false
	case "multiline-dotall":
		o.MultilineDotall = true
	case "no-multiline-dotall":
		o.MultilineDotall = false
	case "crlf":
		o.CRLF = true
	case "no-crlf":
		o.CRLF = false
	case "null-data":
		o.NullData = true
	case "no-null-data":
		o.NullData = false
	case "no-unicode":
		o.NoUnicode = true
	case "unicode":
		o.NoUnicode = false
	case "text":
		o.Text = true
	case "no-text":
		o.Text = false
	case "binary":
		o.Binary = true
	case "no-binary":
		o.Binary = false
	case "mmap":
		o.UseMmap = new(true)
	case "no-mmap":
		o.UseMmap = new(false)
	case "stop-on-nonmatch":
		o.StopOnNonMatch = true
	case "max-count":
		v, err := nextVal()
		if err != nil {
			return err
		}
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			return fmt.Errorf("invalid --max-count: %q", v)
		}
		o.MaxCount = n
	case "max-bytes":
		v, err := nextVal()
		if err != nil {
			return err
		}
		n, err := parseSize(v)
		if err != nil {
			return fmt.Errorf("invalid --max-bytes: %w", err)
		}
		o.MaxBytes = n
	case "threads":
		v, err := nextVal()
		if err != nil {
			return err
		}
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			return fmt.Errorf("invalid --threads: %q", v)
		}
		o.Threads = n
	case "pcre2", "no-pcre2", "auto-hybrid-regex", "no-auto-hybrid-regex",
		"pcre2-unicode", "no-pcre2-unicode":
		// Accepted for drop-in compatibility; gg uses SIMD + Lazy DFA + RE2 + pure-Go PCRE VM.
	case "no-encoding":
		o.Encoding = "none"
	case "encoding":
		v, err := nextVal()
		if err != nil {
			return err
		}
		o.Encoding = v
	case "engine", "dfa-size-limit", "regex-size-limit":
		_, err := nextVal()
		return err

	// Filter
	case "hidden":
		o.Hidden = true
	case "no-hidden":
		o.Hidden = false
	case "follow":
		o.FollowSymlinks = true
	case "no-follow":
		o.FollowSymlinks = false
	case "glob":
		v, err := nextVal()
		if err != nil {
			return err
		}
		o.Globs = append(o.Globs, v)
	case "iglob":
		v, err := nextVal()
		if err != nil {
			return err
		}
		o.IGlobs = append(o.IGlobs, v)
	case "glob-not":
		v, err := nextVal()
		if err != nil {
			return err
		}
		o.GlobNots = append(o.GlobNots, v)
	case "glob-case-insensitive":
		o.GlobCaseInsensitive = true
	case "no-glob-case-insensitive":
		o.GlobCaseInsensitive = false
	case "ignore-file":
		v, err := nextVal()
		if err != nil {
			return err
		}
		o.ExtraIgnoreFiles = append(o.ExtraIgnoreFiles, v)
	case "ignore-file-case-insensitive":
		o.IgnoreFileCaseInsens = true
	case "no-ignore-file-case-insensitive":
		o.IgnoreFileCaseInsens = false
	case "max-depth":
		v, err := nextVal()
		if err != nil {
			return err
		}
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			return fmt.Errorf("invalid --max-depth: %q", v)
		}
		o.MaxDepth = n
	case "max-filesize":
		v, err := nextVal()
		if err != nil {
			return err
		}
		n, err := parseSize(v)
		if err != nil {
			return fmt.Errorf("invalid --max-filesize: %w", err)
		}
		o.MaxFilesize = n
	case "no-ignore":
		o.NoIgnore = true
	case "ignore":
		o.NoIgnore = false
	case "no-ignore-dot":
		o.NoIgnoreDot = true
	case "no-ignore-exclude":
		o.NoIgnoreExclude = true
	case "no-ignore-files":
		o.NoIgnoreFiles = true
	case "no-ignore-global":
		o.NoIgnoreGlobal = true
	case "no-ignore-parent":
		o.NoIgnoreParent = true
	case "no-ignore-vcs":
		o.NoIgnoreVCS = true
	case "no-require-git":
		o.NoRequireGit = true
	case "one-file-system":
		o.OneFileSystem = true
	case "no-one-file-system":
		o.OneFileSystem = false
	case "type":
		v, err := nextVal()
		if err != nil {
			return err
		}
		o.Types = append(o.Types, v)
	case "type-not":
		v, err := nextVal()
		if err != nil {
			return err
		}
		o.TypesNot = append(o.TypesNot, v)
	case "type-add":
		v, err := nextVal()
		if err != nil {
			return err
		}
		o.TypeAdd = append(o.TypeAdd, v)
	case "type-clear":
		v, err := nextVal()
		if err != nil {
			return err
		}
		o.TypeClear = append(o.TypeClear, v)
	case "unrestricted":
		o.Unrestricted++

	// Output
	case "after-context":
		v, err := nextVal()
		if err != nil {
			return err
		}
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			return fmt.Errorf("invalid --after-context: %q", v)
		}
		o.AfterContext = n
	case "before-context":
		v, err := nextVal()
		if err != nil {
			return err
		}
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			return fmt.Errorf("invalid --before-context: %q", v)
		}
		o.BeforeContext = n
	case "context":
		v, err := nextVal()
		if err != nil {
			return err
		}
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			return fmt.Errorf("invalid --context: %q", v)
		}
		o.BeforeContext = n
		o.AfterContext = n
	case "context-separator":
		v, err := nextVal()
		if err != nil {
			return err
		}
		o.ContextSeparator = v
		o.NoContextSeparator = false
	case "no-context-separator":
		o.NoContextSeparator = true
	case "field-match-separator":
		v, err := nextVal()
		if err != nil {
			return err
		}
		o.FieldMatchSep = v
	case "field-context-separator":
		v, err := nextVal()
		if err != nil {
			return err
		}
		o.FieldContextSep = v
	case "byte-offset":
		o.ByteOffset = true
	case "no-byte-offset":
		o.ByteOffset = false
	case "color":
		v, err := nextVal()
		if err != nil {
			return err
		}
		switch v {
		case "auto", "always", "never", "ansi":
			o.ColorWhen = v
		default:
			return fmt.Errorf("invalid --color value: %q", v)
		}
	case "colors":
		v, err := nextVal()
		if err != nil {
			return err
		}
		o.ColorSpecs = append(o.ColorSpecs, v)
	case "column":
		o.Column = new(true)
	case "no-column":
		o.Column = new(false)
	case "heading":
		o.Heading = new(true)
	case "no-heading":
		o.Heading = new(false)
	case "line-number":
		o.LineNumber = new(true)
	case "no-line-number":
		o.LineNumber = new(false)
	case "max-columns":
		v, err := nextVal()
		if err != nil {
			return err
		}
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			return fmt.Errorf("invalid --max-columns: %q", v)
		}
		o.MaxColumns = n
	case "max-columns-preview":
		o.MaxColumnsPreview = true
	case "no-max-columns-preview":
		o.MaxColumnsPreview = false
	case "null":
		o.NullAfterPath = true
	case "only-matching":
		o.OnlyMatching = true
	case "path-separator":
		v, err := nextVal()
		if err != nil {
			return err
		}
		o.PathSeparator = v
	case "passthru":
		o.Passthru = true
	case "pretty":
		o.Pretty = true
	case "quiet":
		o.Quiet = true
	case "replace":
		v, err := nextVal()
		if err != nil {
			return err
		}
		o.Replace = &v
	case "sort":
		v, err := nextVal()
		if err != nil {
			return err
		}
		if v == "none" {
			o.SortBy = ""
		} else {
			o.SortBy = v
			o.SortReverse = false
		}
	case "sortr":
		v, err := nextVal()
		if err != nil {
			return err
		}
		if v == "none" {
			o.SortBy = ""
		} else {
			o.SortBy = v
			o.SortReverse = true
		}
	case "sort-files":
		o.SortBy = "path"
		o.SortReverse = false
	case "no-sort-files":
		o.SortBy = ""
		o.SortReverse = false
	case "trim":
		o.Trim = true
	case "no-trim":
		o.Trim = false
	case "vimgrep":
		o.Vimgrep = true
	case "with-filename":
		o.WithFilename = new(true)
	case "no-filename":
		o.WithFilename = new(false)
	case "include-zero":
		o.IncludeZero = true
	case "no-include-zero":
		o.IncludeZero = false
	case "hyperlink-format":
		v, err := nextVal()
		if err != nil {
			return err
		}
		o.HyperlinkFormat = v
	case "hostname-bin":
		v, err := nextVal()
		if err != nil {
			return err
		}
		o.HostnameBin = v
	case "line-buffered":
		o.LineBuffered = true
		o.BlockBuffered = false
	case "no-line-buffered":
		o.LineBuffered = false
	case "block-buffered":
		o.BlockBuffered = true
		o.LineBuffered = false
	case "no-block-buffered":
		o.BlockBuffered = false

	// Output modes
	case "count":
		o.Count = true
	case "count-matches":
		o.CountMatches = true
	case "files-with-matches":
		o.FilesWithMatches = true
	case "files-without-match":
		o.FilesWithoutMatch = true
	case "json":
		o.JSON = true
	case "no-json":
		o.JSON = false
	case "files":
		o.Files = true
	case "stats":
		o.Stats = true
	case "no-stats":
		o.Stats = false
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
	case "cache-clear":
		o.CacheClear = true
	case "force-rg":
		o.ForceRg = true

	default:
		return fmt.Errorf("unrecognized flag --%s", name)
	}
	return nil
}

func applyShortFlag(o *Options, ch byte, nextVal func() (string, error)) error {
	switch ch {
	case 'h':
		o.ShowHelp = true
	case 'V':
		o.ShowVer = true
	case 'e':
		v, err := nextVal()
		if err != nil {
			return err
		}
		o.Patterns = append(o.Patterns, v)
		o.explicitPatterns = true
	case 'f':
		v, err := nextVal()
		if err != nil {
			return err
		}
		o.PatternFiles = append(o.PatternFiles, v)
		o.explicitPatterns = true
	case 'F':
		o.FixedStrings = true
	case 'i':
		o.IgnoreCase = true
		o.SmartCase = false
	case 's':
		o.IgnoreCase = false
		o.SmartCase = false
	case 'S':
		o.SmartCase = true
		o.IgnoreCase = false
	case 'v':
		o.InvertMatch = true
	case 'w':
		o.WordRegexp = true
	case 'x':
		o.LineRegexp = true
	case 'U':
		o.Multiline = true
	case 'a':
		o.Text = true
	case 'z':
		o.SearchZip = true
	case 'm':
		v, err := nextVal()
		if err != nil {
			return err
		}
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			return fmt.Errorf("invalid -m: %q", v)
		}
		o.MaxCount = n
	case 'j':
		v, err := nextVal()
		if err != nil {
			return err
		}
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			return fmt.Errorf("invalid -j: %q", v)
		}
		o.Threads = n
	case 'P':
		// Accepted for drop-in compatibility
	case 'E':
		v, err := nextVal()
		if err != nil {
			return err
		}
		o.Encoding = v
	case '.':
		o.Hidden = true
	case 'L':
		o.FollowSymlinks = true
	case 'g':
		v, err := nextVal()
		if err != nil {
			return err
		}
		o.Globs = append(o.Globs, v)
	case 'G':
		v, err := nextVal()
		if err != nil {
			return err
		}
		o.GlobNots = append(o.GlobNots, v)
	case 'd':
		v, err := nextVal()
		if err != nil {
			return err
		}
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			return fmt.Errorf("invalid -d: %q", v)
		}
		o.MaxDepth = n
	case 't':
		v, err := nextVal()
		if err != nil {
			return err
		}
		o.Types = append(o.Types, v)
	case 'T':
		v, err := nextVal()
		if err != nil {
			return err
		}
		o.TypesNot = append(o.TypesNot, v)
	case 'u':
		o.Unrestricted++
	case 'A':
		v, err := nextVal()
		if err != nil {
			return err
		}
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			return fmt.Errorf("invalid -A: %q", v)
		}
		o.AfterContext = n
	case 'B':
		v, err := nextVal()
		if err != nil {
			return err
		}
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			return fmt.Errorf("invalid -B: %q", v)
		}
		o.BeforeContext = n
	case 'C':
		v, err := nextVal()
		if err != nil {
			return err
		}
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			return fmt.Errorf("invalid -C: %q", v)
		}
		o.BeforeContext = n
		o.AfterContext = n
	case 'b':
		o.ByteOffset = true
	case 'n':
		o.LineNumber = new(true)
	case 'N':
		o.LineNumber = new(false)
	case 'M':
		v, err := nextVal()
		if err != nil {
			return err
		}
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			return fmt.Errorf("invalid -M: %q", v)
		}
		o.MaxColumns = n
	case '0':
		o.NullAfterPath = true
	case 'o':
		o.OnlyMatching = true
	case 'p':
		o.Pretty = true
	case 'q':
		o.Quiet = true
	case 'r':
		v, err := nextVal()
		if err != nil {
			return err
		}
		o.Replace = &v
	case 'H':
		o.WithFilename = new(true)
	case 'I':
		o.WithFilename = new(false)
	case 'c':
		o.Count = true
	case 'l':
		o.FilesWithMatches = true
	default:
		return fmt.Errorf("unrecognized flag -%c", ch)
	}
	return nil
}

func parseSize(s string) (int64, error) {
	s = strings.TrimSpace(s)
	if len(s) == 0 {
		return 0, fmt.Errorf("empty size")
	}
	mult := int64(1)
	last := s[len(s)-1]
	switch last {
	case 'K', 'k':
		mult = 1024
		s = s[:len(s)-1]
	case 'M', 'm':
		mult = 1024 * 1024
		s = s[:len(s)-1]
	case 'G', 'g':
		mult = 1024 * 1024 * 1024
		s = s[:len(s)-1]
	}
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil || n < 0 {
		return 0, fmt.Errorf("invalid size %q", s)
	}
	return n * mult, nil
}

func readPatternFile(path string) ([]string, error) {
	var f *os.File
	var err error
	if path == "-" {
		f = os.Stdin
	} else {
		f, err = os.Open(path)
		if err != nil {
			return nil, err
		}
		defer f.Close()
	}
	var pats []string
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		pats = append(pats, sc.Text())
	}
	return pats, sc.Err()
}

func readConfigFile(path string) ([]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var args []string
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		args = append(args, line)
	}
	return args, sc.Err()
}
