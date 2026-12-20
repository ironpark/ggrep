// Package regexp is a SIMD- and Lazy-DFA-accelerated drop-in replacement for the Go
// standard library regexp package.
//
// Change a single import from "regexp" to "github.com/ironpark/ggrep/regexp" to unlock
// hardware SIMD literal/multi-literal search (ARM64 NEON / AMD64 AVX2 with GOEXPERIMENT=simd),
// AST prefiltering, and a pure-Go byte-level Lazy DFA while preserving 100% API and behavioral
// compatibility with the standard library regexp package.
package regexp

import (
	"bytes"
	"io"
	stdregexp "regexp"
	"regexp/syntax"
	"sync"
	"unicode/utf8"
	"unsafe"

	"github.com/ironpark/ggrep/internal/dfa"
	"github.com/ironpark/ggrep/internal/simdsearch"
)

// Regexp is the representation of a compiled regular expression.
// A Regexp is safe for concurrent use by multiple goroutines, except for
// configuration methods such as Regexp.Longest.
type Regexp struct {
	expr    string
	posix   bool
	longest bool

	plan compiledPlan

	// Exact SIMD engines (stratLiteral / stratMultiLiteral / stratFastConcat)
	useStdLitIdx  bool
	memmem        *simdsearch.Memmem
	teddy         *simdsearch.Teddy
	ac            *simdsearch.AhoCorasick
	fastConcat    *fastConcat

	// Prefilter engines (stratPrefilter)
	useStdPrefIdx bool
	prefMemmem    *simdsearch.Memmem
	prefTeddy     *simdsearch.Teddy
	prefSet       *simdsearch.ASCIISet

	// Pure-Go Byte-Level Lazy DFA (stratLazyDFA / stratLazyDFAFull)
	lazyDFA *dfa.LazyDFA

	// Standard library fallback / submatch / POSIX engine (lazily compiled for pure literals)
	stdOnce sync.Once
	stdRE   *stdregexp.Regexp
}

// Compile parses a regular expression and returns, if successful,
// a Regexp object that can be used to match against text.
func Compile(expr string) (*Regexp, error) {
	return compile(expr, false)
}

// CompilePOSIX is like Compile but restricts the regular expression to POSIX ERE
// syntax and changes the match semantics to leftmost-longest.
func CompilePOSIX(expr string) (*Regexp, error) {
	return compile(expr, true)
}

// MustCompile is like Compile but panics if the expression cannot be parsed.
func MustCompile(str string) *Regexp {
	re, err := Compile(str)
	if err != nil {
		panic(`regexp: Compile(` + quote(str) + `): ` + err.Error())
	}
	return re
}

// MustCompilePOSIX is like CompilePOSIX but panics if the expression cannot be parsed.
func MustCompilePOSIX(str string) *Regexp {
	re, err := CompilePOSIX(str)
	if err != nil {
		panic(`regexp: CompilePOSIX(` + quote(str) + `): ` + err.Error())
	}
	return re
}

func quote(s string) string {
	// Match stdlib strconv.Quote behavior without importing strconv just for panic formatting.
	var buf []byte
	buf = append(buf, '"')
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == '"' || c == '\\' {
			buf = append(buf, '\\', c)
		} else {
			buf = append(buf, c)
		}
	}
	buf = append(buf, '"')
	return string(buf)
}

