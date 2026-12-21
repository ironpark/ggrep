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
	"unicode"

	ggregexp "github.com/ironpark/ggrep/regexp"
	"github.com/ironpark/ggrep/internal/simdsearch"
	"github.com/ironpark/ggrep/internal/walker"
)

type findSymlinkMode int

const (
	findSymlinkNever findSymlinkMode = iota // -P (default)
	findSymlinkCmd                          // -H
	findSymlinkAll                          // -L
)

type findGlobalOpts struct {
	Paths       []string
	SymlinkMode findSymlinkMode
	MaxDepth    int  // -1 = unlimited
	MinDepth    int  // 0 = include roots
	DepthFirst  bool // -depth / -delete
	XDev        bool // -xdev / -mount
	DayStart    bool // -daystart
	RegexType   string
	HasAction    bool
	HasQuit      bool
	HasSeqExec   bool
	HasPrune     bool
	UseCache     *bool
	CacheDir     string
	CacheRebuild bool
	TrustIndex   bool
	ShowHelp     bool
	ShowVer      bool
}

type findEntry struct {
	root    string
	path    string
	name    string
	depth   int
	mode    fs.FileMode
	fi      os.FileInfo
	loaded  bool
	hasType bool
	isDir   bool
	isLink  bool
	errStat error
}

func (e *findEntry) ensureInfo(follow bool) (os.FileInfo, error) {
	if e.loaded {
		return e.fi, e.errStat
	}
	e.loaded = true
	if follow {
		e.fi, e.errStat = os.Stat(e.path)
	} else {
		e.fi, e.errStat = os.Lstat(e.path)
	}
	if e.fi != nil {
		e.mode = e.fi.Mode()
		e.hasType = true
		e.isDir = e.fi.IsDir()
		e.isLink = e.mode&fs.ModeSymlink != 0
	}
	return e.fi, e.errStat
}

type findEvalState struct {
	now       time.Time
	follow    bool
	stdout    *bufio.Writer
	outMu     *sync.Mutex
	stderr    io.Writer
	pruned    bool
	quit      bool
	hadError  bool
	batchExec []*findBatchExec
}

type findBatchExec struct {
	cmd   string
	args  []string // template args before `{}`
	mu    sync.Mutex
	paths []string
}

func (b *findBatchExec) add(p string) {
	b.mu.Lock()
	b.paths = append(b.paths, p)
	b.mu.Unlock()
}

func (b *findBatchExec) flush(stdout, stderr io.Writer) bool {
	b.mu.Lock()
	paths := b.paths
	b.paths = nil
	b.mu.Unlock()
	if len(paths) == 0 {
		return true
	}
	ok := true
	const maxChunk = 1024
	for start := 0; start < len(paths); start += maxChunk {
		end := min(start+maxChunk, len(paths))
		argv := make([]string, 0, len(b.args)+(end-start))
		argv = append(argv, b.args...)
		argv = append(argv, paths[start:end]...)
		c := exec.Command(b.cmd, argv...)
		c.Stdout = stdout
		c.Stderr = stderr
		if err := c.Run(); err != nil {
			ok = false
		}
	}
	return ok
}

type findExpr interface {
	eval(e *findEntry, st *findEvalState) bool
}

type findAndExpr struct{ left, right findExpr }

func (x *findAndExpr) eval(e *findEntry, st *findEvalState) bool {
	return x.left.eval(e, st) && x.right.eval(e, st)
}

type findOrExpr struct{ left, right findExpr }

func (x *findOrExpr) eval(e *findEntry, st *findEvalState) bool {
	return x.left.eval(e, st) || x.right.eval(e, st)
}

type findCommaExpr struct{ left, right findExpr }

func (x *findCommaExpr) eval(e *findEntry, st *findEvalState) bool {
	_ = x.left.eval(e, st)
	return x.right.eval(e, st)
}

type findNotExpr struct{ inner findExpr }

func (x *findNotExpr) eval(e *findEntry, st *findEvalState) bool {
	return !x.inner.eval(e, st)
}

type findFuncExpr struct {
	fn func(e *findEntry, st *findEvalState) bool
}

func (x *findFuncExpr) eval(e *findEntry, st *findEvalState) bool {
	return x.fn(e, st)
}

type findParser struct {
	args           []string
	pos            int
	opts           *findGlobalOpts
	batchExecs     []*findBatchExec
	execDirBatches []*findExecDirBatch
}

func (p *findParser) peek() (string, bool) {
	if p.pos >= len(p.args) {
		return "", false
	}
	return p.args[p.pos], true
}

func (p *findParser) next() (string, bool) {
	if p.pos >= len(p.args) {
		return "", false
	}
	s := p.args[p.pos]
	p.pos++
	return s, true
}

func (p *findParser) parseExpr() (findExpr, error) {
	return p.parseComma()
}

func (p *findParser) parseComma() (findExpr, error) {
	left, err := p.parseOr()
	if err != nil {
		return nil, err
	}
	for {
		tok, ok := p.peek()
		if !ok || tok != "," {
			break
		}
		p.next()
		right, err := p.parseOr()
		if err != nil {
			return nil, err
		}
		left = &findCommaExpr{left: left, right: right}
	}
	return left, nil
}

func (p *findParser) parseOr() (findExpr, error) {
	left, err := p.parseAnd()
	if err != nil {
		return nil, err
	}
	for {
		tok, ok := p.peek()
		if !ok || (tok != "-o" && tok != "-or") {
			break
		}
		p.next()
		right, err := p.parseAnd()
		if err != nil {
			return nil, err
		}
		left = &findOrExpr{left: left, right: right}
	}
	return left, nil
}

