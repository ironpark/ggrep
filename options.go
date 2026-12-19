package ggrep

import "io/fs"

// Option configures a ggrep Engine or top-level Search/Files call.
type Option func(*options)

type options struct {
	// Optional virtual filesystem (embed.FS, fstest.MapFS, zip.Reader, os.DirFS, etc.)
	fsys fs.FS

	// Pattern / matching
	fixedStrings    bool
	ignoreCase      bool
	smartCase       bool
	wordRegexp      bool
	lineRegexp      bool
	invertMatch     bool
	multiline       bool
	multilineDotall bool
	crlf            bool
	nullData        bool
	noUnicode       bool
	replace         *string

	// Search behavior
	beforeContext int
	afterContext  int
	maxCount      int
	maxBytes      int64
	useMmap       bool
	searchZip     bool
	binaryText    bool
	threads       int

	// Directory traversal / filtering
	hidden               bool
	followSymlinks       bool
	maxDepth             int
	maxFilesize          int64
	oneFileSystem        bool
	noIgnore             bool
	noIgnoreDot          bool
	noIgnoreVCS          bool
	noIgnoreParent       bool
	noIgnoreGlobal       bool
	noIgnoreExclude      bool
	noRequireGit         bool
	ignoreFileCaseInsens bool
	extraIgnoreFiles     []string
	globs                []string
	iglobs               []string
	globNots             []string
	globCaseInsensitive  bool
	types                []string
	typesNot             []string
	typeAdd              []string
	typeClear            []string
	sortBy               string
	sortReverse          bool
	unrestricted         int
	errHandler           func(path string, err error)
}

func defaultOptions() options {
	return options{
		useMmap: true,
	}
}

func applyOptions(opts []Option) options {
	o := defaultOptions()
	for _, fn := range opts {
		if fn != nil {
			fn(&o)
		}
	}
	if o.unrestricted >= 1 {
		o.noIgnore = true
	}
	if o.unrestricted >= 2 {
		o.hidden = true
	}
	if o.unrestricted >= 3 {
		o.binaryText = true
	}
	return o
}

// --- Pattern & matching options ---

// WithFixedStrings treats patterns as literal strings rather than regular expressions (-F).
func WithFixedStrings() Option {
	return func(o *options) { o.fixedStrings = true }
}

// WithIgnoreCase enables case-insensitive matching (-i).
func WithIgnoreCase() Option {
	return func(o *options) {
		o.ignoreCase = true
		o.smartCase = false
	}
}

// WithSmartCase enables case-insensitive matching when patterns contain no uppercase letters (-S).
func WithSmartCase() Option {
	return func(o *options) {
		o.smartCase = true
		o.ignoreCase = false
	}
}

// WithWordRegexp matches only whole words surrounded by word boundaries (-w).
func WithWordRegexp() Option {
	return func(o *options) { o.wordRegexp = true }
}

// WithLineRegexp matches only complete lines (-x).
func WithLineRegexp() Option {
	return func(o *options) { o.lineRegexp = true }
}

// WithInvertMatch selects non-matching lines (-v).
func WithInvertMatch() Option {
	return func(o *options) { o.invertMatch = true }
}

// WithMultiline enables matching across multiple lines (-U).
func WithMultiline() Option {
	return func(o *options) { o.multiline = true }
}

// WithMultilineDotall allows '.' to match newlines when multiline mode is enabled (--multiline-dotall).
func WithMultilineDotall() Option {
	return func(o *options) {
		o.multiline = true
		o.multilineDotall = true
	}
}

// WithCRLF treats CRLF (\r\n) as line terminators (--crlf).
func WithCRLF() Option {
	return func(o *options) { o.crlf = true }
}

// WithNullData uses NUL (\x00) instead of newline (\n) as the line terminator (--null-data).
func WithNullData() Option {
	return func(o *options) { o.nullData = true }
}

// WithNoUnicode disables Unicode mode for character classes and word boundaries (--no-unicode).
func WithNoUnicode() Option {
	return func(o *options) { o.noUnicode = true }
}

// WithReplace configures replacement text for ReplaceLine (-r).
func WithReplace(text string) Option {
	return func(o *options) {
		o.replace = new(text)
	}
}

// --- Search & context options ---

// WithContext includes n lines before and after each match (-C).
func WithContext(n int) Option {
	return func(o *options) {
		if n < 0 {
			n = 0
		}
		o.beforeContext = n
		o.afterContext = n
	}
}

// WithBeforeContext includes n lines before each match (-B).
func WithBeforeContext(n int) Option {
	return func(o *options) {
		if n < 0 {
			n = 0
		}
		o.beforeContext = n
	}
}

// WithAfterContext includes n lines after each match (-A).
func WithAfterContext(n int) Option {
	return func(o *options) {
		if n < 0 {
			n = 0
		}
		o.afterContext = n
	}
}

// WithMaxCount limits the number of matching lines returned per file (-m).
func WithMaxCount(n int) Option {
	return func(o *options) { o.maxCount = n }
}

// WithMaxBytes limits the number of bytes examined per file (--max-bytes).
func WithMaxBytes(n int64) Option {
	return func(o *options) { o.maxBytes = n }
}

// WithMmap enables or disables memory-mapped I/O for files >= 64 KB (--mmap / --no-mmap).
func WithMmap(enabled bool) Option {
	return func(o *options) { o.useMmap = enabled }
}