func compile(expr string, posix bool) (*Regexp, error) {
	if posix {
		stdRE, err := stdregexp.CompilePOSIX(expr)
		if err != nil {
			return nil, err
		}
		re := &Regexp{
			expr:    expr,
			posix:   true,
			longest: true,
			plan:    compiledPlan{strat: stratStdlib},
			stdRE:   stdRE,
		}
		re.stdOnce.Do(func() {})
		return re, nil
	}

	synRE, err := syntax.Parse(expr, syntax.Perl)
	if err != nil {
		// Delegate to stdlib to guarantee exact identical error type/message.
		_, stdErr := stdregexp.Compile(expr)
		return nil, stdErr
	}

	plan := analyzePattern(synRE)
	re := &Regexp{
		expr: expr,
		plan: plan,
	}

	switch plan.strat {
	case stratLiteral:
		if !plan.litCI && simdsearch.ByteFreqRank(plan.lit[0]) <= 180 {
			re.useStdLitIdx = true
		} else {
			re.memmem = simdsearch.NewMemmem(plan.lit, plan.litCI)
		}
		// stdRE stays lazily initialized (never compiled for pure Match/Find/ReplaceAll!)
		return re, nil

	case stratMultiLiteral:
		if td := simdsearch.NewTeddy(plan.lits, plan.litsCI); td != nil {
			re.teddy = td
		} else {
			re.ac = simdsearch.NewAhoCorasick(plan.lits, plan.litsCI)
		}
		return re, nil

	case stratPrefilter:
		// Upgrade simple disjoint ASCII concat patterns (e.g. `user=[a-z]+`,
		// `func [A-Za-z_]+\(`, `[0-9]+\.[0-9]+ms`) to zero-stdlib fastConcat!
		if fc := tryCompileFastConcat(synRE); fc != nil {
			re.plan.strat = stratFastConcat
			re.fastConcat = fc
			return re, nil
		}
		stdRE, err := stdregexp.Compile(expr)
		if err != nil {
			return nil, err
		}
		re.stdRE = stdRE
		re.stdOnce.Do(func() {})
		switch plan.prefKind {
		case prefSingle:
			if !plan.prefCI && simdsearch.ByteFreqRank(plan.prefLit[0]) <= 180 {
				re.useStdPrefIdx = true
			} else {
				re.prefMemmem = simdsearch.NewMemmem(plan.prefLit, plan.prefCI)
			}
		case prefMulti:
			if td := simdsearch.NewTeddy(plan.prefLits, plan.prefCI); td != nil {
				re.prefTeddy = td
			} else {
				re.plan.strat = stratStdlib
			}
		case prefASCIISet:
			re.prefSet = simdsearch.NewASCIISet(plan.prefASCIISet)
		case prefNonASCII:
			// Uses simdsearch.IndexNonASCII directly
		default:
			re.plan.strat = stratStdlib
		}
		return re, nil

	case stratLazyDFA:
		stdRE, err := stdregexp.Compile(expr)
		if err != nil {
			return nil, err
		}
		re.stdRE = stdRE
		re.stdOnce.Do(func() {})
		if ld, err := dfa.Compile(synRE, '\n'); err == nil {
			re.lazyDFA = ld
		} else {
			re.plan.strat = stratStdlib
		}
		return re, nil

	case stratLazyDFAFull:
		stdRE, err := stdregexp.Compile(expr)
		if err != nil {
			return nil, err
		}
		re.stdRE = stdRE
		re.stdOnce.Do(func() {})
		if ld, err := dfa.CompileFull(synRE); err == nil {
			re.lazyDFA = ld
		} else {
			re.plan.strat = stratStdlib
		}
		return re, nil

	default:
		stdRE, err := stdregexp.Compile(expr)
		if err != nil {
			return nil, err
		}
		re.stdRE = stdRE
		re.stdOnce.Do(func() {})
		return re, nil
	}
}

func (re *Regexp) std() *stdregexp.Regexp {
	re.stdOnce.Do(func() {
		if re.posix {
			re.stdRE = stdregexp.MustCompilePOSIX(re.expr)
		} else {
			re.stdRE = stdregexp.MustCompile(re.expr)
			if re.longest {
				re.stdRE.Longest()
			}
		}
	})
	return re.stdRE
}

// Match reports whether the byte slice b contains any match of the regular expression pattern.
func Match(pattern string, b []byte) (matched bool, err error) {
	re, err := Compile(pattern)
	if err != nil {
		return false, err
	}
	return re.Match(b), nil
}

// MatchString reports whether the string s contains any match of the regular expression pattern.
func MatchString(pattern string, s string) (matched bool, err error) {
	re, err := Compile(pattern)
	if err != nil {
		return false, err
	}
	return re.MatchString(s), nil
}

