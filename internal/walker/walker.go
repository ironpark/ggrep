package walker

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/ironpark/ggrep/internal/ignore"
	"github.com/ironpark/ggrep/internal/types"
)

// Config controls directory traversal and file filtering.
type Config struct {
	Paths                  []string
	Threads                int
	Hidden                 bool
	FollowSymlinks         bool
	MaxDepth               int // 0 means unlimited
	MaxFilesize            int64
	OneFileSystem          bool
	NoIgnore               bool
	NoIgnoreDot            bool
	NoIgnoreVCS            bool
	NoIgnoreParent         bool
	NoIgnoreGlobal         bool
	NoIgnoreExclude        bool
	NoIgnoreFiles          bool
	NoRequireGit           bool
	IgnoreFileCaseInsens   bool
	ExtraIgnoreFiles       []string
	GlobFilter             *ignore.CLIGlobFilter
	TypeFilter             *types.Matcher
	SortBy                 string // "", "path", "modified", "accessed", "created"
	SortReverse            bool
	NoMessages             bool
	PathSeparator          string
	ErrWriter              io.Writer
}

type dirJob struct {
	diskPath    string // real path on filesystem
	displayPath string // formatted path for output ("" for implicit ".")
	depth       int
	scope       *ignore.Scope
	inGitRepo   bool
	rootDev     uint64
	hasRootDev  bool
}