func (p *findParser) parseAnd() (findExpr, error) {
	left, err := p.parseUnary()
	if err != nil {
		return nil, err
	}
	for {
		tok, ok := p.peek()
		if !ok || tok == ")" || tok == "-o" || tok == "-or" || tok == "," {
			break
		}
		if tok == "-a" || tok == "-and" {
			p.next()
		}
		right, err := p.parseUnary()
		if err != nil {
			return nil, err
		}
		left = &findAndExpr{left: left, right: right}
	}
	return left, nil
}

func (p *findParser) parseUnary() (findExpr, error) {
	tok, ok := p.peek()
	if !ok {
		return nil, fmt.Errorf("unexpected end of find expression")
	}
	if tok == "!" || tok == "-not" {
		p.next()
		inner, err := p.parseUnary()
		if err != nil {
			return nil, err
		}
		return &findNotExpr{inner: inner}, nil
	}
	if tok == "(" {
		p.next()
		inner, err := p.parseExpr()
		if err != nil {
			return nil, err
		}
		closeTok, ok := p.next()
		if !ok || closeTok != ")" {
			return nil, fmt.Errorf("missing closing ')'")
		}
		return inner, nil
	}
	return p.parsePrimary()
}

func (p *findParser) nextArg(flag string) (string, error) {
	v, ok := p.next()
	if !ok {
		return "", fmt.Errorf("missing argument to %s", flag)
	}
	return v, nil
}

