package walker

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"unsafe"

	"github.com/ironpark/ggrep/internal/ignore"
	"github.com/ironpark/ggrep/internal/types"
)

// Config controls directory traversal and file filtering.
type Config struct {
	Paths                []string
	Threads              int
	Hidden               bool
	IncludeGitDir        bool
	FollowSymlinks       bool
	MaxDepth             int // 0 means unlimited
	MaxFilesize          int64
	OneFileSystem        bool
	NoIgnore             bool
	NoIgnoreDot          bool
	NoIgnoreVCS          bool
	NoIgnoreParent       bool
	NoIgnoreGlobal       bool
	NoIgnoreExclude      bool
	NoIgnoreFiles        bool
	NoRequireGit         bool
	IgnoreFileCaseInsens bool
	ExtraIgnoreFiles     []string
	GlobFilter           *ignore.CLIGlobFilter
	TypeFilter           *types.Matcher
	SortBy               string // "", "path", "modified", "accessed", "created"
	SortReverse          bool
	NoMessages           bool
	PathSeparator        string
	ErrWriter            io.Writer
	OnDir                func(diskPath string)
	SkipDir              func(diskPath string) bool
	OnSymlink            func(diskPath string)
	OnErr                func(path string, err error)
}

// FileEntry is a zero-allocation descriptor for a file visited by WalkFast.
// Name and NameBytes are only valid for the duration of the visit callback.
type FileEntry struct {
	DirFD      int    // Open directory FD on darwin/linux when walking a directory (-1 otherwise)
	DiskDir    string // Directory disk path, or full disk path when Explicit == true
	DisplayDir string // Display directory prefix ("" for implicit "."), or full display path when Explicit == true
	Name       string // Zero-copy basename view (empty when Explicit == true)
	NameBytes  []byte // Basename slice inside worker's dirBuf (NUL-terminated at NameBytes[len(NameBytes)])
	PathSep    string // Custom display path separator ("" for OS default)
	Explicit   bool   // True when passed directly as a CLI file path
	KnownReg   bool   // True when confirmed DT_REG by getdirentries/getdents
}

// DiskPath materializes an owned full disk path for this entry.
func (e *FileEntry) DiskPath() string {
	if e.Explicit {
		return e.DiskDir
	}
	if e.DiskDir == "." || e.DiskDir == "" {
		return string(e.NameBytes)
	}
	return joinFast(e.DiskDir, e.Name)
}

// DisplayPath materializes an owned formatted display path for this entry.
func (e *FileEntry) DisplayPath() string {
	if e.Explicit {
		return e.DisplayDir
	}
	if e.DisplayDir == "" {
		return string(e.NameBytes)
	}
	return joinDisplay(e.DisplayDir, e.Name, e.PathSep)
}

type dirJob struct {
	diskPath    string
	displayPath string
	depth       int
	scope       *ignore.Scope
	inGitRepo   bool
	rootDev     uint64
	hasRootDev  bool
}

// DeviceID returns the filesystem/volume device ID for path/fi, if supported on the current OS.
func DeviceID(path string, fi os.FileInfo) (uint64, bool) {
	return getDeviceID(path, fi)
}

// Walk traverses Config.Paths in parallel and invokes visit(workerID, diskPath, displayPath)
// for each matching file. If visit returns false, traversal stops early (e.g. for -q).
func Walk(cfg Config, visit func(workerID int, diskPath, displayPath string) bool) {
	WalkFast(cfg, func(workerID int, ent *FileEntry) bool {
		return visit(workerID, ent.DiskPath(), ent.DisplayPath())
	})
}