// Walk traverses Config.Paths in parallel and invokes visit(workerID, diskPath, displayPath)
// for each matching file. If visit returns false, traversal stops early (e.g. for -q).
func Walk(cfg Config, visit func(workerID int, diskPath, displayPath string) bool) {
	threads := cfg.Threads
	if threads <= 0 {
		threads = runtime.GOMAXPROCS(0)
	}
	if threads < 1 {
		threads = 1
	}

	// If sorting is requested, collect all files first, sort, then dispatch.
	if cfg.SortBy != "" {
		var mu sync.Mutex
		type fileItem struct {
			disk    string
			display string
		}
		var files []fileItem
		cfgCopy := cfg
		cfgCopy.SortBy = ""
		Walk(cfgCopy, func(_ int, diskPath, displayPath string) bool {
			mu.Lock()
			files = append(files, fileItem{disk: diskPath, display: displayPath})
			mu.Unlock()
			return true
		})

		sort.Slice(files, func(i, j int) bool {
			less := false
			switch cfg.SortBy {
			case "modified":
				si, ei := os.Stat(files[i].disk)
				sj, ej := os.Stat(files[j].disk)
				if ei == nil && ej == nil {
					if !si.ModTime().Equal(sj.ModTime()) {
						less = si.ModTime().Before(sj.ModTime())
					} else {
						less = files[i].display < files[j].display
					}
				} else {
					less = files[i].display < files[j].display
				}
			default:
				less = files[i].display < files[j].display
			}
			if cfg.SortReverse {
				return !less
			}
			return less
		})

		for _, f := range files {
			if !visit(0, f.disk, f.display) {
				return
			}
		}
		return
	}

	// Build base global ignore scope.
	var baseScope *ignore.Scope
	if !cfg.NoIgnore {
		var globalRules []ignore.Rule
		if !cfg.NoIgnoreGlobal && !cfg.NoIgnoreVCS {
			globalRules = append(globalRules, ignore.LoadGlobalGitignore(cfg.IgnoreFileCaseInsens)...)
		}
		if !cfg.NoIgnoreFiles {
			for _, igPath := range cfg.ExtraIgnoreFiles {
				if rules, err := ignore.ParseFile(igPath, cfg.IgnoreFileCaseInsens); err == nil {
					globalRules = append(globalRules, rules...)
				} else if !cfg.NoMessages && cfg.ErrWriter != nil {
					fmt.Fprintf(cfg.ErrWriter, "ggrep: %s: %v\n", igPath, err)
				}
			}
		}
		if len(globalRules) > 0 {
			baseScope = &ignore.Scope{BaseDir: "", Rules: globalRules}
		}
	}

	var (
		mu       sync.Mutex
		cond     = sync.NewCond(&mu)
		queue    []dirJob
		inFlight int
		stopped  atomic.Bool
	)

	// Guard against symlink cycles when FollowSymlinks is enabled.
	var seenDirs sync.Map

	pushDir := func(j dirJob) {
		mu.Lock()
		queue = append(queue, j)
		mu.Unlock()
		cond.Signal()
	}

	paths := cfg.Paths
	implicitDot := false
	if len(paths) == 0 {
		paths = []string{"."}
		implicitDot = true
	}

	// Process top-level CLI arguments synchronously (files directly, dirs pushed to queue).
	for _, p := range paths {
		if stopped.Load() {
			return
		}
		var fi os.FileInfo
		var err error
		if cfg.FollowSymlinks {
			fi, err = os.Stat(p)
		} else {
			fi, err = os.Lstat(p)
			if err == nil && fi.Mode()&os.ModeSymlink != 0 {
				// Ripgrep always follows symlinks explicitly passed on the CLI.
				if targetInfo, serr := os.Stat(p); serr == nil {
					fi = targetInfo
				}
			}
		}
		if err != nil {
			if !cfg.NoMessages && cfg.ErrWriter != nil {
				fmt.Fprintf(cfg.ErrWriter, "ggrep: %s: %v\n", p, err)
			}
			continue
		}

		if !fi.IsDir() {
			// Explicit file on CLI: always visit (ripgrep skips ignore/hidden filters for explicit files).
			disp := formatPathSep(p, cfg.PathSeparator)
			if !visit(0, p, disp) {
				return
			}
			continue
		}

		// Directory argument
		dispRoot := p
		if implicitDot && p == "." {
			dispRoot = ""
		} else {
			dispRoot = strings.TrimRight(p, string(filepath.Separator))
			if dispRoot == "" && strings.HasPrefix(p, string(filepath.Separator)) {
				dispRoot = string(filepath.Separator)
			}
		}

		scope, inGit := buildParentScope(p, baseScope, cfg)
		var rootDev uint64
		var hasRootDev bool
		if cfg.OneFileSystem {
			rootDev, hasRootDev = getDeviceID(fi)
		}
		if cfg.FollowSymlinks {
			if realP, rerr := filepath.EvalSymlinks(p); rerr == nil {
				seenDirs.Store(realP, struct{}{})
			}
		}
		pushDir(dirJob{
			diskPath:    p,
			displayPath: dispRoot,
			depth:       0,
			scope:       scope,
			inGitRepo:   inGit,
			rootDev:     rootDev,
			hasRootDev:  hasRootDev,
		})
	}

	mu.Lock()
	hasWork := len(queue) > 0
	mu.Unlock()
	if !hasWork {
		return
	}

	var wg sync.WaitGroup
	wg.Add(threads)

	for wid := 0; wid < threads; wid++ {
		go func(workerID int) {
			defer wg.Done()
			for {
				mu.Lock()
				for len(queue) == 0 && inFlight > 0 && !stopped.Load() {
					cond.Wait()
				}
				if stopped.Load() || (len(queue) == 0 && inFlight == 0) {
					cond.Broadcast()
					mu.Unlock()
					return
				}
				// Pop LIFO for better locality
				job := queue[len(queue)-1]
				queue = queue[:len(queue)-1]
				inFlight++
				mu.Unlock()

				processDir(workerID, job, &cfg, &stopped, &seenDirs, pushDir, visit)

				mu.Lock()
				inFlight--
				if inFlight == 0 && len(queue) == 0 {
					cond.Broadcast()
				}
				mu.Unlock()
			}
		}(wid)
	}

	wg.Wait()
}