func (p *findParser) parsePrimary() (findExpr, error) {
	tok, ok := p.next()
	if !ok {
		return nil, fmt.Errorf("unexpected end of find expression")
	}

	trueExpr := &findFuncExpr{fn: func(*findEntry, *findEvalState) bool { return true }}

	switch tok {
	case "-true":
		return trueExpr, nil
	case "-false":
		return &findFuncExpr{fn: func(*findEntry, *findEvalState) bool { return false }}, nil

	// Global options
	case "-maxdepth":
		v, err := p.nextArg(tok)
		if err != nil {
			return nil, err
		}
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			return nil, fmt.Errorf("invalid -maxdepth: %s", v)
		}
		p.opts.MaxDepth = n
		return trueExpr, nil
	case "-mindepth":
		v, err := p.nextArg(tok)
		if err != nil {
			return nil, err
		}
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			return nil, fmt.Errorf("invalid -mindepth: %s", v)
		}
		p.opts.MinDepth = n
		return trueExpr, nil
	case "-depth":
		p.opts.DepthFirst = true
		return trueExpr, nil
	case "-follow":
		p.opts.SymlinkMode = findSymlinkAll
		return trueExpr, nil
	case "-xdev", "-mount":
		p.opts.XDev = true
		return trueExpr, nil
	case "-regextype":
		v, err := p.nextArg(tok)
		if err != nil {
			return nil, err
		}
		p.opts.RegexType = v
		return trueExpr, nil
	case "-daystart":
		p.opts.DayStart = true
		return trueExpr, nil

	// Name & path predicates
	case "-name", "-iname":
		pat, err := p.nextArg(tok)
		if err != nil {
			return nil, err
		}
		ci := tok == "-iname"
		return &findFuncExpr{fn: func(e *findEntry, _ *findEvalState) bool {
			return fnmatchGlob(pat, e.name, ci)
		}}, nil
	case "-path", "-wholename", "-ipath", "-iwholename":
		pat, err := p.nextArg(tok)
		if err != nil {
			return nil, err
		}
		ci := tok == "-ipath" || tok == "-iwholename"
		return &findFuncExpr{fn: func(e *findEntry, _ *findEvalState) bool {
			return fnmatchGlob(pat, filepath.ToSlash(e.path), ci)
		}}, nil
	case "-regex", "-iregex":
		pat, err := p.nextArg(tok)
		if err != nil {
			return nil, err
		}
		if p.opts.RegexType == "posix-basic" {
			pat = breToERE(pat)
		}
		prefix := ""
		if tok == "-iregex" {
			prefix = "(?i)"
		}
		re, err := ggregexp.Compile(prefix + `\A(?:` + pat + `)\z`)
		if err != nil {
			return nil, fmt.Errorf("invalid %s pattern %q: %w", tok, pat, err)
		}
		return &findFuncExpr{fn: func(e *findEntry, _ *findEvalState) bool {
			return re.MatchString(filepath.ToSlash(e.path))
		}}, nil

	// Type predicate
	case "-type":
		v, err := p.nextArg(tok)
		if err != nil {
			return nil, err
		}
		allowed := make(map[byte]bool, 4)
		for part := range strings.SplitSeq(v, ",") {
			if len(part) != 1 || !strings.ContainsAny(part, "fdlbcps") {
				return nil, fmt.Errorf("invalid -type argument %q", v)
			}
			allowed[part[0]] = true
		}
		return &findFuncExpr{fn: func(e *findEntry, st *findEvalState) bool {
			m := e.mode
			if !e.hasType && !e.loaded {
				if fi, err := e.ensureInfo(st.follow); err == nil && fi != nil {
					m = fi.Mode()
				}
			}
			return matchFindFileType(m, allowed)
		}}, nil

	// Size predicate
	case "-size":
		v, err := p.nextArg(tok)
		if err != nil {
			return nil, err
		}
		cmpOp, n, unitBytes, err := parseFindSize(v)
		if err != nil {
			return nil, err
		}
		return &findFuncExpr{fn: func(e *findEntry, st *findEvalState) bool {
			fi, err := e.ensureInfo(st.follow)
			if err != nil || fi == nil {
				return false
			}
			sz := fi.Size()
			// POSIX find rounds size UP to whole units: ceil(sz / unitBytes)
			units := int64(0)
			if sz > 0 {
				units = (sz + unitBytes - 1) / unitBytes
			}
			return compareInt64(units, cmpOp, n)
		}}, nil

	// Time predicates
	case "-mtime", "-mmin", "-atime", "-amin", "-ctime", "-cmin":
		v, err := p.nextArg(tok)
		if err != nil {
			return nil, err
		}
		cmpOp, n, err := parseSignedInt(v)
		if err != nil {
			return nil, fmt.Errorf("invalid %s argument %q", tok, v)
		}
		unit := 24 * time.Hour
		if strings.HasSuffix(tok, "min") {
			unit = time.Minute
		}
		kind := tok[1] // 'm', 'a', 'c'
		return &findFuncExpr{fn: func(e *findEntry, st *findEvalState) bool {
			fi, err := e.ensureInfo(st.follow)
			if err != nil || fi == nil {
				return false
			}
			var tm time.Time
			switch kind {
			case 'a':
				tm = extractExtStat(fi).Atime
			case 'c':
				tm = extractExtStat(fi).Ctime
			default:
				tm = fi.ModTime()
			}
			val := floorDivDuration(st.now.Sub(tm), unit)
			return compareInt64(val, cmpOp, n)
		}}, nil
	case "-newer", "-anewer", "-cnewer":
		ref, err := p.nextArg(tok)
		if err != nil {
			return nil, err
		}
		refInfo, err := os.Stat(ref)
		if err != nil {
			return nil, fmt.Errorf("%s %s: %w", tok, ref, err)
		}
		refMod := refInfo.ModTime()
		kind := tok[1] // 'n' (mtime), 'a' (atime), 'c' (ctime)
		return &findFuncExpr{fn: func(e *findEntry, st *findEvalState) bool {
			fi, err := e.ensureInfo(st.follow)
			if err != nil || fi == nil {
				return false
			}
			switch kind {
			case 'a':
				return extractExtStat(fi).Atime.After(refMod)
			case 'c':
				return extractExtStat(fi).Ctime.After(refMod)
			default:
				return fi.ModTime().After(refMod)
			}
		}}, nil

	// Permission, ownership, inode, link predicates
	case "-perm":
		v, err := p.nextArg(tok)
		if err != nil {
			return nil, err
		}
		pm, target, err := parseFindPerm(v)
		if err != nil {
			return nil, err
		}
		return &findFuncExpr{fn: func(e *findEntry, st *findEvalState) bool {
			fi, err := e.ensureInfo(st.follow)
			if err != nil || fi == nil {
				return false
			}
			return matchFindPerm(fi.Mode(), pm, target)
		}}, nil
	case "-user":
		v, err := p.nextArg(tok)
		if err != nil {
			return nil, err
		}
		uid, err := resolveUserID(v)
		if err != nil {
			return nil, err
		}
		return &findFuncExpr{fn: func(e *findEntry, st *findEvalState) bool {
			fi, err := e.ensureInfo(st.follow)
			if err != nil || fi == nil {
				return false
			}
			es := extractExtStat(fi)
			return es.HasSys && es.UID == uid
		}}, nil
	case "-group":
		v, err := p.nextArg(tok)
		if err != nil {
			return nil, err
		}
		gid, err := resolveGroupID(v)
		if err != nil {
			return nil, err
		}
		return &findFuncExpr{fn: func(e *findEntry, st *findEvalState) bool {
			fi, err := e.ensureInfo(st.follow)
			if err != nil || fi == nil {
				return false
			}
			es := extractExtStat(fi)
			return es.HasSys && es.GID == gid
		}}, nil
	case "-uid", "-gid":
		v, err := p.nextArg(tok)
		if err != nil {
			return nil, err
		}
		cmpOp, n, err := parseSignedInt(v)
		if err != nil {
			return nil, fmt.Errorf("invalid %s argument %q", tok, v)
		}
		isUID := tok == "-uid"
		return &findFuncExpr{fn: func(e *findEntry, st *findEvalState) bool {
			fi, err := e.ensureInfo(st.follow)
			if err != nil || fi == nil {
				return false
			}
			es := extractExtStat(fi)
			if !es.HasSys {
				return false
			}
			if isUID {
				return compareInt64(int64(es.UID), cmpOp, n)
			}
			return compareInt64(int64(es.GID), cmpOp, n)
		}}, nil
	case "-inum", "-links":
		v, err := p.nextArg(tok)
		if err != nil {
			return nil, err
		}
		cmpOp, n, err := parseSignedInt(v)
		if err != nil {
			return nil, fmt.Errorf("invalid %s argument %q", tok, v)
		}
		isInum := tok == "-inum"
		return &findFuncExpr{fn: func(e *findEntry, st *findEvalState) bool {
			fi, err := e.ensureInfo(st.follow)
			if err != nil || fi == nil {
				return false
			}
			es := extractExtStat(fi)
			if isInum {
				return es.HasSys && compareInt64(int64(es.Ino), cmpOp, n)
			}
			return compareInt64(int64(es.Nlink), cmpOp, n)
		}}, nil
	case "-samefile":
		ref, err := p.nextArg(tok)
		if err != nil {
			return nil, err
		}
		refInfo, err := os.Stat(ref)
		if err != nil {
			return nil, fmt.Errorf("-samefile %s: %w", ref, err)
		}
		return &findFuncExpr{fn: func(e *findEntry, st *findEvalState) bool {
			fi, err := e.ensureInfo(st.follow)
			if err != nil || fi == nil {
				return false
			}
			return os.SameFile(fi, refInfo)
		}}, nil

	// Empty & permission predicates
	case "-empty":
		return &findFuncExpr{fn: func(e *findEntry, st *findEvalState) bool {
			fi, err := e.ensureInfo(st.follow)
			if err != nil || fi == nil {
				return false
			}
			if fi.IsDir() {
				f, err := os.Open(e.path)
				if err != nil {
					return false
				}
				names, err := f.Readdirnames(1)
				_ = f.Close()
				return len(names) == 0 && (err == nil || err == io.EOF)
			}
			return fi.Mode().IsRegular() && fi.Size() == 0
		}}, nil
	case "-executable":
		return &findFuncExpr{fn: func(e *findEntry, st *findEvalState) bool {
			fi, err := e.ensureInfo(st.follow)
			if err != nil || fi == nil {
				return false
			}
			if runtime.GOOS == "windows" {
				ext := strings.ToLower(filepath.Ext(e.name))
				return !fi.IsDir() && (ext == ".exe" || ext == ".bat" || ext == ".cmd" || ext == ".ps1")
			}
			return fi.Mode().Perm()&0o111 != 0
		}}, nil
	case "-readable":
		return &findFuncExpr{fn: func(e *findEntry, _ *findEvalState) bool {
			f, err := os.Open(e.path)
			if err != nil {
				return false
			}
			_ = f.Close()
			return true
		}}, nil
	case "-writable":
		return &findFuncExpr{fn: func(e *findEntry, st *findEvalState) bool {
			fi, err := e.ensureInfo(st.follow)
			if err != nil || fi == nil {
				return false
			}
			return fi.Mode().Perm()&0o200 != 0
		}}, nil

	// Actions
	case "-print":
		p.opts.HasAction = true
		return &findFuncExpr{fn: func(e *findEntry, st *findEvalState) bool {
			st.outMu.Lock()
			_, _ = st.stdout.WriteString(e.path)
			_ = st.stdout.WriteByte('\n')
			st.outMu.Unlock()
			return true
		}}, nil
	case "-print0":
		p.opts.HasAction = true
		return &findFuncExpr{fn: func(e *findEntry, st *findEvalState) bool {
			st.outMu.Lock()
			_, _ = st.stdout.WriteString(e.path)
			_ = st.stdout.WriteByte(0)
			st.outMu.Unlock()
			return true
		}}, nil
	case "-printf":
		p.opts.HasAction = true
		fmtStr, err := p.nextArg(tok)
		if err != nil {
			return nil, err
		}
		return &findFuncExpr{fn: func(e *findEntry, st *findEvalState) bool {
			out := formatFindPrintf(fmtStr, e, st)
			st.outMu.Lock()
			_, _ = st.stdout.WriteString(out)
			st.outMu.Unlock()
			return true
		}}, nil
	case "-ls":
		p.opts.HasAction = true
		return &findFuncExpr{fn: func(e *findEntry, st *findEvalState) bool {
			fi, err := e.ensureInfo(st.follow)
			if err != nil || fi == nil {
				return false
			}
			line := formatFindLsLine(e, fi)
			st.outMu.Lock()
			_, _ = st.stdout.WriteString(line)
			st.outMu.Unlock()
			return true
		}}, nil
	case "-prune":
		p.opts.HasPrune = true
		return &findFuncExpr{fn: func(e *findEntry, st *findEvalState) bool {
			if e.isDir {
				st.pruned = true
			}
			return true
		}}, nil
	case "-delete":
		p.opts.HasAction = true
		p.opts.DepthFirst = true
		return &findFuncExpr{fn: func(e *findEntry, st *findEvalState) bool {
			if e.path == "." || e.path == "/" {
				return true
			}
			if err := os.Remove(e.path); err != nil {
				fmt.Fprintf(st.stderr, "gg --find: cannot delete %s: %v\n", e.path, err)
				st.hadError = true
				return false
			}
			return true
		}}, nil
	case "-quit":
		p.opts.HasAction = true
		p.opts.HasQuit = true
		return &findFuncExpr{fn: func(_ *findEntry, st *findEvalState) bool {
			st.quit = true
			return true
		}}, nil
	case "-exec", "-execdir":
		p.opts.HasAction = true
		isDirExec := tok == "-execdir"
		var cmdArgs []string
		batch := false
		foundEnd := false
		for {
			t, ok := p.next()
			if !ok {
				break
			}
			if t == ";" {
				foundEnd = true
				break
			}
			if t == "+" && len(cmdArgs) > 0 && cmdArgs[len(cmdArgs)-1] == "{}" {
				cmdArgs = cmdArgs[:len(cmdArgs)-1]
				batch = true
				foundEnd = true
				break
			}
			cmdArgs = append(cmdArgs, t)
		}
		if !foundEnd || len(cmdArgs) == 0 {
			return nil, fmt.Errorf("missing argument or terminator (';' or '+') to %s", tok)
		}
		cmdName := cmdArgs[0]
		tmpl := cmdArgs[1:]
		if !batch {
			p.opts.HasSeqExec = true
		}
		if batch {
			if isDirExec {
				eb := &findExecDirBatch{cmd: cmdName, args: tmpl}
				p.execDirBatches = append(p.execDirBatches, eb)
				return &findFuncExpr{fn: func(e *findEntry, _ *findEvalState) bool {
					eb.add(e.path)
					return true
				}}, nil
			}
			be := &findBatchExec{cmd: cmdName, args: tmpl}
			p.batchExecs = append(p.batchExecs, be)
			return &findFuncExpr{fn: func(e *findEntry, _ *findEvalState) bool {
				be.add(e.path)
				return true
			}}, nil
		}
		return &findFuncExpr{fn: func(e *findEntry, st *findEvalState) bool {
			st.outMu.Lock()
			_ = st.stdout.Flush()
			st.outMu.Unlock()
			targetArg := e.path
			if isDirExec {
				targetArg = "." + string(filepath.Separator) + filepath.Base(e.path)
			}
			argv := make([]string, len(tmpl))
			for i, a := range tmpl {
				argv[i] = strings.ReplaceAll(a, "{}", targetArg)
			}
			c := exec.Command(cmdName, argv...)
			if isDirExec {
				c.Dir = filepath.Dir(e.path)
			}
			c.Stdout = st.stdout
			c.Stderr = st.stderr
			err := c.Run()
			st.outMu.Lock()
			_ = st.stdout.Flush()
			st.outMu.Unlock()
			return err == nil
		}}, nil

	case "--cache":
		p.opts.UseCache = new(true)
		return &findFuncExpr{fn: func(_ *findEntry, _ *findEvalState) bool { return true }}, nil
	case "--no-cache":
		p.opts.UseCache = new(false)
		return &findFuncExpr{fn: func(_ *findEntry, _ *findEvalState) bool { return true }}, nil
	case "--cache-rebuild":
		p.opts.CacheRebuild = true
		p.opts.UseCache = new(true)
		return &findFuncExpr{fn: func(_ *findEntry, _ *findEvalState) bool { return true }}, nil
	case "--trust-index":
		p.opts.TrustIndex = true
		return &findFuncExpr{fn: func(_ *findEntry, _ *findEvalState) bool { return true }}, nil
	case "--cache-dir":
		v, err := p.nextArg(tok)
		if err != nil {
			return nil, err
		}
		p.opts.CacheDir = v
		return &findFuncExpr{fn: func(_ *findEntry, _ *findEvalState) bool { return true }}, nil

	default:
		return nil, fmt.Errorf("unrecognized find predicate/option: %s", tok)
	}
}