// MatchReader reports whether the text returned by the RuneReader contains any match
// of the regular expression pattern.
func MatchReader(pattern string, r io.RuneReader) (matched bool, err error) {
	re, err := Compile(pattern)
	if err != nil {
		return false, err
	}
	return re.MatchReader(r), nil
}

// QuoteMeta returns a string that escapes all regular expression metacharacters
// inside the argument text.
func QuoteMeta(s string) string {
	return stdregexp.QuoteMeta(s)
}

func stringBytes(s string) []byte {
	if len(s) == 0 {
		return nil
	}
	return unsafe.Slice(unsafe.StringData(s), len(s))
}

// --- Configuration & Metadata ---

// String returns the source text used to compile the regular expression.
func (re *Regexp) String() string { return re.expr }

// Copy returns a new Regexp object copied from re.
func (re *Regexp) Copy() *Regexp {
	cp := &Regexp{
		expr:          re.expr,
		posix:         re.posix,
		longest:       re.longest,
		plan:          re.plan,
		useStdLitIdx:  re.useStdLitIdx,
		memmem:        re.memmem,
		teddy:         re.teddy,
		ac:            re.ac,
		fastConcat:    re.fastConcat,
		useStdPrefIdx: re.useStdPrefIdx,
		prefMemmem:    re.prefMemmem,
		prefTeddy:     re.prefTeddy,
		prefSet:       re.prefSet,
		lazyDFA:       re.lazyDFA,
	}
	if re.stdRE != nil {
		cp.stdRE = re.stdRE.Copy()
		cp.stdOnce.Do(func() {})
	}
	return cp
}

// Longest makes future searches prefer the leftmost-longest match.
func (re *Regexp) Longest() {
	re.longest = true
	if re.stdRE != nil {
		re.stdRE.Longest()
	}
}

func (re *Regexp) NumSubexp() int               { return re.std().NumSubexp() }
func (re *Regexp) SubexpNames() []string        { return re.std().SubexpNames() }
func (re *Regexp) SubexpIndex(name string) int  { return re.std().SubexpIndex(name) }
func (re *Regexp) LiteralPrefix() (string, bool) { return re.std().LiteralPrefix() }

func (re *Regexp) MarshalText() ([]byte, error) {
	return []byte(re.String()), nil
}

func (re *Regexp) AppendText(b []byte) ([]byte, error) {
	return append(b, re.String()...), nil
}

func (re *Regexp) UnmarshalText(text []byte) error {
	newRE, err := Compile(string(text))
	if err != nil {
		return err
	}
	re.expr = newRE.expr
	re.posix = newRE.posix
	re.longest = newRE.longest
	re.plan = newRE.plan
	re.useStdLitIdx = newRE.useStdLitIdx
	re.memmem = newRE.memmem
	re.teddy = newRE.teddy
	re.ac = newRE.ac
	re.fastConcat = newRE.fastConcat
	re.useStdPrefIdx = newRE.useStdPrefIdx
	re.prefMemmem = newRE.prefMemmem
	re.prefTeddy = newRE.prefTeddy
	re.prefSet = newRE.prefSet
	re.lazyDFA = newRE.lazyDFA
	re.stdOnce = sync.Once{}
	re.stdRE = newRE.stdRE
	if re.stdRE != nil {
		re.stdOnce.Do(func() {})
	}
	return nil
}

// --- Core Fast-Path Engines ---

func (re *Regexp) findPrefilter(b []byte) int {
	switch re.plan.prefKind {
	case prefSingle:
		if re.useStdPrefIdx {
			return bytes.Index(b, re.plan.prefLit)
		}
		return re.prefMemmem.Find(b)
	case prefMulti:
		pos, _ := re.prefTeddy.Find(b)
		return pos
	case prefASCIISet:
		return re.prefSet.Find(b)
	case prefNonASCII:
		return simdsearch.IndexNonASCII(b)
	default:
		return 0
	}
}