func processDir(
	workerID int,
	job dirJob,
	cfg *Config,
	stopped *atomic.Bool,
	seenDirs *sync.Map,
	pushDir func(dirJob),
	visit func(workerID int, diskPath, displayPath string) bool,
) {
	f, err := os.Open(job.diskPath)
	if err != nil {
		if !cfg.NoMessages && cfg.ErrWriter != nil {
			fmt.Fprintf(cfg.ErrWriter, "ggrep: %s: %v\n", job.diskPath, err)
		}
		return
	}
	entries, err := f.ReadDir(-1)
	f.Close()
	if err != nil {
		if !cfg.NoMessages && cfg.ErrWriter != nil {
			fmt.Fprintf(cfg.ErrWriter, "ggrep: %s: %v\n", job.diskPath, err)
		}
		return
	}

	inGit := job.inGitRepo
	scope := job.scope

	// Check for .git and local ignore files inside this directory without extra stat calls!
	if !cfg.NoIgnore {
		hasGitDir := false
		hasGitIgnore := false
		hasDotIgnore := false
		hasRgIgnore := false
		for _, ent := range entries {
			switch ent.Name() {
			case ".git":
				hasGitDir = true
			case ".gitignore":
				hasGitIgnore = true
			case ".ignore":
				hasDotIgnore = true
			case ".rgignore":
				hasRgIgnore = true
			}
		}
		if hasGitDir {
			inGit = true
		}

		// Load in increasing precedence order (later rules override earlier rules in Scope.Match):
		// .git/info/exclude -> .gitignore -> .ignore -> .rgignore
		var localRules []ignore.Rule
		if hasGitDir && !cfg.NoIgnoreVCS && !cfg.NoIgnoreExclude {
			excludePath := filepath.Join(job.diskPath, ".git", "info", "exclude")
			if rules, rerr := ignore.ParseFile(excludePath, cfg.IgnoreFileCaseInsens); rerr == nil {
				localRules = append(localRules, rules...)
			}
		}
		if hasGitIgnore && !cfg.NoIgnoreVCS && (inGit || cfg.NoRequireGit) {
			if rules, rerr := ignore.ParseFile(filepath.Join(job.diskPath, ".gitignore"), cfg.IgnoreFileCaseInsens); rerr == nil {
				localRules = append(localRules, rules...)
			}
		}
		if hasDotIgnore && !cfg.NoIgnoreDot {
			if rules, rerr := ignore.ParseFile(filepath.Join(job.diskPath, ".ignore"), cfg.IgnoreFileCaseInsens); rerr == nil {
				localRules = append(localRules, rules...)
			}
		}
		if hasRgIgnore && !cfg.NoIgnoreDot {
			if rules, rerr := ignore.ParseFile(filepath.Join(job.diskPath, ".rgignore"), cfg.IgnoreFileCaseInsens); rerr == nil {
				localRules = append(localRules, rules...)
			}
		}
		if len(localRules) > 0 {
			scope = &ignore.Scope{
				Parent:  scope,
				BaseDir: job.diskPath,
				Rules:   localRules,
			}
		}
	}

	for _, ent := range entries {
		if stopped.Load() {
			return
		}
		name := ent.Name()

		// Always skip .git directory unless explicitly hidden+noignore? Even with --hidden, ripgrep skips .git unless -g overrides.
		isHidden := len(name) > 0 && name[0] == '.'
		if isHidden && !cfg.Hidden {
			// CLI glob whitelist can still rescue a hidden entry if explicitly matched, else skip fast!
			if cfg.GlobFilter == nil {
				continue
			}
		}

		entType := ent.Type()
		isDir := entType.IsDir()
		isSymlink := entType&os.ModeSymlink != 0

		childDisk := joinFast(job.diskPath, name)
		childDisp := joinDisplay(job.displayPath, name, cfg.PathSeparator)

		if isSymlink {
			if !cfg.FollowSymlinks {
				continue
			}
			fi, serr := os.Stat(childDisk)
			if serr != nil {
				continue
			}
			isDir = fi.IsDir()
			if isDir {
				if realP, rerr := filepath.EvalSymlinks(childDisk); rerr == nil {
					if _, loaded := seenDirs.LoadOrStore(realP, struct{}{}); loaded {
						continue // symlink cycle!
					}
				}
			}
		} else if entType == 0 {
			// Unknown d_type (some filesystems)
			fi, serr := ent.Info()
			if serr != nil {
				continue
			}
			isDir = fi.IsDir()
		}

		// Skip .git directories by default (ripgrep skips .git even when --hidden is set unless overridden)
		if isDir && name == ".git" {
			continue
		}

		// CLI glob evaluation (highest precedence)
		globDecision := ignore.NoMatch
		if cfg.GlobFilter != nil {
			globDecision = cfg.GlobFilter.Match(childDisp, name, isDir)
			if globDecision == ignore.Ignored {
				continue
			}
		}

		// Hidden check (after glob whitelist check)
		if isHidden && !cfg.Hidden && globDecision != ignore.Whitelisted {
			continue
		}

		// Ignore rules (.gitignore / .ignore / .rgignore) unless whitelisted by CLI glob
		if !cfg.NoIgnore && scope != nil && globDecision != ignore.Whitelisted {
			if scope.Match(childDisk, name, isDir) == ignore.Ignored {
				continue
			}
		}

		if isDir {
			if cfg.MaxDepth > 0 && job.depth+1 >= cfg.MaxDepth {
				continue
			}
			if cfg.OneFileSystem && job.hasRootDev {
				if fi, serr := ent.Info(); serr == nil {
					if dev, ok := getDeviceID(fi); ok && dev != job.rootDev {
						continue
					}
				}
			}
			pushDir(dirJob{
				diskPath:    childDisk,
				displayPath: childDisp,
				depth:       job.depth + 1,
				scope:       scope,
				inGitRepo:   inGit,
				rootDev:     job.rootDev,
				hasRootDev:  job.hasRootDev,
			})
			continue
		}

		// Regular file filtering
		if !entType.IsRegular() && !isSymlink {
			// Skip FIFOs, sockets, device nodes
			if fi, serr := ent.Info(); serr != nil || !fi.Mode().IsRegular() {
				continue
			}
		}

		if cfg.TypeFilter != nil && !cfg.TypeFilter.Match(name) {
			continue
		}

		if cfg.MaxFilesize > 0 {
			if fi, serr := ent.Info(); serr == nil && fi.Size() > cfg.MaxFilesize {
				continue
			}
		}

		if !visit(workerID, childDisk, childDisp) {
			stopped.Store(true)
			return
		}
	}
}