func runFind(argv []string, _ io.Reader, stdout, stderr io.Writer) int {
	opts := findGlobalOpts{
		MaxDepth: -1,
	}

	i := 0
	for i < len(argv) {
		a := argv[i]
		switch a {
		case "-H":
			opts.SymlinkMode = findSymlinkCmd
			i++
		case "-L":
			opts.SymlinkMode = findSymlinkAll
			i++
		case "-P":
			opts.SymlinkMode = findSymlinkNever
			i++
		case "--cache":
			opts.UseCache = new(true)
			i++
		case "--no-cache":
			opts.UseCache = new(false)
			i++
		case "--cache-rebuild":
			opts.CacheRebuild = true
			opts.UseCache = new(true)
			i++
		case "--trust-index":
			opts.TrustIndex = true
			i++
		case "--cache-dir":
			if i+1 >= len(argv) {
				fmt.Fprintln(stderr, "gg --find: --cache-dir requires a value")
				return 1
			}
			opts.CacheDir = argv[i+1]
			i += 2
		case "-h", "--help":
			fmt.Fprint(stdout, findHelpText)
			return 0
		case "-V", "--version":
			fmt.Fprintf(stdout, "gg --find %s (ggrep, %s, Go %s)\n", resolvedVersion(), simdsearch.SIMDBackend, runtime.Version())
			return 0
		default:
			goto parsePaths
		}
	}

parsePaths:
	for i < len(argv) {
		a := argv[i]
		if a == "!" || a == "(" || a == ")" || a == "," || (strings.HasPrefix(a, "-") && a != "-") {
			break
		}
		opts.Paths = append(opts.Paths, a)
		i++
	}
	if len(opts.Paths) == 0 {
		opts.Paths = []string{"."}
	}

	var expr findExpr
	var batchExecs []*findBatchExec
	var execDirBatches []*findExecDirBatch
	if i < len(argv) {
		p := &findParser{args: argv[i:], opts: &opts}
		var err error
		expr, err = p.parseExpr()
		if err != nil {
			fmt.Fprintf(stderr, "gg --find: %v\n", err)
			return 1
		}
		if p.pos < len(p.args) {
			fmt.Fprintf(stderr, "gg --find: unexpected token %q\n", p.args[p.pos])
			return 1
		}
		batchExecs = p.batchExecs
		execDirBatches = p.execDirBatches
	}

	printAction := &findFuncExpr{fn: func(e *findEntry, st *findEvalState) bool {
		st.outMu.Lock()
		_, _ = st.stdout.WriteString(e.path)
		_ = st.stdout.WriteByte('\n')
		st.outMu.Unlock()
		return true
	}}

	if expr == nil {
		expr = printAction
	} else if !opts.HasAction {
		expr = &findAndExpr{left: expr, right: printAction}
	}

	canParallel := !opts.DepthFirst && !opts.HasQuit && !opts.HasSeqExec && opts.SymlinkMode != findSymlinkAll

	bw := bufio.NewWriterSize(stdout, 64*1024)
	var outMu sync.Mutex
	var errMu sync.Mutex
	var hadErrAtomic atomic.Bool
	refNow := time.Now()
	if opts.DayStart {
		y, mo, d := refNow.Date()
		refNow = time.Date(y, mo, d, 0, 0, 0, 0, refNow.Location()).Add(24 * time.Hour)
	}

	if canParallel {
		if !tryRunFindWithCache(&opts, expr, refNow, bw, &outMu, stderr, &hadErrAtomic, batchExecs) {
			runFindParallel(&opts, expr, refNow, bw, &outMu, stderr, &errMu, &hadErrAtomic, batchExecs)
		}
	} else {
		st := &findEvalState{
			now:       refNow,
			follow:    opts.SymlinkMode == findSymlinkAll,
			stdout:    bw,
			outMu:     &outMu,
			stderr:    stderr,
			batchExec: batchExecs,
		}

		for _, root := range opts.Paths {
			if st.quit {
				break
			}
			followRoot := opts.SymlinkMode == findSymlinkAll || opts.SymlinkMode == findSymlinkCmd
			var fi os.FileInfo
			var err error
			if followRoot {
				fi, err = os.Stat(root)
			} else {
				fi, err = os.Lstat(root)
			}
			if err != nil {
				fmt.Fprintf(stderr, "gg --find: %s: %v\n", root, err)
				st.hadError = true
				continue
			}
			rootDev, hasRootDev := walker.DeviceID(root, fi)
			visited := make(map[string]struct{})
			if opts.SymlinkMode == findSymlinkAll {
				if real, rerr := filepath.EvalSymlinks(root); rerr == nil {
					visited[real] = struct{}{}
				}
			}
			walkFindNode(root, root, filepath.Base(root), 0, fi, &opts, expr, st, rootDev, hasRootDev, visited)
		}
		if st.hadError {
			hadErrAtomic.Store(true)
		}
	}

	_ = bw.Flush()

	for _, be := range batchExecs {
		if !be.flush(stdout, stderr) {
			hadErrAtomic.Store(true)
		}
	}
	for _, eb := range execDirBatches {
		if !eb.flush(stdout, stderr) {
			hadErrAtomic.Store(true)
		}
	}

	if hadErrAtomic.Load() {
		return 1
	}
	return 0
}