func (re *Regexp) resolveMultiLen(b []byte, pos int, matchedLen int) int {
	if !re.plan.hasPrefixOverlap {
		return matchedLen
	}
	rem := b[pos:]
	bestLen := -1
	for _, lit := range re.plan.lits {
		if len(lit) > len(rem) {
			continue
		}
		var ok bool
		if re.plan.litsCI {
			ok = equalFoldASCII(rem[:len(lit)], lit)
		} else {
			ok = bytes.Equal(rem[:len(lit)], lit)
		}
		if ok {
			if !re.longest {
				return len(lit) // Perl leftmost-first: first declared branch wins
			}
			if len(lit) > bestLen {
				bestLen = len(lit)
			}
		}
	}
	if bestLen >= 0 {
		return bestLen
	}
	return matchedLen
}

func equalFoldASCII(a, b []byte) bool {
	for i := range a {
		ca, cb := a[i], b[i]
		if ca == cb {
			continue
		}
		if ca >= 'A' && ca <= 'Z' {
			ca |= 0x20
		}
		if cb >= 'A' && cb <= 'Z' {
			cb |= 0x20
		}
		if ca != cb {
			return false
		}
	}
	return true
}

func lineBounds(b []byte, pos int) (int, int) {
	ls := 0
	if pos > 0 {
		if prev := simdsearch.LastIndexByte(b[:pos], '\n'); prev >= 0 {
			ls = prev + 1
		}
	}
	le := len(b)
	if nl := simdsearch.IndexByte(b[pos:], '\n'); nl >= 0 {
		le = pos + nl
	}
	return ls, le
}

func (re *Regexp) canUseLazyDFA(b []byte) bool {
	if re.lazyDFA == nil {
		return false
	}
	if re.plan.asciiOnly {
		return true
	}
	// Pure ASCII input has zero invalid UTF-8 bytes, so LazyDFA matches stdlib 100%.
	return simdsearch.IndexNonASCII(b) < 0
}

// findIndexAt returns the leftmost match [start, end] in b starting at or after from,
// or (-1, -1) if no match exists.
func (re *Regexp) findIndexAt(b []byte, from int) (int, int) {
	if from > len(b) {
		return -1, -1
	}
	switch re.plan.strat {
	case stratLiteral:
		var idx int
		if re.useStdLitIdx {
			idx = bytes.Index(b[from:], re.plan.lit)
		} else {
			idx = re.memmem.Find(b[from:])
		}
		if idx < 0 {
			return -1, -1
		}
		return from + idx, from + idx + len(re.plan.lit)

	case stratMultiLiteral:
		var idx, mlen int
		if re.teddy != nil {
			idx, mlen = re.teddy.Find(b[from:])
		} else {
			idx, mlen = re.ac.Find(b[from:])
		}
		if idx < 0 {
			return -1, -1
		}
		pos := from + idx
		mlen = re.resolveMultiLen(b, pos, mlen)
		return pos, pos + mlen

	case stratFastConcat:
		return re.fastConcat.findAt(b, from)

	case stratPrefilter:
		// Fast negative rejection & line/prefix jumping
		if !re.plan.canMatchNewline && !re.plan.hasAnyAnchor {
			// Single-line, unanchored: any match containing hit p lies strictly inside [ls, le].
			pos := from
			for pos <= len(b) {
				rel := re.findPrefilter(b[pos:])
				if rel < 0 {
					return -1, -1
				}
				hit := pos + rel
				ls, le := lineBounds(b, hit)
				if ls < from {
					ls = from
				}
				if loc := re.stdRE.FindIndex(b[ls:le]); loc != nil {
					return ls + loc[0], ls + loc[1]
				}
				if le >= len(b) {
					return -1, -1
				}
				pos = le + 1
			}
			return -1, -1
		}
		// Multiline or anchored:
		rel := re.findPrefilter(b[from:])
		if rel < 0 {
			return -1, -1
		}
		if re.plan.prefIsPrefix && !re.plan.hasLeftContext {
			// Every match must start at or after from+rel; guaranteed O(N) once.
			start := from + rel
			loc := re.stdRE.FindIndex(b[start:])
			if loc == nil {
				return -1, -1
			}
			return start + loc[0], start + loc[1]
		}
		// Anchored or inner literal that may span newlines: prefilter confirmed a hit exists;
		// delegate safely to stdlib (respecting full-buffer anchor context when from == 0).
		if from == 0 {
			loc := re.stdRE.FindIndex(b)
			if loc == nil {
				return -1, -1
			}
			return loc[0], loc[1]
		}
		// Note: FindAll uses stdlib directly when anchored/multiline; from > 0 only enters here for unanchored.
		loc := re.stdRE.FindIndex(b[from:])
		if loc == nil {
			return -1, -1
		}
		return from + loc[0], from + loc[1]

	case stratLazyDFA:
		if re.canUseLazyDFA(b[from:]) {
			ls, le, ok, fallback := re.lazyDFA.FindNextMatchingLine(b, from)
			if !fallback {
				if !ok {
					return -1, -1
				}
				if ls < from {
					ls = from
				}
				if loc := re.stdRE.FindIndex(b[ls:le]); loc != nil {
					return ls + loc[0], ls + loc[1]
				}
				return -1, -1
			}
		}
	}

	loc := re.std().FindIndex(b[from:])
	if loc == nil {
		return -1, -1
	}
	return from + loc[0], from + loc[1]
}

