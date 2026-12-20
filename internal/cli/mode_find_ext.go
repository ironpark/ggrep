package cli

import (
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

type permMatchMode int

const (
	permExact permMatchMode = iota // MODE
	permAll                        // -MODE (all bits set)
	permAny                        // /MODE or +MODE (any bit set)
)

func parseFindPerm(spec string) (permMatchMode, uint32, error) {
	if spec == "" {
		return permExact, 0, fmt.Errorf("empty -perm argument")
	}
	mode := permExact
	s := spec
	switch s[0] {
	case '-':
		mode = permAll
		s = s[1:]
	case '/', '+':
		mode = permAny
		s = s[1:]
	}
	if s == "" {
		return permExact, 0, fmt.Errorf("invalid -perm argument %q", spec)
	}
	// Octal mode (e.g. 644, 0755, 4755)
	if s[0] >= '0' && s[0] <= '7' {
		v, err := strconv.ParseUint(s, 8, 32)
		if err != nil {
			return permExact, 0, fmt.Errorf("invalid octal -perm %q", spec)
		}
		return mode, uint32(v) & 0o7777, nil
	}
	// Symbolic mode (e.g. u+x, g=r, a+rw, u+rwx,go+rx)
	var bits uint32
	for clause := range strings.SplitSeq(s, ",") {
		if clause == "" {
			continue
		}
		i := 0
		var who uint32
		for i < len(clause) {
			switch clause[i] {
			case 'u':
				who |= 0o700
			case 'g':
				who |= 0o070
			case 'o':
				who |= 0o007
			case 'a':
				who |= 0o777
			default:
				goto parseOp
			}
			i++
		}
	parseOp:
		if who == 0 {
			who = 0o777
		}
		if i >= len(clause) {
			return permExact, 0, fmt.Errorf("invalid symbolic -perm %q", spec)
		}
		op := clause[i]
		if op != '+' && op != '=' && op != '-' {
			return permExact, 0, fmt.Errorf("invalid symbolic -perm operator in %q", spec)
		}
		i++
		var permBits uint32
		for ; i < len(clause); i++ {
			switch clause[i] {
			case 'r':
				permBits |= 0o444 & who
			case 'w':
				permBits |= 0o222 & who
			case 'x', 'X':
				permBits |= 0o111 & who
			case 's':
				if who&0o700 != 0 {
					permBits |= 0o4000
				}
				if who&0o070 != 0 {
					permBits |= 0o2000
				}
			case 't':
				permBits |= 0o1000
			default:
				return permExact, 0, fmt.Errorf("invalid symbolic -perm char %q in %q", clause[i], spec)
			}
		}
		switch op {
		case '+', '=':
			bits |= permBits
		case '-':
			bits &^= permBits
		}
	}
	return mode, bits, nil
}

func fileModeUnixBits(m fs.FileMode) uint32 {
	bits := uint32(m.Perm())
	if m&fs.ModeSetuid != 0 {
		bits |= 0o4000
	}
	if m&fs.ModeSetgid != 0 {
		bits |= 0o2000
	}
	if m&fs.ModeSticky != 0 {
		bits |= 0o1000
	}
	return bits
}

func matchFindPerm(m fs.FileMode, mode permMatchMode, target uint32) bool {
	actual := fileModeUnixBits(m)
	switch mode {
	case permAll:
		return (actual & target) == target
	case permAny:
		if target == 0 {
			return true
		}
		return (actual & target) != 0
	default:
		return actual == target
	}
}

func resolveUserID(spec string) (uint32, error) {
	if u, err := user.Lookup(spec); err == nil {
		if id, perr := strconv.ParseUint(u.Uid, 10, 32); perr == nil {
			return uint32(id), nil
		}
	}
	if id, err := strconv.ParseUint(spec, 10, 32); err == nil {
		return uint32(id), nil
	}
	return 0, fmt.Errorf("unknown user %q", spec)
}

func resolveGroupID(spec string) (uint32, error) {
	if g, err := user.LookupGroup(spec); err == nil {
		if id, perr := strconv.ParseUint(g.Gid, 10, 32); perr == nil {
			return uint32(id), nil
		}
	}
	if id, err := strconv.ParseUint(spec, 10, 32); err == nil {
		return uint32(id), nil
	}
	return 0, fmt.Errorf("unknown group %q", spec)
}

var (
	uidNameCache sync.Map
	gidNameCache sync.Map
)

func lookupUserName(uid uint32) string {
	if v, ok := uidNameCache.Load(uid); ok {
		return v.(string)
	}
	s := strconv.FormatUint(uint64(uid), 10)
	if u, err := user.LookupId(s); err == nil && u.Username != "" {
		s = u.Username
	}
	uidNameCache.Store(uid, s)
	return s
}

func lookupGroupName(gid uint32) string {
	if v, ok := gidNameCache.Load(gid); ok {
		return v.(string)
	}
	s := strconv.FormatUint(uint64(gid), 10)
	if g, err := user.LookupGroupId(s); err == nil && g.Name != "" {
		s = g.Name
	}
	gidNameCache.Store(gid, s)
	return s
}

func fileTypeChar(m fs.FileMode) byte {
	switch {
	case m&fs.ModeSymlink != 0:
		return 'l'
	case m.IsDir():
		return 'd'
	case m.IsRegular():
		return 'f'
	case m&fs.ModeNamedPipe != 0:
		return 'p'
	case m&fs.ModeSocket != 0:
		return 's'
	case m&fs.ModeCharDevice != 0:
		return 'c'
	case m&fs.ModeDevice != 0:
		return 'b'
	default:
		return 'U'
	}
}

func formatFindLsLine(e *findEntry, fi os.FileInfo) string {
	es := extractExtStat(fi)
	kb := (es.Blocks + 1) / 2
	if !es.HasSys {
		kb = (fi.Size() + 1023) / 1024
	}
	uname := lookupUserName(es.UID)
	gname := lookupGroupName(es.GID)
	mt := fi.ModTime().Format("Jan _2 15:04")
	line := fmt.Sprintf("%8d %4d %s %3d %-8s %-8s %8d %s %s",
		es.Ino, kb, fi.Mode().String(), es.Nlink, uname, gname, fi.Size(), mt, e.path)
	if fi.Mode()&fs.ModeSymlink != 0 {
		if target, err := os.Readlink(e.path); err == nil {
			line += " -> " + target
		}
	}
	return line + "\n"
}

// formatFindPrintf implements GNU find -printf directives.
func formatFindPrintf(format string, e *findEntry, st *findEvalState) string {
	var b strings.Builder
	b.Grow(len(format) + len(e.path))

	fi, _ := e.ensureInfo(st.follow)
	var es extFileStat
	if fi != nil {
		es = extractExtStat(fi)
	}

	for i := 0; i < len(format); i++ {
		c := format[i]
		if c == '\\' && i+1 < len(format) {
			i++
			switch format[i] {
			case 'n':
				b.WriteByte('\n')
			case 't':
				b.WriteByte('\t')
			case 'r':
				b.WriteByte('\r')
			case '0':
				b.WriteByte(0)
			case '\\':
				b.WriteByte('\\')
			default:
				b.WriteByte('\\')
				b.WriteByte(format[i])
			}
			continue
		}
		if c != '%' || i+1 >= len(format) {
			b.WriteByte(c)
			continue
		}
		i++
		// Skip optional field width / flags like %-10s, %03m
		for i < len(format) && (format[i] == '-' || format[i] == '+' || format[i] == ' ' || format[i] == '#' || (format[i] >= '0' && format[i] <= '9') || format[i] == '.') {
			i++
		}
		if i >= len(format) {
			break
		}
		spec := format[i]
		switch spec {
		case '%':
			b.WriteByte('%')
		case 'p':
			b.WriteString(e.path)
		case 'P':
			rel := strings.TrimPrefix(e.path, e.root)
			rel = strings.TrimLeft(rel, "/\\")
			b.WriteString(rel)
		case 'f':
			b.WriteString(e.name)
		case 'h':
			b.WriteString(filepath.Dir(e.path))
		case 'H':
			b.WriteString(e.root)
		case 'd':
			b.WriteString(strconv.Itoa(e.depth))
		case 's':
			if fi != nil {
				b.WriteString(strconv.FormatInt(fi.Size(), 10))
			} else {
				b.WriteByte('0')
			}
		case 'b':
			b.WriteString(strconv.FormatInt(es.Blocks, 10))
		case 'k':
			b.WriteString(strconv.FormatInt((es.Blocks+1)/2, 10))
		case 'i':
			b.WriteString(strconv.FormatUint(es.Ino, 10))
		case 'n':
			b.WriteString(strconv.FormatUint(es.Nlink, 10))
		case 'u':
			b.WriteString(lookupUserName(es.UID))
		case 'g':
			b.WriteString(lookupGroupName(es.GID))
		case 'U':
			b.WriteString(strconv.FormatUint(uint64(es.UID), 10))
		case 'G':
			b.WriteString(strconv.FormatUint(uint64(es.GID), 10))
		case 'y':
			if fi != nil {
				b.WriteByte(fileTypeChar(fi.Mode()))
			} else {
				b.WriteByte('U')
			}
		case 'Y':
			if sfi, err := os.Stat(e.path); err == nil {
				b.WriteByte(fileTypeChar(sfi.Mode()))
			} else if fi != nil && fi.Mode()&fs.ModeSymlink != 0 {
				b.WriteByte('N') // broken symlink
			} else {
				b.WriteByte('?')
			}
		case 'm':
			if fi != nil {
				b.WriteString(strconv.FormatUint(uint64(fileModeUnixBits(fi.Mode())), 8))
			} else {
				b.WriteByte('0')
			}
		case 'M':
			if fi != nil {
				b.WriteString(fi.Mode().String())
			}
		case 'l':
			if fi != nil && fi.Mode()&fs.ModeSymlink != 0 {
				if target, err := os.Readlink(e.path); err == nil {
					b.WriteString(target)
				}
			}
		case 'T', 'A', 'C':
			if i+1 < len(format) {
				i++
				tfmt := format[i]
				var tm time.Time
				if fi != nil {
					switch spec {
					case 'T':
						tm = fi.ModTime()
					case 'A':
						tm = es.Atime
					case 'C':
						tm = es.Ctime
					}
				}
				writeFindTimeFmt(&b, tm, tfmt)
			}
		default:
			b.WriteByte('%')
			b.WriteByte(spec)
		}
	}
	return b.String()
}

func writeFindTimeFmt(b *strings.Builder, tm time.Time, code byte) {
	switch code {
	case '@':
		fmt.Fprintf(b, "%d.%09d", tm.Unix(), tm.Nanosecond())
	case 'Y':
		b.WriteString(tm.Format("2006"))
	case 'm':
		b.WriteString(tm.Format("01"))
	case 'd':
		b.WriteString(tm.Format("02"))
	case 'H':
		b.WriteString(tm.Format("15"))
	case 'M':
		b.WriteString(tm.Format("04"))
	case 'S':
		b.WriteString(tm.Format("05"))
	case 'F':
		b.WriteString(tm.Format("2006-01-02"))
	case 'T':
		b.WriteString(tm.Format("15:04:05"))
	case '+':
		b.WriteString(tm.Format("2006-01-02+15:04:05"))
	case 'c':
		b.WriteString(tm.Format(time.ANSIC))
	default:
		b.WriteString(tm.Format(time.RFC3339))
	}
}

type findExecDirBatch struct {
	cmd    string
	args   []string
	mu     sync.Mutex
	byDir  map[string][]string
	dirOrd []string
}

func (b *findExecDirBatch) add(fullPath string) {
	dir := filepath.Dir(fullPath)
	base := "." + string(filepath.Separator) + filepath.Base(fullPath)
	b.mu.Lock()
	if b.byDir == nil {
		b.byDir = make(map[string][]string)
	}
	if _, ok := b.byDir[dir]; !ok {
		b.dirOrd = append(b.dirOrd, dir)
	}
	b.byDir[dir] = append(b.byDir[dir], base)
	b.mu.Unlock()
}

func (b *findExecDirBatch) flush(stdout, stderr io.Writer) bool {
	b.mu.Lock()
	dirs := b.dirOrd
	byDir := b.byDir
	b.dirOrd = nil
	b.byDir = nil
	b.mu.Unlock()
	ok := true
	const maxChunk = 1024
	for _, dir := range dirs {
		bases := byDir[dir]
		for start := 0; start < len(bases); start += maxChunk {
			end := min(start+maxChunk, len(bases))
			argv := make([]string, 0, len(b.args)+(end-start))
			argv = append(argv, b.args...)
			argv = append(argv, bases[start:end]...)
			c := exec.Command(b.cmd, argv...)
			c.Dir = dir
			c.Stdout = stdout
			c.Stderr = stderr
			if err := c.Run(); err != nil {
				ok = false
			}
		}
	}
	return ok
}

func floorDivDuration(age, unit time.Duration) int64 {
	if age >= 0 {
		return int64(age / unit)
	}
	return -int64((-age + unit - 1) / unit)
}
