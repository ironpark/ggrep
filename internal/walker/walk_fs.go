package walker

import (
	"fmt"
	"io/fs"
	"path"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/ironpark/ggrep/internal/ignore"
)

type fsDirJob struct {
	fsPath      string // valid io/fs path (e.g. ".", "a/b")
	displayPath string // formatted display path ("" for implicit ".")
	depth       int
	scope       *ignore.Scope
	inGitRepo   bool
}

// WalkFS traverses paths within fsys in parallel, applying the same ignore, hidden,
// glob, file-type, max-depth, max-filesize, and sorting rules as Walk.
// visit receives (workerID, fsPath, displayPath); returning false stops traversal early.
func WalkFS(fsys fs.FS, cfg Config, visit func(workerID int, fsPath, displayPath string) bool) {
	if fsys == nil {
		return
	}
	threads := cfg.Threads
	if threads <= 0 {
		threads = runtime.GOMAXPROCS(0)
	}
	if threads < 1 {
		threads = 1
	}

	// Handle deterministic sorting
	if cfg.SortBy != "" {
		var mu sync.Mutex
		type item struct {
			fsPath  string
			display string
		}
		var items []item
		cfgCopy := cfg
		cfgCopy.SortBy = ""
		WalkFS(fsys, cfgCopy, func(_ int, fsPath, displayPath string) bool {
			mu.Lock()
			items = append(items, item{fsPath: fsPath, display: displayPath})
			mu.Unlock()
			return true
		})
		sort.Slice(items, func(i, j int) bool {
			less := false
			switch cfg.SortBy {
			case "modified":
				si, ei := fs.Stat(fsys, items[i].fsPath)
				sj, ej := fs.Stat(fsys, items[j].fsPath)
				if ei == nil && ej == nil && !si.ModTime().Equal(sj.ModTime()) {
					less = si.ModTime().Before(sj.ModTime())
				} else {
					less = items[i].display < items[j].display
				}
			default:
				less = items[i].display < items[j].display
			}
			if cfg.SortReverse {
				return !less
			}
			return less
		})
		for _, it := range items {
			if !visit(0, it.fsPath, it.display) {
				return
			}
		}
		return
	}

	var (
		mu       sync.Mutex
		cond     = sync.NewCond(&mu)
		queue    []fsDirJob
		inFlight int
		stopped  atomic.Bool
	)

	pushDir := func(j fsDirJob) {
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

	for _, rawP := range paths {
		if stopped.Load() {
			return
		}
		p := cleanFSPath(rawP)
		fi, err := fs.Stat(fsys, p)
		if err != nil {
			if !cfg.NoMessages && cfg.ErrWriter != nil {
				fmt.Fprintf(cfg.ErrWriter, "gg: %s: %v\n", rawP, err)
			}
			continue
		}
		if !fi.IsDir() {
			if !visit(0, p, formatFSDisplay(p, cfg.PathSeparator)) {
				return
			}
			continue
		}

		dispRoot := p
		if implicitDot && p == "." {
			dispRoot = ""
		} else if p == "." && rawP == "." {
			dispRoot = ""
		}

		scope, inGit := buildFSParentScope(fsys, p, cfg)
		pushDir(fsDirJob{
			fsPath:      p,
			displayPath: dispRoot,
			depth:       0,
			scope:       scope,
			inGitRepo:   inGit,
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
				job := queue[len(queue)-1]
				queue = queue[:len(queue)-1]
				inFlight++
				mu.Unlock()

				processFSDir(fsys, workerID, job, &cfg, &stopped, pushDir, visit)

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

func processFSDir(
	fsys fs.FS,
	workerID int,
	job fsDirJob,
	cfg *Config,
	stopped *atomic.Bool,
	pushDir func(fsDirJob),
	visit func(workerID int, fsPath, displayPath string) bool,
) {
	entries, err := fs.ReadDir(fsys, job.fsPath)
	if err != nil {
		if !cfg.NoMessages && cfg.ErrWriter != nil {
			fmt.Fprintf(cfg.ErrWriter, "gg: %s: %v\n", job.fsPath, err)
		}
		return
	}

	inGit := job.inGitRepo
	scope := job.scope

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

		var localRules []ignore.Rule
		if hasGitDir && !cfg.NoIgnoreVCS && !cfg.NoIgnoreExclude {
			if r, rerr := ignore.ParseFSFile(fsys, joinFS(job.fsPath, ".git/info/exclude"), cfg.IgnoreFileCaseInsens); rerr == nil {
				localRules = append(localRules, r...)
			}
		}
		if hasGitIgnore && !cfg.NoIgnoreVCS && (inGit || cfg.NoRequireGit) {
			if r, rerr := ignore.ParseFSFile(fsys, joinFS(job.fsPath, ".gitignore"), cfg.IgnoreFileCaseInsens); rerr == nil {
				localRules = append(localRules, r...)
			}
		}
		if hasDotIgnore && !cfg.NoIgnoreDot {
			if r, rerr := ignore.ParseFSFile(fsys, joinFS(job.fsPath, ".ignore"), cfg.IgnoreFileCaseInsens); rerr == nil {
				localRules = append(localRules, r...)
			}
		}
		if hasRgIgnore && !cfg.NoIgnoreDot {
			if r, rerr := ignore.ParseFSFile(fsys, joinFS(job.fsPath, ".rgignore"), cfg.IgnoreFileCaseInsens); rerr == nil {
				localRules = append(localRules, r...)
			}
		}
		if len(localRules) > 0 {
			scope = ignore.NewScope(scope, job.fsPath, localRules)
		}
	}

	for _, ent := range entries {
		if stopped.Load() {
			return
		}
		name := ent.Name()
		isHidden := len(name) > 0 && name[0] == '.'
		if isHidden && !cfg.Hidden && cfg.GlobFilter == nil && !scope.HasHiddenWhitelist() {
			continue
		}

		isDir := ent.IsDir()
		if isDir && name == ".git" {
			continue
		}

		childFS := joinFS(job.fsPath, name)
		childDisp := joinFSDisplay(job.displayPath, name, cfg.PathSeparator)

		globDecision := ignore.NoMatch
		if cfg.GlobFilter != nil {
			globDecision = cfg.GlobFilter.Match(childDisp, name, isDir)
			if globDecision == ignore.Ignored {
				continue
			}
		}

		ignoreDecision := ignore.NoMatch
		if !cfg.NoIgnore && scope != nil && globDecision != ignore.Whitelisted {
			ignoreDecision = scope.Match(childFS, name, isDir)
			if ignoreDecision == ignore.Ignored {
				continue
			}
		}

		if isHidden && !cfg.Hidden && globDecision != ignore.Whitelisted && ignoreDecision != ignore.Whitelisted {
			continue
		}

		if isDir {
			if cfg.MaxDepth > 0 && job.depth+1 >= cfg.MaxDepth {
				continue
			}
			pushDir(fsDirJob{
				fsPath:      childFS,
				displayPath: childDisp,
				depth:       job.depth + 1,
				scope:       scope,
				inGitRepo:   inGit,
			})
			continue
		}

		if cfg.TypeFilter != nil && !cfg.TypeFilter.Match(name) {
			continue
		}

		if cfg.MaxFilesize > 0 {
			if fi, serr := ent.Info(); serr == nil && fi.Size() > cfg.MaxFilesize {
				continue
			}
		}

		if !visit(workerID, childFS, childDisp) {
			stopped.Store(true)
			return
		}
	}
}

// buildFSParentScope walks ancestor directories up to "." inside fsys to detect .git
// and load parent ignore rules unless NoIgnoreParent is set.
func buildFSParentScope(fsys fs.FS, startDir string, cfg Config) (*ignore.Scope, bool) {
	if cfg.NoIgnore {
		return nil, false
	}
	var ancestors []string
	inGit := false

	cur := startDir
	for {
		if _, err := fs.Stat(fsys, joinFS(cur, ".git")); err == nil {
			inGit = true
			if cur != startDir {
				ancestors = append(ancestors, cur)
			}
			break
		}
		if cur == "." {
			break
		}
		if cur != startDir {
			ancestors = append(ancestors, cur)
		}
		cur = path.Dir(cur)
	}

	if cfg.NoIgnoreParent || len(ancestors) == 0 {
		return nil, inGit
	}

	var scope *ignore.Scope
	for _, dir := range slices.Backward(ancestors) {

		var rules []ignore.Rule
		if inGit && !cfg.NoIgnoreVCS && !cfg.NoIgnoreExclude {
			if r, err := ignore.ParseFSFile(fsys, joinFS(dir, ".git/info/exclude"), cfg.IgnoreFileCaseInsens); err == nil {
				rules = append(rules, r...)
			}
		}
		if (inGit || cfg.NoRequireGit) && !cfg.NoIgnoreVCS {
			if r, err := ignore.ParseFSFile(fsys, joinFS(dir, ".gitignore"), cfg.IgnoreFileCaseInsens); err == nil {
				rules = append(rules, r...)
			}
		}
		if !cfg.NoIgnoreDot {
			if r, err := ignore.ParseFSFile(fsys, joinFS(dir, ".ignore"), cfg.IgnoreFileCaseInsens); err == nil {
				rules = append(rules, r...)
			}
			if r, err := ignore.ParseFSFile(fsys, joinFS(dir, ".rgignore"), cfg.IgnoreFileCaseInsens); err == nil {
				rules = append(rules, r...)
			}
		}
		if len(rules) > 0 {
			scope = ignore.NewScope(scope, dir, rules)
		}
	}
	return scope, inGit
}

func cleanFSPath(p string) string {
	p = strings.ReplaceAll(p, "\\", "/")
	p = strings.TrimPrefix(p, "/")
	p = path.Clean(p)
	if p == "" || p == "/" {
		return "."
	}
	return p
}

func joinFS(dir, name string) string {
	if dir == "" || dir == "." {
		return name
	}
	return dir + "/" + name
}

func joinFSDisplay(dir, name, customSep string) string {
	sep := "/"
	if customSep != "" {
		sep = customSep
	}
	if dir == "" || dir == "." {
		return name
	}
	return dir + sep + name
}

func formatFSDisplay(p, customSep string) string {
	if customSep == "" || customSep == "/" {
		return p
	}
	return strings.ReplaceAll(p, "/", customSep)
}