// runFindParallel traverses starting roots using a multi-worker pool with lazy Lstat
// (zero stat syscalls when predicates only inspect name/path/type!).
func runFindParallel(
	opts *findGlobalOpts,
	expr findExpr,
	refNow time.Time,
	bw *bufio.Writer,
	outMu *sync.Mutex,
	stderr io.Writer,
	errMu *sync.Mutex,
	hadErr *atomic.Bool,
	batchExecs []*findBatchExec,
) {
	type findDirJob struct {
		root       string
		dirPath    string
		depth      int
		rootDev    uint64
		hasRootDev bool
	}

	var jobMu sync.Mutex
	var queue []findDirJob
	cond := sync.NewCond(&jobMu)
	var pending int

	enqueue := func(j findDirJob) {
		jobMu.Lock()
		pending++
		queue = append(queue, j)
		jobMu.Unlock()
		cond.Signal()
	}

	// Evaluate root entries at depth 0 first and enqueue root directories.
	rootState := &findEvalState{
		now:       refNow,
		follow:    false,
		stdout:    bw,
		outMu:     outMu,
		stderr:    stderr,
		batchExec: batchExecs,
	}
	for _, root := range opts.Paths {
		followRoot := opts.SymlinkMode == findSymlinkCmd
		var fi os.FileInfo
		var err error
		if followRoot {
			fi, err = os.Stat(root)
		} else {
			fi, err = os.Lstat(root)
		}
		if err != nil {
			errMu.Lock()
			fmt.Fprintf(stderr, "gg --find: %s: %v\n", root, err)
			errMu.Unlock()
			hadErr.Store(true)
			continue
		}
		ent := findEntry{
			root:   root,
			path:   root,
			name:   filepath.Base(root),
			depth:  0,
			mode:   fi.Mode(),
			fi:     fi,
			loaded: true,
			isDir:  fi.IsDir(),
			isLink: fi.Mode()&fs.ModeSymlink != 0,
		}
		pruned := false
		if opts.MinDepth <= 0 {
			rootState.pruned = false
			_ = expr.eval(&ent, rootState)
			pruned = rootState.pruned
		}
		if ent.isDir && !pruned && (opts.MaxDepth < 0 || opts.MaxDepth > 0) {
			rootDev, hasRootDev := walker.DeviceID(root, fi)
			enqueue(findDirJob{
				root:       root,
				dirPath:    root,
				depth:      0,
				rootDev:    rootDev,
				hasRootDev: hasRootDev,
			})
		}
	}
	if rootState.hadError {
		hadErr.Store(true)
	}
	jobMu.Lock()
	hasWork := pending > 0
	jobMu.Unlock()
	if !hasWork {
		return
	}

	threads := runtime.GOMAXPROCS(0)
	var wg sync.WaitGroup
	for range threads {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var slab walker.DirSlab
			// Per-worker buffered writer flushed to shared bw per directory.
			var localOut strings.Builder
			var localMu sync.Mutex
			localBW := bufio.NewWriterSize(&localOut, 16*1024)
			st := &findEvalState{
				now:       refNow,
				follow:    false,
				stdout:    localBW,
				outMu:     &localMu,
				stderr:    stderr,
				batchExec: batchExecs,
			}

			for {
				jobMu.Lock()
				for len(queue) == 0 && pending > 0 {
					cond.Wait()
				}
				if len(queue) == 0 && pending == 0 {
					jobMu.Unlock()
					return
				}
				job := queue[len(queue)-1]
				queue = queue[:len(queue)-1]
				jobMu.Unlock()

				processJob := func() {
					defer func() {
						jobMu.Lock()
						pending--
						if pending == 0 {
							cond.Broadcast()
						}
						jobMu.Unlock()
					}()
					nEntries, err := slab.ReadDir(job.dirPath)
					if err != nil {
						errMu.Lock()
						fmt.Fprintf(stderr, "gg --find: %s: %v\n", job.dirPath, err)
						errMu.Unlock()
						hadErr.Store(true)
						return
					}

					childDepth := job.depth + 1
					hasSep := strings.HasSuffix(job.dirPath, string(filepath.Separator)) || strings.HasSuffix(job.dirPath, "/")
					prefix := job.dirPath
					if !hasSep {
						prefix += string(filepath.Separator)
					}

					for ei := range nEntries {
						cname := slab.Name(ei)
						childPath := prefix + cname
						dt, typeKnown := slab.FileMode(ei)

						var ent findEntry
						if opts.XDev && job.hasRootDev {
							cfi, serr := os.Lstat(childPath)
							if serr != nil {
								errMu.Lock()
								fmt.Fprintf(stderr, "gg --find: %s: %v\n", childPath, serr)
								errMu.Unlock()
								hadErr.Store(true)
								continue
							}
							if dev, ok := walker.DeviceID(childPath, cfi); ok && dev != job.rootDev {
								continue
							}
							ent = findEntry{
								root:    job.root,
								path:    childPath,
								name:    cname,
								depth:   childDepth,
								mode:    cfi.Mode(),
								fi:      cfi,
								loaded:  true,
								hasType: true,
								isDir:   cfi.IsDir(),
								isLink:  cfi.Mode()&fs.ModeSymlink != 0,
							}
						} else if !typeKnown {
							cfi, serr := os.Lstat(childPath)
							if serr != nil {
								errMu.Lock()
								fmt.Fprintf(stderr, "gg --find: %s: %v\n", childPath, serr)
								errMu.Unlock()
								hadErr.Store(true)
								continue
							}
							ent = findEntry{
								root:    job.root,
								path:    childPath,
								name:    cname,
								depth:   childDepth,
								mode:    cfi.Mode(),
								fi:      cfi,
								loaded:  true,
								hasType: true,
								isDir:   cfi.IsDir(),
								isLink:  cfi.Mode()&fs.ModeSymlink != 0,
							}
						} else {
							// Zero-stat fast path using DirSlab (raw Getdents on Linux, unsorted ReadDir on macOS/Windows).
							// Predicates that need size/mtime/perm/uid lazily call ensureInfo().
							ent = findEntry{
								root:    job.root,
								path:    childPath,
								name:    cname,
								depth:   childDepth,
								mode:    dt,
								loaded:  false,
								hasType: true,
								isDir:   dt.IsDir(),
								isLink:  dt&fs.ModeSymlink != 0,
							}
						}

						pruned := false
						if childDepth >= opts.MinDepth {
							st.pruned = false
							_ = expr.eval(&ent, st)
							pruned = st.pruned
						}

						if ent.isDir && !pruned && (opts.MaxDepth < 0 || childDepth < opts.MaxDepth) {
							enqueue(findDirJob{
								root:       job.root,
								dirPath:    childPath,
								depth:      childDepth,
								rootDev:    job.rootDev,
								hasRootDev: job.hasRootDev,
							})
						}
					}

					_ = localBW.Flush()
					if localOut.Len() > 0 {
						outMu.Lock()
						_, _ = bw.WriteString(localOut.String())
						outMu.Unlock()
						localOut.Reset()
					}
					if st.hadError {
						hadErr.Store(true)
						st.hadError = false
					}
				}
				processJob()
			}
		}()
	}
	wg.Wait()
}