// --- Match ---

func (re *Regexp) Match(b []byte) bool {
	switch re.plan.strat {
	case stratLiteral:
		if re.useStdLitIdx {
			return bytes.Index(b, re.plan.lit) >= 0
		}
		return re.memmem.Find(b) >= 0
	case stratMultiLiteral:
		if re.teddy != nil {
			pos, _ := re.teddy.Find(b)
			return pos >= 0
		}
		pos, _ := re.ac.Find(b)
		return pos >= 0
	case stratFastConcat:
		s, _ := re.fastConcat.findAt(b, 0)
		return s >= 0
	case stratLazyDFA:
		if re.canUseLazyDFA(b) {
			_, _, ok, fallback := re.lazyDFA.FindNextMatchingLine(b, 0)
			if !fallback {
				return ok
			}
		}
		return re.stdRE.Match(b)
	case stratLazyDFAFull:
		if re.canUseLazyDFA(b) {
			ok, fallback := re.lazyDFA.HasMatchFull(b)
			if !fallback {
				return ok
			}
		}
		return re.stdRE.Match(b)
	case stratPrefilter:
		if !re.plan.canMatchNewline && !re.plan.hasAnyAnchor {
			pos := 0
			for pos <= len(b) {
				rel := re.findPrefilter(b[pos:])
				if rel < 0 {
					return false
				}
				hit := pos + rel
				ls, le := lineBounds(b, hit)
				if re.stdRE.Match(b[ls:le]) {
					return true
				}
				if le >= len(b) {
					return false
				}
				pos = le + 1
			}
			return false
		}
		s, _ := re.findIndexAt(b, 0)
		return s >= 0
	default:
		return re.std().Match(b)
	}
}

func (re *Regexp) MatchString(s string) bool {
	return re.Match(stringBytes(s))
}

func (re *Regexp) MatchReader(r io.RuneReader) bool {
	return re.std().MatchReader(r)
}

// --- Single Find ---

func (re *Regexp) FindIndex(b []byte) []int {
	s, e := re.findIndexAt(b, 0)
	if s < 0 {
		return nil
	}
	return []int{s, e}
}

func (re *Regexp) Find(b []byte) []byte {
	s, e := re.findIndexAt(b, 0)
	if s < 0 {
		return nil
	}
	return b[s:e:e]
}

func (re *Regexp) FindStringIndex(s string) []int {
	return re.FindIndex(stringBytes(s))
}

func (re *Regexp) FindString(s string) string {
	st, en := re.findIndexAt(stringBytes(s), 0)
	if st < 0 {
		return ""
	}
	return s[st:en]
}