// WithSearchZip enables searching inside gzip and bzip2 compressed files (-z).
func WithSearchZip() Option {
	return func(o *options) { o.searchZip = true }
}

// WithText searches binary files (containing NUL bytes) as plain text (-a).
func WithText() Option {
	return func(o *options) { o.binaryText = true }
}

// WithThreads sets the number of parallel worker goroutines (-j).
// Defaults to min(runtime.GOMAXPROCS(0), 12).
func WithThreads(n int) Option {
	return func(o *options) { o.threads = n }
}

// --- Traversal & filter options ---

// WithHidden searches hidden files and directories (-.).
func WithHidden() Option {
	return func(o *options) { o.hidden = true }
}

// WithFollowSymlinks follows symbolic links during directory traversal (-L).
func WithFollowSymlinks() Option {
	return func(o *options) { o.followSymlinks = true }
}

// WithMaxDepth limits directory recursion depth (-d).
func WithMaxDepth(n int) Option {
	return func(o *options) { o.maxDepth = n }
}

// WithMaxFilesize ignores files larger than n bytes (--max-filesize).
func WithMaxFilesize(n int64) Option {
	return func(o *options) { o.maxFilesize = n }
}

// WithOneFileSystem skips directories on different filesystems (--one-file-system).
func WithOneFileSystem() Option {
	return func(o *options) { o.oneFileSystem = true }
}

// WithNoIgnore disables all ignore files (.gitignore, .ignore, .rgignore, global) (--no-ignore).
func WithNoIgnore() Option {
	return func(o *options) { o.noIgnore = true }
}

// WithNoIgnoreDot disables .ignore and .rgignore files (--no-ignore-dot).
func WithNoIgnoreDot() Option {
	return func(o *options) { o.noIgnoreDot = true }
}

// WithNoIgnoreVCS disables .gitignore and VCS exclusion files (--no-ignore-vcs).
func WithNoIgnoreVCS() Option {
	return func(o *options) { o.noIgnoreVCS = true }
}

// WithNoIgnoreParent disables ignore files from parent directories (--no-ignore-parent).
func WithNoIgnoreParent() Option {
	return func(o *options) { o.noIgnoreParent = true }
}

// WithNoIgnoreGlobal disables the user's global gitignore (--no-ignore-global).
func WithNoIgnoreGlobal() Option {
	return func(o *options) { o.noIgnoreGlobal = true }
}

// WithNoRequireGit honors .gitignore files even outside of a git repository (--no-require-git).
func WithNoRequireGit() Option {
	return func(o *options) { o.noRequireGit = true }
}

// WithIgnoreFile adds extra gitignore-format ignore file paths (--ignore-file).
func WithIgnoreFile(paths ...string) Option {
	return func(o *options) { o.extraIgnoreFiles = append(o.extraIgnoreFiles, paths...) }
}

// WithUnrestricted reduces smart filtering: 1 (-u) = no ignore, 2 (-uu) = +hidden, 3 (-uuu) = +binary.
func WithUnrestricted(level int) Option {
	return func(o *options) { o.unrestricted = level }
}

// WithGlobs includes or excludes paths using ripgrep glob syntax (-g, e.g. "*.go", "!*_test.go").
func WithGlobs(globs ...string) Option {
	return func(o *options) { o.globs = append(o.globs, globs...) }
}

// WithIGlobs includes or excludes paths using case-insensitive globs (--iglob).
func WithIGlobs(globs ...string) Option {
	return func(o *options) { o.iglobs = append(o.iglobs, globs...) }
}

// WithGlobNot excludes paths matching the given globs (-G).
func WithGlobNot(globs ...string) Option {
	return func(o *options) { o.globNots = append(o.globNots, globs...) }
}

// WithTypes restricts searching to built-in or custom ripgrep file types (-t, e.g. "go", "rust", "py").
func WithTypes(fileTypes ...string) Option {
	return func(o *options) { o.types = append(o.types, fileTypes...) }
}

// WithTypesNot excludes built-in or custom ripgrep file types (-T).
func WithTypesNot(fileTypes ...string) Option {
	return func(o *options) { o.typesNot = append(o.typesNot, fileTypes...) }
}

// WithTypeAdd registers a custom file type spec in "NAME:GLOB" format (--type-add).
func WithTypeAdd(spec string) Option {
	return func(o *options) { o.typeAdd = append(o.typeAdd, spec) }
}

// WithSort sorts file traversal order by "path" or "modified" (--sort / --sortr).
func WithSort(by string, reverse bool) Option {
	return func(o *options) {
		o.sortBy = by
		o.sortReverse = reverse
	}
}

// WithFS binds an io/fs.FS (such as embed.FS, testing/fstest.MapFS, zip.Reader, or os.DirFS)
// as the default filesystem for Search, SearchFunc, SearchFile, Walk, and Files calls.
func WithFS(fsys fs.FS) Option {
	return func(o *options) { o.fsys = fsys }
}

// WithErrorHandler registers a callback invoked whenever a file or directory cannot be read
// during Search, SearchFunc, SearchFS, or SearchFSFunc. Calls are serialized so fn does not
// need external synchronization.
func WithErrorHandler(fn func(path string, err error)) Option {
	return func(o *options) { o.errHandler = fn }
}