func walkFindNode(
	root, curPath, name string,
	depth int,
	fi os.FileInfo,
	opts *findGlobalOpts,
	expr findExpr,
	st *findEvalState,
	rootDev uint64,
	hasRootDev bool,
	visited map[string]struct{},
) {
	if st.quit {
		return
	}
	ent := findEntry{
		root:   root,
		path:   curPath,
		name:   name,
		depth:  depth,
		mode:   fi.Mode(),
		fi:     fi,
		loaded: true,
		isDir:  fi.IsDir(),
		isLink: fi.Mode()&fs.ModeSymlink != 0,
	}

	pruned := false
	if !opts.DepthFirst && depth >= opts.MinDepth {
		st.pruned = false
		_ = expr.eval(&ent, st)
		pruned = st.pruned
		if st.quit {
			return
		}
	}

	if ent.isDir && !pruned && (opts.MaxDepth < 0 || depth < opts.MaxDepth) {
		entries, err := os.ReadDir(curPath)
		if err != nil {
			fmt.Fprintf(st.stderr, "gg --find: %s: %v\n", curPath, err)
			st.hadError = true
		} else {
			for _, de := range entries {
				if st.quit {
					break
				}
				cname := de.Name()
				var childPath string
				if strings.HasSuffix(curPath, string(filepath.Separator)) || strings.HasSuffix(curPath, "/") {
					childPath = curPath + cname
				} else {
					childPath = curPath + string(filepath.Separator) + cname
				}

				var cfi os.FileInfo
				var serr error
				if opts.SymlinkMode == findSymlinkAll {
					cfi, serr = os.Stat(childPath)
					if serr != nil {
						// Broken symlink: fall back to lstat like GNU/BSD find -L
						cfi, serr = os.Lstat(childPath)
					}
				} else {
					cfi, serr = de.Info()
				}
				if serr != nil {
					fmt.Fprintf(st.stderr, "gg --find: %s: %v\n", childPath, serr)
					st.hadError = true
					continue
				}

				if opts.XDev && hasRootDev {
					if dev, ok := walker.DeviceID(childPath, cfi); ok && dev != rootDev {
						continue
					}
				}

				if opts.SymlinkMode == findSymlinkAll && cfi.IsDir() {
					if real, rerr := filepath.EvalSymlinks(childPath); rerr == nil {
						if _, seen := visited[real]; seen {
							continue
						}
						visited[real] = struct{}{}
						walkFindNode(root, childPath, cname, depth+1, cfi, opts, expr, st, rootDev, hasRootDev, visited)
						delete(visited, real)
						continue
					}
				}

				walkFindNode(root, childPath, cname, depth+1, cfi, opts, expr, st, rootDev, hasRootDev, visited)
			}
		}
	}

	if opts.DepthFirst && depth >= opts.MinDepth && !st.quit {
		_ = expr.eval(&ent, st)
	}
}