func (re *Regexp) FindSubmatchIndex(b []byte) []int {
	switch re.plan.strat {
	case stratLiteral, stratMultiLiteral, stratFastConcat:
		// Pure literal/alternation/fastConcat may still contain capture groups (e.g. `(foo)`).
		// If NumSubexp() == 0, avoid stdlib completely!
		s, e := re.findIndexAt(b, 0)
		if s < 0 {
			return nil
		}
		if re.std().NumSubexp() == 0 {
			return []int{s, e}
		}
		sub := re.std().FindSubmatchIndex(b[s:e])
		for i := range sub {
			if sub[i] >= 0 {
				sub[i] += s
			}
		}
		return sub

	case stratPrefilter, stratLazyDFA:
		if !re.plan.canMatchNewline && !re.plan.hasAnyAnchor {
			s, _ := re.findIndexAt(b, 0)
			if s < 0 {
				return nil
			}
			ls, le := lineBounds(b, s)
			sub := re.stdRE.FindSubmatchIndex(b[ls:le])
			for i := range sub {
				if sub[i] >= 0 {
					sub[i] += ls
				}
			}
			return sub
		}
	}
	return re.std().FindSubmatchIndex(b)
}

func (re *Regexp) FindSubmatch(b []byte) [][]byte {
	loc := re.FindSubmatchIndex(b)
	if loc == nil {
		return nil
	}
	out := make([][]byte, len(loc)/2)
	for i := range out {
		s, e := loc[2*i], loc[2*i+1]
		if s >= 0 {
			out[i] = b[s:e:e]
		}
	}
	return out
}

func (re *Regexp) FindStringSubmatchIndex(s string) []int {
	return re.FindSubmatchIndex(stringBytes(s))
}

func (re *Regexp) FindStringSubmatch(s string) []string {
	loc := re.FindSubmatchIndex(stringBytes(s))
	if loc == nil {
		return nil
	}
	out := make([]string, len(loc)/2)
	for i := range out {
		st, en := loc[2*i], loc[2*i+1]
		if st >= 0 {
			out[i] = s[st:en]
		}
	}
	return out
}

func (re *Regexp) FindReaderIndex(r io.RuneReader) []int {
	return re.std().FindReaderIndex(r)
}

func (re *Regexp) FindReaderSubmatchIndex(r io.RuneReader) []int {
	return re.std().FindReaderSubmatchIndex(r)
}

// --- FindAll ---

func (re *Regexp) canFastFindAll() bool {
	switch re.plan.strat {
	case stratLiteral, stratMultiLiteral, stratFastConcat:
		return true
	case stratPrefilter, stratLazyDFA:
		return !re.plan.canMatchNewline && !re.plan.hasAnyAnchor
	default:
		return false
	}
}

func (re *Regexp) allMatches(b []byte, n int, fn func(s, e int)) {
	if n == 0 {
		return
	}
	if n < 0 {
		n = len(b) + 1
	}
	pos := 0
	for count := 0; count < n && pos <= len(b); count++ {
		s, e := re.findIndexAt(b, pos)
		if s < 0 {
			break
		}
		fn(s, e)
		if e > pos {
			pos = e
		} else {
			// Empty match: advance by 1 UTF-8 rune (stdlib semantics)
			if pos >= len(b) {
				break
			}
			_, sz := utf8.DecodeRune(b[pos:])
			pos += sz
		}
	}
}

func (re *Regexp) FindAllIndex(b []byte, n int) [][]int {
	if !re.canFastFindAll() {
		return re.std().FindAllIndex(b, n)
	}
	var slab []int
	re.allMatches(b, n, func(s, e int) {
		slab = append(slab, s, e)
	})
	if len(slab) == 0 {
		return nil
	}
	count := len(slab) / 2
	out := make([][]int, count)
	for i := range count {
		out[i] = slab[2*i : 2*i+2 : 2*i+2]
	}
	return out
}

func (re *Regexp) FindAll(b []byte, n int) [][]byte {
	if !re.canFastFindAll() {
		return re.std().FindAll(b, n)
	}
	var out [][]byte
	re.allMatches(b, n, func(s, e int) {
		out = append(out, b[s:e:e])
	})
	return out
}