// WalkFast traverses Config.Paths in parallel using raw getdirentries/getdents and
// per-worker local LIFO queues, avoiding per-file string/dirent allocations.
func WalkFast(cfg Config, visit func(workerID int, ent *FileEntry) bool) {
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
		WalkFast(cfgCopy, func(_ int, ent *FileEntry) bool {
			disk := ent.DiskPath()
			disp := ent.DisplayPath()
			mu.Lock()
			files = append(files, fileItem{disk: disk, display: disp})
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
			ent := FileEntry{
				DirFD:      -1,
				DiskDir:    f.disk,
				DisplayDir: f.display,
				PathSep:    cfg.PathSeparator,
				Explicit:   true,
			}
			if !visit(0, &ent) {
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
					fmt.Fprintf(cfg.ErrWriter, "gg: %s: %v\n", igPath, err)
				}
			}
		}
		if len(globalRules) > 0 {
			baseScope = ignore.NewScope(nil, "", globalRules)
		}
	}

	var (
		mu       sync.Mutex
		cond     = sync.NewCond(&mu)
		globalQ  []dirJob
		inFlight int
		stopped  atomic.Bool
	)

	var seenDirs sync.Map

	pushGlobal := func(j dirJob) {
		mu.Lock()
		globalQ = append(globalQ, j)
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
				if targetInfo, serr := os.Stat(p); serr == nil {
					fi = targetInfo
				}
			}
		}
		if err != nil {
			if !cfg.NoMessages && cfg.ErrWriter != nil {
				fmt.Fprintf(cfg.ErrWriter, "gg: %s: %v\n", p, err)
			}
			continue
		}

		if !fi.IsDir() {
			ent := FileEntry{
				DirFD:      -1,
				DiskDir:    p,
				DisplayDir: formatPathSep(p, cfg.PathSeparator),
				PathSep:    cfg.PathSeparator,
				Explicit:   true,
			}
			if !visit(0, &ent) {
				return
			}
			continue
		}

		dispRoot := p
		if implicitDot && p == "." {
			dispRoot = ""
		} else {
			dispRoot = trimDisplayRoot(p)
		}

		scope, inGit := buildParentScope(p, baseScope, cfg)
		var rootDev uint64
		var hasRootDev bool
		if cfg.OneFileSystem {
			rootDev, hasRootDev = getDeviceID(p, fi)
		}
		if cfg.FollowSymlinks {
			if realP, rerr := filepath.EvalSymlinks(p); rerr == nil {
				seenDirs.Store(realP, struct{}{})
			}
		}
		pushGlobal(dirJob{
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
	hasWork := len(globalQ) > 0
	mu.Unlock()
	if !hasWork {
		return
	}

	var wg sync.WaitGroup
	wg.Add(threads)

	for wid := range threads {
		go func(workerID int) {
			defer wg.Done()

			dirBuf := make([]byte, 32*1024)
			rawEnts := make([]rawDirent, 0, 128)

			for {
				mu.Lock()
				for len(globalQ) == 0 && inFlight > 0 && !stopped.Load() {
					cond.Wait()
				}
				if stopped.Load() || (len(globalQ) == 0 && inFlight == 0) {
					cond.Broadcast()
					mu.Unlock()
					return
				}
				job := globalQ[len(globalQ)-1]
				globalQ = globalQ[:len(globalQ)-1]
				inFlight++
				mu.Unlock()

				processDirRaw(workerID, job, &cfg, &stopped, &seenDirs, &dirBuf, &rawEnts, pushGlobal, visit)

				mu.Lock()
				inFlight--
				if inFlight == 0 && len(globalQ) == 0 {
					cond.Broadcast()
				}
				mu.Unlock()
			}
		}(wid)
	}

	wg.Wait()
}

func processDirRaw(
	workerID int,
	job dirJob,
	cfg *Config,
	stopped *atomic.Bool,
	seenDirs *sync.Map,
	dirBuf *[]byte,
	rawEnts *[]rawDirent,
	pushDir func(dirJob),
	visit func(workerID int, ent *FileEntry) bool,
) {
	dirFD, err := readDirRaw(job.diskPath, dirBuf, rawEnts)
	if err != nil {
		if cfg.OnErr != nil {
			cfg.OnErr(job.diskPath, err)
		}
		if !cfg.NoMessages && cfg.ErrWriter != nil {
			fmt.Fprintf(cfg.ErrWriter, "gg: %s: %v\n", job.diskPath, err)
		}
		return
	}
	defer closeDirFD(dirFD)
	if cfg.OnDir != nil {
		cfg.OnDir(job.diskPath)
	}

	buf := *dirBuf
	ents := *rawEnts
	inGit := job.inGitRepo
	scope := job.scope

	// Pass 1: Zero-alloc check for .git and local ignore files inside this directory.
	if !cfg.NoIgnore {
		hasGitDir := false
		hasGitIgnore := false
		hasDotIgnore := false
		hasRgIgnore := false
		for i := range ents {
			e := ents[i]
			if buf[e.nameOff] != '.' {
				continue
			}
			name := unsafe.String(&buf[e.nameOff], e.nameLen)
			switch name {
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
			excludePath := filepath.Join(job.diskPath, ".git", "info", "exclude")
			if rules, rerr := ignore.ParseFile(excludePath, cfg.IgnoreFileCaseInsens); rerr == nil {
				localRules = append(localRules, rules...)
			}
		}
		if hasGitIgnore && !cfg.NoIgnoreVCS && (inGit || cfg.NoRequireGit) {
			if rules, rerr := ignore.ParseFile(joinFast(job.diskPath, ".gitignore"), cfg.IgnoreFileCaseInsens); rerr == nil {
				localRules = append(localRules, rules...)
			}
		}
		if hasDotIgnore && !cfg.NoIgnoreDot {
			if rules, rerr := ignore.ParseFile(joinFast(job.diskPath, ".ignore"), cfg.IgnoreFileCaseInsens); rerr == nil {
				localRules = append(localRules, rules...)
			}
		}
		if hasRgIgnore && !cfg.NoIgnoreDot {
			if rules, rerr := ignore.ParseFile(joinFast(job.diskPath, ".rgignore"), cfg.IgnoreFileCaseInsens); rerr == nil {
				localRules = append(localRules, rules...)
			}
		}
		if len(localRules) > 0 {
			scope = ignore.NewScope(scope, job.diskPath, localRules)
		}
	}

	// Pass 2: Process entries while dirFD stays open (enabling openat + zero-alloc name views).
	for i := range ents {
		if stopped.Load() {
			return
		}
		e := ents[i]
		nOff := e.nameOff
		nLen := e.nameLen
		isHidden := buf[nOff] == '.' || e.hidden

		if isHidden && !cfg.Hidden && cfg.GlobFilter == nil && !scope.HasHiddenWhitelist() {
			continue
		}

		// Zero-copy read-only string view valid only within this loop iteration!
		nameView := unsafe.String(&buf[nOff], nLen)

		kind := e.kind
		isDir := kind == entDir
		isSymlink := kind == entSymlink

		if isSymlink {
			if !cfg.FollowSymlinks {
				if cfg.OnSymlink == nil {
					continue
				}
			} else {
				childDisk := joinFast(job.diskPath, nameView)
				fi, serr := os.Stat(childDisk)
				if serr != nil {
					continue
				}
				isDir = fi.IsDir()
				if isDir {
					if realP, rerr := filepath.EvalSymlinks(childDisk); rerr == nil {
						if _, loaded := seenDirs.LoadOrStore(realP, struct{}{}); loaded {
							continue
						}
					}
				}
			}
		} else if kind == entUnknown {
			fi, serr := os.Lstat(joinFast(job.diskPath, nameView))
			if serr != nil {
				continue
			}
			if fi.Mode()&os.ModeSymlink != 0 {
				isSymlink = true
				if !cfg.FollowSymlinks {
					if cfg.OnSymlink == nil {
						continue
					}
				} else {
					if sfi, sErr := os.Stat(joinFast(job.diskPath, nameView)); sErr == nil {
						isDir = sfi.IsDir()
					} else {
						continue
					}
				}
			} else if fi.IsDir() {
				isDir = true
			} else if fi.Mode().IsRegular() {
				kind = entReg
			} else {
				continue
			}
		} else if kind == entOther {
			continue
		}

		if isDir && nameView == ".git" && !cfg.IncludeGitDir {
			continue
		}

		globDecision := ignore.NoMatch
		if cfg.GlobFilter != nil {
			childDisp := joinDisplay(job.displayPath, nameView, cfg.PathSeparator)
			globDecision = cfg.GlobFilter.Match(childDisp, nameView, isDir)
			if globDecision == ignore.Ignored {
				continue
			}
		}

		ignoreDecision := ignore.NoMatch
		if !cfg.NoIgnore && scope != nil && globDecision != ignore.Whitelisted {
			ignoreDecision = scope.MatchSplit(job.diskPath, nameView, isDir)
			if ignoreDecision == ignore.Ignored {
				continue
			}
		}

		if isHidden && !cfg.Hidden && globDecision != ignore.Whitelisted && ignoreDecision != ignore.Whitelisted {
			continue
		}

		if isSymlink && !cfg.FollowSymlinks {
			if cfg.OnSymlink != nil {
				cfg.OnSymlink(joinFast(job.diskPath, nameView))
			}
			continue
		}

		if isDir {
			if cfg.MaxDepth > 0 && job.depth+1 >= cfg.MaxDepth {
				continue
			}
			// Owned strings required because dirJob outlives this directory's dirBuf!
			ownedName := string(buf[nOff : nOff+nLen])
			childDisk := joinFast(job.diskPath, ownedName)
			if cfg.SkipDir != nil && cfg.SkipDir(childDisk) {
				continue
			}
			if cfg.OneFileSystem && job.hasRootDev {
				if fi, serr := os.Lstat(childDisk); serr == nil {
					if dev, ok := getDeviceID(childDisk, fi); ok && dev != job.rootDev {
						continue
					}
				}
			}
			childDisp := joinDisplay(job.displayPath, ownedName, cfg.PathSeparator)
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

		if cfg.TypeFilter != nil && !cfg.TypeFilter.Match(nameView) {
			continue
		}

		if cfg.MaxFilesize > 0 {
			if fi, serr := os.Stat(joinFast(job.diskPath, nameView)); serr == nil && fi.Size() > cfg.MaxFilesize {
				continue
			}
		}

		fe := FileEntry{
			DirFD:      dirFD,
			DiskDir:    job.diskPath,
			DisplayDir: job.displayPath,
			Name:       nameView,
			NameBytes:  buf[nOff : nOff+nLen],
			PathSep:    cfg.PathSeparator,
			KnownReg:   kind == entReg,
		}
		if !visit(workerID, &fe) {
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

	scope := base
	for _, dir := range slices.Backward(ancestors) {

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
			scope = ignore.NewScope(scope, dir, rules)
		}
	}
	return scope, inGit
}

// IsFileInScope reports whether a relative slash-separated path under root would be
// visited by WalkFast under cfg's hidden and ignore rules (including ancestor and
// per-directory ignore files along the path).
func IsFileInScope(root, relSlash string, cfg Config) bool {
	if relSlash == "" || relSlash == "." {
		return false
	}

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
				}
			}
		}
		if len(globalRules) > 0 {
			baseScope = ignore.NewScope(nil, "", globalRules)
		}
	}

	scope, inGit := buildParentScope(root, baseScope, cfg)
	segs := strings.Split(relSlash, "/")
	curDir := root

	for i, name := range segs {
		if name == "" || name == "." {
			continue
		}
		if !cfg.NoIgnore {
			hasGitDir := false
			if _, err := os.Stat(filepath.Join(curDir, ".git")); err == nil {
				hasGitDir = true
				inGit = true
			}
			var localRules []ignore.Rule
			if hasGitDir && !cfg.NoIgnoreVCS && !cfg.NoIgnoreExclude {
				if r, err := ignore.ParseFile(filepath.Join(curDir, ".git", "info", "exclude"), cfg.IgnoreFileCaseInsens); err == nil {
					localRules = append(localRules, r...)
				}
			}
			if !cfg.NoIgnoreVCS && (inGit || cfg.NoRequireGit) {
				if r, err := ignore.ParseFile(filepath.Join(curDir, ".gitignore"), cfg.IgnoreFileCaseInsens); err == nil {
					localRules = append(localRules, r...)
				}
			}
			if !cfg.NoIgnoreDot {
				if r, err := ignore.ParseFile(filepath.Join(curDir, ".ignore"), cfg.IgnoreFileCaseInsens); err == nil {
					localRules = append(localRules, r...)
				}
				if r, err := ignore.ParseFile(filepath.Join(curDir, ".rgignore"), cfg.IgnoreFileCaseInsens); err == nil {
					localRules = append(localRules, r...)
				}
			}
			if len(localRules) > 0 {
				scope = ignore.NewScope(scope, curDir, localRules)
			}
		}

		isDir := i < len(segs)-1
		if isDir && name == ".git" && !cfg.IncludeGitDir {
			return false
		}

		isHidden := len(name) > 0 && name[0] == '.'
		ignoreDecision := ignore.NoMatch
		if !cfg.NoIgnore && scope != nil {
			ignoreDecision = scope.MatchSplit(curDir, name, isDir)
			if ignoreDecision == ignore.Ignored {
				return false
			}
		}
		if isHidden && !cfg.Hidden && ignoreDecision != ignore.Whitelisted {
			return false
		}

		if isDir {
			curDir = filepath.Join(curDir, name)
		}
	}
	return true
}

func trimDisplayRoot(p string) string {
	trimmed := strings.TrimRight(p, string(filepath.Separator))
	if trimmed == "" && strings.HasPrefix(p, string(filepath.Separator)) {
		return string(filepath.Separator)
	}
	if vol := filepath.VolumeName(p); vol != "" && trimmed == vol && strings.HasPrefix(p[len(vol):], string(filepath.Separator)) {
		return vol + string(filepath.Separator)
	}
	return trimmed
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