func matchFindFileType(m fs.FileMode, allowed map[byte]bool) bool {
	if allowed['l'] && m&fs.ModeSymlink != 0 {
		return true
	}
	if allowed['d'] && m.IsDir() {
		return true
	}
	if allowed['f'] && m.IsRegular() {
		return true
	}
	if allowed['p'] && m&fs.ModeNamedPipe != 0 {
		return true
	}
	if allowed['s'] && m&fs.ModeSocket != 0 {
		return true
	}
	if allowed['c'] && m&fs.ModeCharDevice != 0 {
		return true
	}
	if allowed['b'] && m&fs.ModeDevice != 0 && m&fs.ModeCharDevice == 0 {
		return true
	}
	return false
}

// fnmatchGlob implements POSIX fnmatch-style glob matching (*, ?, [...], \x)
// where '*' and '?' can also match '/' (matching POSIX find -name / -path).
func fnmatchGlob(pat, str string, caseInsensitive bool) bool {
	if caseInsensitive {
		pat = strings.ToLower(pat)
		str = strings.ToLower(str)
	}
	return fnmatchRunes([]rune(pat), []rune(str))
}

func fnmatchRunes(pat, str []rune) bool {
	pi, si := 0, 0
	starP, starS := -1, -1
	for si < len(str) {
		if pi < len(pat) {
			switch pat[pi] {
			case '*':
				starP = pi
				starS = si
				pi++
				continue
			case '?':
				pi++
				si++
				continue
			case '\\':
				if pi+1 < len(pat) && pat[pi+1] == str[si] {
					pi += 2
					si++
					continue
				}
			case '[':
				if nextP, ok := matchRuneClass(pat[pi+1:], str[si]); ok {
					pi += 1 + nextP
					si++
					continue
				}
			default:
				if pat[pi] == str[si] {
					pi++
					si++
					continue
				}
			}
		}
		if starP >= 0 {
			starS++
			si = starS
			pi = starP + 1
			continue
		}
		return false
	}
	for pi < len(pat) && pat[pi] == '*' {
		pi++
	}
	return pi == len(pat)
}