func (re *Regexp) FindAllStringIndex(s string, n int) [][]int {
	return re.FindAllIndex(stringBytes(s), n)
}

func (re *Regexp) FindAllString(s string, n int) []string {
	if !re.canFastFindAll() {
		return re.std().FindAllString(s, n)
	}
	var out []string
	re.allMatches(stringBytes(s), n, func(st, en int) {
		out = append(out, s[st:en])
	})
	return out
}

func (re *Regexp) FindAllSubmatchIndex(b []byte, n int) [][]int {
	if !re.canFastFindAll() {
		return re.std().FindAllSubmatchIndex(b, n)
	}
	if re.std().NumSubexp() == 0 {
		return re.FindAllIndex(b, n)
	}
	var out [][]int
	re.allMatches(b, n, func(s, e int) {
		sub := re.std().FindSubmatchIndex(b[s:e])
		for i := range sub {
			if sub[i] >= 0 {
				sub[i] += s
			}
		}
		out = append(out, sub)
	})
	return out
}

func (re *Regexp) FindAllSubmatch(b []byte, n int) [][][]byte {
	if !re.canFastFindAll() {
		return re.std().FindAllSubmatch(b, n)
	}
	locs := re.FindAllSubmatchIndex(b, n)
	if len(locs) == 0 {
		return nil
	}
	out := make([][][]byte, len(locs))
	for i, loc := range locs {
		row := make([][]byte, len(loc)/2)
		for j := range row {
			s, e := loc[2*j], loc[2*j+1]
			if s >= 0 {
				row[j] = b[s:e:e]
			}
		}
		out[i] = row
	}
	return out
}

func (re *Regexp) FindAllStringSubmatchIndex(s string, n int) [][]int {
	return re.FindAllSubmatchIndex(stringBytes(s), n)
}

func (re *Regexp) FindAllStringSubmatch(s string, n int) [][]string {
	if !re.canFastFindAll() {
		return re.std().FindAllStringSubmatch(s, n)
	}
	locs := re.FindAllSubmatchIndex(stringBytes(s), n)
	if len(locs) == 0 {
		return nil
	}
	out := make([][]string, len(locs))
	for i, loc := range locs {
		row := make([]string, len(loc)/2)
		for j := range row {
			st, en := loc[2*j], loc[2*j+1]
			if st >= 0 {
				row[j] = s[st:en]
			}
		}
		out[i] = row
	}
	return out
}

// --- Replace & Expand & Split ---

func (re *Regexp) Expand(dst []byte, template []byte, src []byte, match []int) []byte {
	return re.std().Expand(dst, template, src, match)
}

func (re *Regexp) ExpandString(dst []byte, template string, src string, match []int) []byte {
	return re.std().ExpandString(dst, template, src, match)
}

func (re *Regexp) ReplaceAllLiteral(src, repl []byte) []byte {
	if !re.canFastFindAll() {
		return re.std().ReplaceAllLiteral(src, repl)
	}
	var out []byte
	last := 0
	re.allMatches(src, -1, func(s, e int) {
		if out == nil {
			out = make([]byte, 0, len(src))
		}
		out = append(out, src[last:s]...)
		out = append(out, repl...)
		last = e
	})
	if out == nil {
		// stdlib ReplaceAllLiteral returns a copy of src (or nil if src is nil).
		if src == nil {
			return nil
		}
		cp := make([]byte, len(src))
		copy(cp, src)
		return cp
	}
	out = append(out, src[last:]...)
	return out
}

func (re *Regexp) ReplaceAllLiteralString(src, repl string) string {
	if !re.canFastFindAll() {
		return re.std().ReplaceAllLiteralString(src, repl)
	}
	b := stringBytes(src)
	var out []byte
	last := 0
	re.allMatches(b, -1, func(s, e int) {
		if out == nil {
			out = make([]byte, 0, len(src))
		}
		out = append(out, src[last:s]...)
		out = append(out, repl...)
		last = e
	})
	if out == nil {
		return src
	}
	out = append(out, src[last:]...)
	return string(out)
}