// buildParentScope walks upward from startDir to detect whether startDir is inside a git repo
// and loads parent .gitignore / .ignore / .rgignore files unless --no-ignore-parent is set.
func buildParentScope(startDir string, base *ignore.Scope, cfg Config) (*ignore.Scope, bool) {
	if cfg.NoIgnore {
		return base, false
	}
	absDir, err := filepath.Abs(startDir)
	if err != nil {
		return base, false
	}

	// Collect ancestor directories up to filesystem root or git root.
	var ancestors []string
	inGit := false
	cur := absDir
	for {
		if _, err := os.Stat(filepath.Join(cur, ".git")); err == nil {
			inGit = true
			if cur != absDir {
				ancestors = append(ancestors, cur)
			}
			break
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		if cur != absDir {
			ancestors = append(ancestors, cur)
		}
		cur = parent
	}

	if cfg.NoIgnoreParent || len(ancestors) == 0 {
		return base, inGit
	}

	// Apply ancestors from outermost to innermost so closer parent rules override outer rules.
	scope := base
	for i := len(ancestors) - 1; i >= 0; i-- {
		dir := ancestors[i]
		var rules []ignore.Rule
		if inGit && !cfg.NoIgnoreVCS && !cfg.NoIgnoreExclude {
			if r, err := ignore.ParseFile(filepath.Join(dir, ".git", "info", "exclude"), cfg.IgnoreFileCaseInsens); err == nil {
				rules = append(rules, r...)
			}
		}
		if (inGit || cfg.NoRequireGit) && !cfg.NoIgnoreVCS {
			if r, err := ignore.ParseFile(filepath.Join(dir, ".gitignore"), cfg.IgnoreFileCaseInsens); err == nil {
				rules = append(rules, r...)
			}
		}
		if !cfg.NoIgnoreDot {
			if r, err := ignore.ParseFile(filepath.Join(dir, ".ignore"), cfg.IgnoreFileCaseInsens); err == nil {
				rules = append(rules, r...)
			}
			if r, err := ignore.ParseFile(filepath.Join(dir, ".rgignore"), cfg.IgnoreFileCaseInsens); err == nil {
				rules = append(rules, r...)
			}
		}
		if len(rules) > 0 {
			scope = &ignore.Scope{Parent: scope, BaseDir: dir, Rules: rules}
		}
	}
	return scope, inGit
}

func joinFast(dir, name string) string {
	if dir == "." || dir == "" {
		return name
	}
	if dir[len(dir)-1] == filepath.Separator {
		return dir + name
	}
	return dir + string(filepath.Separator) + name
}

func joinDisplay(dir, name, customSep string) string {
	sep := string(filepath.Separator)
	if customSep != "" {
		sep = customSep
	}
	if dir == "" {
		return name
	}
	if strings.HasSuffix(dir, sep) {
		return dir + name
	}
	return dir + sep + name
}

func formatPathSep(p, customSep string) string {
	if customSep == "" || customSep == string(filepath.Separator) {
		return p
	}
	return strings.ReplaceAll(p, string(filepath.Separator), customSep)
}