func matchRuneClass(pat []rune, ch rune) (int, bool) {
	if len(pat) == 0 {
		return 0, false
	}
	neg := false
	i := 0
	if pat[0] == '!' || pat[0] == '^' {
		neg = true
		i++
	}
	matched := false
	first := true
	for i < len(pat) {
		if pat[i] == ']' && !first {
			if neg {
				return i + 1, !matched
			}
			return i + 1, matched
		}
		first = false
		lo := pat[i]
		if lo == '\\' && i+1 < len(pat) {
			i++
			lo = pat[i]
		}
		if i+2 < len(pat) && pat[i+1] == '-' && pat[i+2] != ']' {
			hi := pat[i+2]
			if ch >= lo && ch <= hi {
				matched = true
			}
			i += 3
			continue
		}
		if ch == lo {
			matched = true
		}
		i++
	}
	return 0, false
}

type cmpKind int

const (
	cmpEq cmpKind = iota
	cmpGt
	cmpLt
)

func parseSignedInt(s string) (cmpKind, int64, error) {
	op := cmpEq
	if strings.HasPrefix(s, "+") {
		op = cmpGt
		s = s[1:]
	} else if strings.HasPrefix(s, "-") {
		op = cmpLt
		s = s[1:]
	}
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil || n < 0 {
		return op, 0, fmt.Errorf("invalid integer %q", s)
	}
	return op, n, nil
}

func compareInt64(val int64, op cmpKind, target int64) bool {
	switch op {
	case cmpGt:
		return val > target
	case cmpLt:
		return val < target
	default:
		return val == target
	}
}

func parseFindSize(s string) (cmpKind, int64, int64, error) {
	if s == "" {
		return cmpEq, 0, 0, fmt.Errorf("empty -size argument")
	}
	op := cmpEq
	if s[0] == '+' {
		op = cmpGt
		s = s[1:]
	} else if s[0] == '-' {
		op = cmpLt
		s = s[1:]
	}
	if s == "" {
		return cmpEq, 0, 0, fmt.Errorf("invalid -size argument")
	}
	unit := int64(512) // POSIX default: 512-byte blocks
	last := s[len(s)-1]
	if !unicode.IsDigit(rune(last)) {
		s = s[:len(s)-1]
		switch last {
		case 'c':
			unit = 1
		case 'w':
			unit = 2
		case 'b':
			unit = 512
		case 'k':
			unit = 1024
		case 'M':
			unit = 1024 * 1024
		case 'G':
			unit = 1024 * 1024 * 1024
		default:
			return cmpEq, 0, 0, fmt.Errorf("invalid -size unit %q", string(last))
		}
	}
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil || n < 0 {
		return cmpEq, 0, 0, fmt.Errorf("invalid -size value %q", s)
	}
	return op, n, unit, nil
}

const findHelpText = `gg --find - POSIX/GNU find-compatible mode

USAGE:
  gg --find [-H|-L|-P] [PATH ...] [EXPRESSION]

GLOBAL OPTIONS:
  -H, -L, -P                 Control symlink following (command-line, always, never)
  -maxdepth LEVELS           Descend at most LEVELS directories below starting points
  -mindepth LEVELS           Do not apply tests/actions at depths less than LEVELS
  -depth                     Process each directory's contents before the directory itself
  -xdev, -mount              Do not descend into directories on other filesystems
  -regextype TYPE            Regex syntax for -regex/-iregex (posix-extended, posix-basic)

TESTS:
  -name GLOB, -iname GLOB    Match basename against shell glob (case-sensitive / insensitive)
  -path GLOB, -ipath GLOB    Match full path against shell glob (-wholename / -iwholename)
  -regex RE, -iregex RE      Match full path against regular expression
  -type c[,c...]             File type: f (file), d (dir), l (symlink), p, s, b, c
  -size [+|-]N[cwbkMG]       File size in bytes (c), 2B words (w), 512B blocks (b), k, M, G
  -mtime [+|-]N              Modified time in 24-hour periods
  -mmin [+|-]N               Modified time in minutes
  -newer FILE                Modified more recently than FILE
  -empty                     Empty regular file or directory
  -executable, -readable, -writable
  -true, -false

OPERATORS:
  ( EXPR ), ! EXPR, -not EXPR, EXPR1 -a EXPR2 (implicit), EXPR1 -o EXPR2, EXPR1 , EXPR2

ACTIONS:
  -print                     Print matching path followed by newline (default)
  -print0                    Print matching path followed by NUL byte
  -prune                     Do not descend into current directory
  -delete                    Delete matching files/empty directories (implies -depth)
  -quit                      Exit immediately
  -exec CMD [ARGS] {} \;     Execute CMD for each match
  -exec CMD [ARGS] {} +      Execute CMD with batched matching paths
`