func (re *Regexp) ReplaceAll(src, repl []byte) []byte {
	if !bytes.ContainsRune(repl, '$') {
		return re.ReplaceAllLiteral(src, repl)
	}
	if !re.canFastFindAll() {
		return re.std().ReplaceAll(src, repl)
	}
	var out []byte
	last := 0
	numSub := re.std().NumSubexp()
	re.allMatches(src, -1, func(s, e int) {
		if out == nil {
			out = make([]byte, 0, len(src))
		}
		out = append(out, src[last:s]...)
		var match []int
		if numSub == 0 {
			match = []int{s, e}
		} else {
			match = re.std().FindSubmatchIndex(src[s:e])
			for i := range match {
				if match[i] >= 0 {
					match[i] += s
				}
			}
		}
		out = re.std().Expand(out, repl, src, match)
		last = e
	})
	if out == nil {
		if src == nil {
			return nil
		}
		cp := make([]byte, len(src))
		copy(cp, src)
		return cp
	}
	out = append(out, src[last:]...)
	return out
}

func (re *Regexp) ReplaceAllString(src, repl string) string {
	if !bytes.ContainsRune(stringBytes(repl), '$') {
		return re.ReplaceAllLiteralString(src, repl)
	}
	if !re.canFastFindAll() {
		return re.std().ReplaceAllString(src, repl)
	}
	b := stringBytes(src)
	var out []byte
	last := 0
	numSub := re.std().NumSubexp()
	re.allMatches(b, -1, func(s, e int) {
		if out == nil {
			out = make([]byte, 0, len(src))
		}
		out = append(out, src[last:s]...)
		var match []int
		if numSub == 0 {
			match = []int{s, e}
		} else {
			match = re.std().FindSubmatchIndex(b[s:e])
			for i := range match {
				if match[i] >= 0 {
					match[i] += s
				}
			}
		}
		out = re.std().ExpandString(out, repl, src, match)
		last = e
	})
	if out == nil {
		return src
	}
	out = append(out, src[last:]...)
	return string(out)
}

func (re *Regexp) ReplaceAllFunc(src []byte, repl func([]byte) []byte) []byte {
	if !re.canFastFindAll() {
		return re.std().ReplaceAllFunc(src, repl)
	}
	var out []byte
	last := 0
	re.allMatches(src, -1, func(s, e int) {
		if out == nil {
			out = make([]byte, 0, len(src))
		}
		out = append(out, src[last:s]...)
		out = append(out, repl(src[s:e:e])...)
		last = e
	})
	if out == nil {
		if src == nil {
			return nil
		}
		cp := make([]byte, len(src))
		copy(cp, src)
		return cp
	}
	out = append(out, src[last:]...)
	return out
}

func (re *Regexp) ReplaceAllStringFunc(src string, repl func(string) string) string {
	if !re.canFastFindAll() {
		return re.std().ReplaceAllStringFunc(src, repl)
	}
	b := stringBytes(src)
	var out []byte
	last := 0
	re.allMatches(b, -1, func(s, e int) {
		if out == nil {
			out = make([]byte, 0, len(src))
		}
		out = append(out, src[last:s]...)
		out = append(out, repl(src[s:e])...)
		last = e
	})
	if out == nil {
		return src
	}
	out = append(out, src[last:]...)
	return string(out)
}

func (re *Regexp) Split(s string, n int) []string {
	if n == 0 {
		return nil
	}
	if len(re.expr) > 0 && len(s) == 0 {
		return []string{""}
	}
	if !re.canFastFindAll() {
		return re.std().Split(s, n)
	}
	matches := re.FindAllStringIndex(s, n)
	strings := make([]string, 0, len(matches)+1)
	beg := 0
	end := 0
	for _, match := range matches {
		if n > 0 && len(strings) >= n-1 {
			break
		}
		end = match[0]
		if match[1] != 0 {
			strings = append(strings, s[beg:end])
		}
		beg = match[1]
	}
	if end != len(s) {
		strings = append(strings, s[beg:])
	}
	return strings
}
