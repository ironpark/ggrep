package matcher

import (
	"bytes"
	"fmt"
	"regexp"
	"regexp/syntax"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/ironpark/ggrep/internal/backref"
	"github.com/ironpark/ggrep/internal/dfa"
	"github.com/ironpark/ggrep/internal/simdsearch"
)

// Config controls how patterns are compiled and matched.
type Config struct {
	Patterns        []string
	FixedStrings    bool
	IgnoreCase      bool
	SmartCase       bool
	WordRegexp      bool
	LineRegexp      bool
	Multiline       bool
	MultilineDotall bool
	CRLF            bool
	NullData        bool
	NoUnicode       bool
	Replace         *string
}

type strategy int

const (
	stratSingleLiteral strategy = iota
	stratMultiTeddy
	stratMultiAC
	stratPrefilterRegex
	stratLazyDFA
	stratPrefilterDFA
	stratFullRegex
)

// regexEngine is satisfied by both Go's *regexp.Regexp and *backref.Regexp.
type regexEngine interface {
	Match(b []byte) bool
	FindIndex(b []byte) []int
	FindAllIndex(b []byte, n int) [][]int
	FindSubmatchIndex(b []byte) []int
	ReplaceAll(src, repl []byte) []byte
	Expand(dst, template, src []byte, match []int) []byte
}

// Matcher is a thread-safe, SIMD-accelerated pattern matcher.
type Matcher struct {
	cfg       Config
	strat     strategy
	lineTerm  byte
	isBackref bool

	// Pure literal searchers
	memmem *simdsearch.Memmem
	teddy  *simdsearch.Teddy
	ac     *simdsearch.AhoCorasick

	// Prefilter for stratPrefilterRegex
	prefKind   prefilterKind
	prefMemmem *simdsearch.Memmem
	prefTeddy  *simdsearch.Teddy
	prefSet    *simdsearch.ASCIISet

	// Byte-level Lazy DFA:
	// - lazyDFA is exact (no regex verification needed when !fb)
	// - prefDFA is a relaxed sound prefilter (e.g. \b stripped; requires m.re.Match confirmation)
	lazyDFA *dfa.LazyDFA
	prefDFA *dfa.LazyDFA

	// Compiled regex engine (*regexp.Regexp or *backref.Regexp)
	re regexEngine

	// Normalized parsed AST (nil for fast-path FixedStrings)
	synRE *syntax.Regexp

	// Replacement metadata
	hasReplace       bool
	replaceStr       string
	replaceHasExpand bool
}

// isWordByte checks ASCII word character [0-9A-Za-z_].
var wordTable = func() [256]bool {
	var t [256]bool
	for c := '0'; c <= '9'; c++ {
		t[c] = true
	}
	for c := 'A'; c <= 'Z'; c++ {
		t[c] = true
	}
	for c := 'a'; c <= 'z'; c++ {
		t[c] = true
	}
	t['_'] = true
	return t
}()

func isWordByte(b byte) bool {
	return wordTable[b]
}

func isUnicodeWordRune(r rune) bool {
	if r < 128 {
		return wordTable[byte(r)]
	}
	return unicode.IsLetter(r) || unicode.IsMark(r) || unicode.IsNumber(r) || unicode.Is(unicode.Pc, r)
}

// preprocessRustFlags translates Rust/ripgrep inline `(?-u)` / `(?u)` / `(?-u:...)` flags
// (which Go's regexp/syntax does not recognize) into Go-compatible syntax and reports
// whether ASCII-only mode was explicitly requested.
func preprocessRustFlags(pat string, noUnicode bool) (string, bool) {
	asciiMode := noUnicode
	if !strings.Contains(pat, "(?") {
		return pat, asciiMode
	}
	// Handle common ripgrep benchsuite / user patterns: (?-u), (?u), (?-u:...)
	if strings.HasPrefix(pat, "(?-u)") {
		asciiMode = true
		pat = pat[len("(?-u)"):]
	} else if strings.HasPrefix(pat, "(?u)") {
		asciiMode = false
		pat = pat[len("(?u)"):]
	}
	if strings.Contains(pat, "(?-u:") {
		asciiMode = true
		pat = strings.ReplaceAll(pat, "(?-u:", "(?:")
	}
	if strings.Contains(pat, "(?u:") {
		pat = strings.ReplaceAll(pat, "(?u:", "(?:")
	}
	if strings.Contains(pat, "(?-u)") {
		asciiMode = true
		pat = strings.ReplaceAll(pat, "(?-u)", "")
	}
	if strings.Contains(pat, "(?u)") {
		pat = strings.ReplaceAll(pat, "(?u)", "")
	}
	return pat, asciiMode
}

// expandUnicodeWordClasses rewrites \w and \W outside character classes to Unicode word classes
// to match ripgrep/Rust regex semantics when Unicode mode is enabled.
func expandUnicodeWordClasses(pat string) string {
	if !strings.Contains(pat, `\w`) && !strings.Contains(pat, `\W`) {
		return pat
	}
	var sb strings.Builder
	sb.Grow(len(pat) + 32)
	inClass := false
	for i := 0; i < len(pat); i++ {
		c := pat[i]
		if c == '\\' && i+1 < len(pat) {
			nxt := pat[i+1]
			if !inClass && nxt == 'w' {
				sb.WriteString(`[\p{L}\p{M}\p{Nd}\p{Pc}]`)
				i++
				continue
			}
			if !inClass && nxt == 'W' {
				sb.WriteString(`[^\p{L}\p{M}\p{Nd}\p{Pc}]`)
				i++
				continue
			}
			sb.WriteByte(c)
			sb.WriteByte(nxt)
			i++
			continue
		}
		if c == '[' && !inClass {
			inClass = true
		} else if c == ']' && inClass {
			inClass = false
		}
		sb.WriteByte(c)
	}
	return sb.String()
}

// hasSmartCaseUpper returns true if pat contains an uppercase literal character
// (ignoring regex escape sequences like \S, \D, \W, \B, \A, \Z, \P when !fixed).
func hasSmartCaseUpper(pat string, fixed bool) bool {
	if fixed {
		for _, r := range pat {
			if unicode.IsUpper(r) {
				return true
			}
		}
		return false
	}
	escaped := false
	inClass := false
	for i := 0; i < len(pat); {
		r, sz := utf8.DecodeRuneInString(pat[i:])
		i += sz
		if escaped {
			escaped = false
			// Skip \p{...} and \P{...} property names
			if (r == 'p' || r == 'P') && i < len(pat) && pat[i] == '{' {
				if end := strings.IndexByte(pat[i:], '}'); end >= 0 {
					i += end + 1
				}
			}
			continue
		}
		if r == '\\' {
			escaped = true
			continue
		}
		if r == '[' && !inClass {
			inClass = true
			continue
		}
		if r == ']' && inClass {
			inClass = false
			continue
		}
		if unicode.IsUpper(r) {
			return true
		}
	}
	return false
}

// Compile constructs an optimized Matcher from Config.
func Compile(cfg Config) (*Matcher, error) {
	if len(cfg.Patterns) == 0 {
		return nil, fmt.Errorf("no patterns provided")
	}

	lineTerm := byte('\n')
	if cfg.NullData {
		lineTerm = 0
	}

	// Resolve smart case
	ignoreCase := cfg.IgnoreCase
	if cfg.SmartCase && !cfg.IgnoreCase {
		anyUpper := false
		for _, p := range cfg.Patterns {
			if hasSmartCaseUpper(p, cfg.FixedStrings) {
				anyUpper = true
				break
			}
		}
		if !anyUpper {
			ignoreCase = true
		}
	}
	cfg.IgnoreCase = ignoreCase

	m := &Matcher{
		cfg:      cfg,
		lineTerm: lineTerm,
	}

	if cfg.Replace != nil {
		m.hasReplace = true
		m.replaceStr = *cfg.Replace
		m.replaceHasExpand = strings.ContainsRune(m.replaceStr, '$')
	}

	// Fast path 1: Fixed strings (-F)
	if cfg.FixedStrings {
		if m.tryCompileFixedStrings() {
			return m, nil
		}
	}

	// Build combined regex string (handling Rust/ripgrep (?-u) flags).
	rawCombined := buildCombinedRegex(cfg)
	combined, asciiMode := preprocessRustFlags(rawCombined, cfg.NoUnicode)
	if asciiMode {
		cfg.NoUnicode = true
		m.cfg.NoUnicode = true
	}
	if !cfg.NoUnicode && !cfg.FixedStrings {
		combined = expandUnicodeWordClasses(combined)
	}

	synFlags := syntax.Perl
	if cfg.IgnoreCase {
		synFlags |= syntax.FoldCase
	}
	if cfg.MultilineDotall {
		synFlags |= syntax.DotNL
	}
	// Enable multiline mode so ^ and $ match line boundaries just like ripgrep.
	synFlags |= syntax.OneLine
	synFlags &^= syntax.OneLine // clear OneLine => multiline ^/$

	// Fast path 2: Backreferences (\1..\9) via pure-Go backtracking VM + SIMD prefilter.
	// Compile each pattern independently so `-e '(a)\1' -e '(b)\1'` preserves per-pattern group indices.
	if !cfg.FixedStrings && backref.HasBackref(combined) {
		branchPats := make([]string, len(cfg.Patterns))
		for i, rawPat := range cfg.Patterns {
			p, pASCII := preprocessRustFlags(rawPat, cfg.NoUnicode)
			if !pASCII && !cfg.NoUnicode {
				p = expandUnicodeWordClasses(p)
			}
			if cfg.WordRegexp || cfg.LineRegexp {
				p = wrapWordOrLine(p, cfg)
			}
			branchPats[i] = p
		}
		br, err := backref.CompileMultiWithFlags(branchPats, synFlags)
		if err != nil {
			return nil, fmt.Errorf("regex compile error: %w", err)
		}
		m.re = br
		m.isBackref = true
		m.synRE = br.WildcardAST()
		analysis := analyzeRegex(m.synRE)
		if analysis.isPureLiteral && len(analysis.exactLiterals) > 0 {
			if len(analysis.exactLiterals) == 1 {
				analysis.prefKind = prefilterSingle
				analysis.prefLiteral = analysis.exactLiterals[0]
				analysis.prefFoldCI = analysis.exactFoldCI
			} else {
				analysis.prefKind = prefilterMulti
				analysis.prefLiterals = analysis.exactLiterals
				analysis.prefFoldCI = analysis.exactFoldCI
			}
		}
		m.attachPrefilter(analysis, m.synRE)
		return m, nil
	}

	synRE, err := syntax.Parse(combined, synFlags)
	if err != nil {
		return nil, fmt.Errorf("regex parse error: %w", err)
	}
	m.synRE = synRE

	// Analyze AST before applying -w/-x wrappers if possible, or analyze raw pattern when !WordRegexp && !LineRegexp
	canBypassRegex := !cfg.Multiline && !m.replaceHasExpand

	if !cfg.WordRegexp && !cfg.LineRegexp {
		analysis := analyzeRegex(synRE)
		if canBypassRegex && analysis.isPureLiteral {
			if len(analysis.unicodeFoldLits) > 0 {
				if td := simdsearch.NewTeddyUnicodeFold(analysis.unicodeFoldLits); td != nil {
					m.strat = stratMultiTeddy
					m.teddy = td
					return m, nil
				}
			} else if len(analysis.exactLiterals) == 1 {
				m.strat = stratSingleLiteral
				m.memmem = simdsearch.NewMemmem(analysis.exactLiterals[0], analysis.exactFoldCI)
				return m, nil
			} else if td := simdsearch.NewTeddy(analysis.exactLiterals, analysis.exactFoldCI); td != nil {
				m.strat = stratMultiTeddy
				m.teddy = td
				return m, nil
			} else {
				m.strat = stratMultiAC
				m.ac = simdsearch.NewAhoCorasick(analysis.exactLiterals, analysis.exactFoldCI)
				return m, nil
			}
		}

		// Compile Go regexp and attach SIMD prefilter or Lazy DFA!
		re, err := compileGoRegexp(combined, cfg)
		if err != nil {
			return nil, err
		}
		m.re = re
		m.attachPrefilter(analysis, synRE)
		return m, nil
	}

	// When -w or -x is set on a regex, still analyze the inner pattern for pure literals or SIMD prefilter!
	// Pure literals (both ASCII and UTF-8!) can bypass regex entirely because checkBoundaries supports Unicode word runes!
	innerAnalysis := analyzeRegex(synRE)
	if canBypassRegex && innerAnalysis.isPureLiteral {
		if len(innerAnalysis.unicodeFoldLits) > 0 {
			if td := simdsearch.NewTeddyUnicodeFold(innerAnalysis.unicodeFoldLits); td != nil {
				m.strat = stratMultiTeddy
				m.teddy = td
				return m, nil
			}
		} else if len(innerAnalysis.exactLiterals) == 1 {
			m.strat = stratSingleLiteral
			m.memmem = simdsearch.NewMemmem(innerAnalysis.exactLiterals[0], innerAnalysis.exactFoldCI)
			return m, nil
		} else if td := simdsearch.NewTeddy(innerAnalysis.exactLiterals, innerAnalysis.exactFoldCI); td != nil {
			m.strat = stratMultiTeddy
			m.teddy = td
			return m, nil
		} else {
			m.strat = stratMultiAC
			m.ac = simdsearch.NewAhoCorasick(innerAnalysis.exactLiterals, innerAnalysis.exactFoldCI)
			return m, nil
		}
	}

	wrapped := wrapWordOrLine(combined, cfg)
	re, err := compileGoRegexp(wrapped, cfg)
	if err != nil {
		return nil, err
	}
	m.re = re
	if innerAnalysis.isPureLiteral {
		if len(innerAnalysis.exactLiterals) == 1 {
			m.prefKind = prefilterSingle
			m.prefMemmem = simdsearch.NewMemmem(innerAnalysis.exactLiterals[0], innerAnalysis.exactFoldCI)
			m.strat = stratPrefilterRegex
		} else if td := simdsearch.NewTeddy(innerAnalysis.exactLiterals, innerAnalysis.exactFoldCI); td != nil {
			m.prefKind = prefilterMulti
			m.prefTeddy = td
			m.strat = stratPrefilterRegex
		} else {
			m.strat = stratFullRegex
		}
	} else {
		m.attachPrefilter(innerAnalysis, nil)
		// For -w/-x wrapped regexes, attach the inner AST as a relaxed Lazy DFA prefilter
		// if it compiles cleanly (avoids slow stdlib regex on non-matching lines).
		if m.lazyDFA == nil && m.prefDFA == nil {
			m.attachRelaxedDFA(synRE)
			if m.strat == stratFullRegex && m.prefDFA != nil {
				m.strat = stratPrefilterDFA
			}
		}
	}
	return m, nil
}

func (m *Matcher) tryCompileFixedStrings() bool {
	if m.cfg.Multiline || m.replaceHasExpand {
		return false
	}
	// Check non-empty and ASCII (if ignoreCase)
	lits := make([][]byte, 0, len(m.cfg.Patterns))
	for _, p := range m.cfg.Patterns {
		if len(p) == 0 {
			return false
		}
		b := []byte(p)
		if m.cfg.IgnoreCase && (!isASCIIBytes(b) || (!m.cfg.NoUnicode && hasSpecialASCIIFoldByte(b))) {
			return false
		}
		if m.cfg.WordRegexp && !isASCIIBytes(b) {
			return false
		}
		// Reject fixed patterns containing lineTerm in single-line mode (never matches a line)
		lits = append(lits, b)
	}

	if len(lits) == 1 {
		m.strat = stratSingleLiteral
		m.memmem = simdsearch.NewMemmem(lits[0], m.cfg.IgnoreCase)
		return true
	}
	if td := simdsearch.NewTeddy(lits, m.cfg.IgnoreCase); td != nil {
		m.strat = stratMultiTeddy
		m.teddy = td
		return true
	}
	m.strat = stratMultiAC
	m.ac = simdsearch.NewAhoCorasick(lits, m.cfg.IgnoreCase)
	return true
}

func isCommonSingleBytePrefilter(b byte) bool {
	switch b {
	case ' ', '\t', '-', '_', '.', ',', ':', '/', '(', ')', '\'', '"', ';', '=', '0', '1', 'e', 't', 'a', 'o', 'i', 'n', 's', 'r':
		return true
	}
	return false
}

// stripWordBoundaries clones re replacing \b/\B with empty matches so the resulting
// AST matches a strict superset of L(re) and can be compiled by the byte-level Lazy DFA
// as a sound prefilter.
func stripWordBoundaries(re *syntax.Regexp) (*syntax.Regexp, bool) {
	if re == nil {
		return nil, false
	}
	switch re.Op {
	case syntax.OpWordBoundary, syntax.OpNoWordBoundary:
		return &syntax.Regexp{Op: syntax.OpEmptyMatch}, true
	}
	cp := *re
	changed := false
	if len(re.Sub) > 0 {
		subs := make([]*syntax.Regexp, 0, len(re.Sub))
		for _, s := range re.Sub {
			ns, ch := stripWordBoundaries(s)
			if ch {
				changed = true
			}
			if re.Op == syntax.OpConcat && ns.Op == syntax.OpEmptyMatch {
				continue
			}
			subs = append(subs, ns)
		}
		if re.Op == syntax.OpConcat {
			if len(subs) == 0 {
				return &syntax.Regexp{Op: syntax.OpEmptyMatch}, true
			}
			if len(subs) == 1 {
				return subs[0], changed
			}
		}
		cp.Sub = subs
	}
	return &cp, changed
}

func (m *Matcher) compileLineDFAs(synRE *syntax.Regexp) {
	if m.isBackref || synRE == nil || m.cfg.Multiline || m.cfg.CRLF {
		return
	}
	if ld, err := dfa.Compile(synRE, m.lineTerm); err == nil {
		m.lazyDFA = ld
		return
	}
	m.attachRelaxedDFA(synRE)
}

func (m *Matcher) attachRelaxedDFA(synRE *syntax.Regexp) {
	if m.isBackref || synRE == nil || m.cfg.Multiline || m.cfg.CRLF {
		return
	}
	if relaxed, changed := stripWordBoundaries(synRE); changed {
		if ld, err := dfa.Compile(relaxed.Simplify(), m.lineTerm); err == nil {
			m.prefDFA = ld
			return
		}
	}
	if ld, err := dfa.Compile(synRE, m.lineTerm); err == nil {
		m.prefDFA = ld
	}
}

func (m *Matcher) attachPrefilter(a astAnalysis, synRE *syntax.Regexp) {
	if m.cfg.Multiline {
		switch a.prefKind {
		case prefilterSingle:
			m.prefKind = prefilterSingle
			m.prefMemmem = simdsearch.NewMemmem(a.prefLiteral, a.prefFoldCI)
			m.strat = stratPrefilterRegex
			return
		case prefilterMulti:
			if td := simdsearch.NewTeddy(a.prefLiterals, a.prefFoldCI); td != nil {
				m.prefKind = prefilterMulti
				m.prefTeddy = td
				m.strat = stratPrefilterRegex
				return
			}
		}
		m.strat = stratFullRegex
		return
	}

	m.compileLineDFAs(synRE)

	switch a.prefKind {
	case prefilterSingle:
		// If the only required literal is a single common byte (like '-' in
		// \b[0-9]{4}-[0-9]{2}-[0-9]{2}\b), memchr hits millions of lines and
		// per-line verification is slower than running the Shift-accelerated
		// Lazy DFA directly over the buffer.
		if len(a.prefLiteral) == 1 && isCommonSingleBytePrefilter(a.prefLiteral[0]) {
			if m.lazyDFA != nil {
				m.strat = stratLazyDFA
				return
			}
			if m.prefDFA != nil {
				m.strat = stratPrefilterDFA
				return
			}
		}
		m.prefKind = prefilterSingle
		m.prefMemmem = simdsearch.NewMemmem(a.prefLiteral, a.prefFoldCI)
		m.strat = stratPrefilterRegex
	case prefilterMulti:
		if td := simdsearch.NewTeddy(a.prefLiterals, a.prefFoldCI); td != nil {
			m.prefKind = prefilterMulti
			m.prefTeddy = td
			m.strat = stratPrefilterRegex
		} else {
			m.tryAttachLazyDFA(synRE)
		}
	case prefilterASCIISet:
		m.prefKind = prefilterASCIISet
		m.prefSet = simdsearch.NewASCIISet(a.prefASCIISet)
		m.strat = stratPrefilterRegex
	case prefilterNonASCII:
		m.prefKind = prefilterNonASCII
		m.strat = stratPrefilterRegex
	default:
		m.tryAttachLazyDFA(synRE)
	}
}

func (m *Matcher) tryAttachLazyDFA(synRE *syntax.Regexp) {
	if m.lazyDFA != nil {
		m.strat = stratLazyDFA
		return
	}
	if m.prefDFA != nil {
		m.strat = stratPrefilterDFA
		return
	}
	if !m.isBackref && synRE != nil && !m.cfg.Multiline && !m.cfg.CRLF {
		m.compileLineDFAs(synRE)
		if m.lazyDFA != nil {
			m.strat = stratLazyDFA
			return
		}
		if m.prefDFA != nil {
			m.strat = stratPrefilterDFA
			return
		}
	}
	m.strat = stratFullRegex
}

func allASCII(lits [][]byte) bool {
	for _, b := range lits {
		if !isASCIIBytes(b) {
			return false
		}
	}
	return true
}

func buildCombinedRegex(cfg Config) string {
	var parts []string
	for _, p := range cfg.Patterns {
		if cfg.FixedStrings {
			parts = append(parts, regexp.QuoteMeta(p))
		} else {
			parts = append(parts, p)
		}
	}
	if len(parts) == 1 {
		return parts[0]
	}
	var sb strings.Builder
	for i, p := range parts {
		if i > 0 {
			sb.WriteByte('|')
		}
		sb.WriteString("(?:")
		sb.WriteString(p)
		sb.WriteByte(')')
	}
	return sb.String()
}

func wrapWordOrLine(pattern string, cfg Config) string {
	if cfg.LineRegexp {
		return "^(?:" + pattern + ")$"
	}
	if cfg.WordRegexp {
		return `\b(?:` + pattern + `)\b`
	}
	return pattern
}

func compileGoRegexp(pattern string, cfg Config) (*regexp.Regexp, error) {
	var flags strings.Builder
	flags.WriteString("(?m")
	if cfg.IgnoreCase {
		flags.WriteByte('i')
	}
	if cfg.MultilineDotall {
		flags.WriteByte('s')
	}
	flags.WriteByte(')')
	re, err := regexp.Compile(flags.String() + pattern)
	if err != nil {
		return nil, fmt.Errorf("regex compile error: %w", err)
	}
	return re, nil
}

// Config returns the resolved matcher configuration (after smart-case & flag normalization).
func (m *Matcher) Config() Config {
	return m.cfg
}

// SyntaxAST returns the normalized parsed regexp/syntax AST, or nil for pure fixed-string matchers.
func (m *Matcher) SyntaxAST() *syntax.Regexp {
	return m.synRE
}

// StrategyName returns a human-readable description of the selected SIMD/regex strategy.
func (m *Matcher) StrategyName() string {
	switch m.strat {
	case stratSingleLiteral:
		return "simd-memmem"
	case stratMultiTeddy:
		return "simd-teddy"
	case stratMultiAC:
		return "aho-corasick"
	case stratPrefilterRegex:
		eng := "regex"
		if m.isBackref {
			eng = "backref"
		} else if m.lazyDFA != nil {
			eng = "dfa"
		} else if m.prefDFA != nil {
			eng = "dfa+regex"
		}
		switch m.prefKind {
		case prefilterSingle:
			return "simd-memmem+" + eng
		case prefilterMulti:
			return "simd-teddy+" + eng
		case prefilterASCIISet:
			return "simd-asciiset+" + eng
		case prefilterNonASCII:
			return "simd-nonascii+" + eng
		}
		return "prefilter+" + eng
	case stratLazyDFA:
		return "lazy-dfa"
	case stratPrefilterDFA:
		return "lazy-dfa+regex"
	default:
		if m.isBackref {
			return "backref"
		}
		return "regex"
	}
}

// IsMultiline returns true if multiline mode (-U) is enabled.
func (m *Matcher) IsMultiline() bool {
	return m.cfg.Multiline
}

// LineTerm returns the line terminator byte ('\n' or '\x00').
func (m *Matcher) LineTerm() byte {
	return m.lineTerm
}

// findPrefilterCandidate returns the byte offset of the next candidate in buf, or -1.
func (m *Matcher) findPrefilterCandidate(buf []byte) int {
	switch m.prefKind {
	case prefilterSingle:
		return m.prefMemmem.Find(buf)
	case prefilterMulti:
		pos, _ := m.prefTeddy.Find(buf)
		return pos
	case prefilterASCIISet:
		return m.prefSet.Find(buf)
	case prefilterNonASCII:
		return simdsearch.IndexNonASCII(buf)
	default:
		return 0
	}
}

// checkBoundaries verifies -w and -x on a literal match [start:end] inside line.
func (m *Matcher) checkBoundaries(line []byte, start, end int) bool {
	if m.cfg.LineRegexp {
		effLen := len(line)
		if m.cfg.CRLF && effLen > 0 && line[effLen-1] == '\r' {
			effLen--
		}
		return start == 0 && end == effLen
	}
	if m.cfg.WordRegexp {
		if m.cfg.NoUnicode {
			if start > 0 && isWordByte(line[start-1]) {
				return false
			}
			if end < len(line) && isWordByte(line[end]) {
				return false
			}
			return true
		}
		if start > 0 {
			b := line[start-1]
			if b < 128 {
				if isWordByte(b) {
					return false
				}
			} else {
				r, _ := utf8.DecodeLastRune(line[:start])
				if isUnicodeWordRune(r) {
					return false
				}
			}
		}
		if end < len(line) {
			b := line[end]
			if b < 128 {
				if isWordByte(b) {
					return false
				}
			} else {
				r, _ := utf8.DecodeRune(line[end:])
				if isUnicodeWordRune(r) {
					return false
				}
			}
		}
	}
	return true
}

// stripCRLF strips a trailing '\r' if CRLF mode is active.
func (m *Matcher) trimLineForMatch(line []byte) []byte {
	if m.cfg.CRLF && len(line) > 0 && line[len(line)-1] == '\r' {
		return line[:len(line)-1]
	}
	return line
}

// MatchLine returns (start, end, true) for the first match in a single line (without trailing lineTerm).
func (m *Matcher) MatchLine(line []byte) (int, int, bool) {
	line = m.trimLineForMatch(line)
	switch m.strat {
	case stratSingleLiteral:
		pos := 0
		nLen := m.memmem.NeedleLen()
		for pos <= len(line) {
			idx := m.memmem.Find(line[pos:])
			if idx < 0 {
				return 0, 0, false
			}
			s := pos + idx
			e := s + nLen
			if m.checkBoundaries(line, s, e) {
				return s, e, true
			}
			pos = s + 1
		}
		return 0, 0, false

	case stratMultiTeddy:
		pos := 0
		for pos < len(line) {
			idx, ln := m.teddy.Find(line[pos:])
			if idx < 0 {
				return 0, 0, false
			}
			s := pos + idx
			e := s + ln
			if m.checkBoundaries(line, s, e) {
				return s, e, true
			}
			pos = s + 1
		}
		return 0, 0, false

	case stratMultiAC:
		pos := 0
		for pos < len(line) {
			idx, ln := m.ac.Find(line[pos:])
			if idx < 0 {
				return 0, 0, false
			}
			s := pos + idx
			e := s + ln
			if m.checkBoundaries(line, s, e) {
				return s, e, true
			}
			pos = s + 1
		}
		return 0, 0, false

	case stratPrefilterRegex:
		if m.findPrefilterCandidate(line) < 0 {
			return 0, 0, false
		}
		loc := m.re.FindIndex(line)
		if loc == nil {
			return 0, 0, false
		}
		return loc[0], loc[1], true

	default:
		loc := m.re.FindIndex(line)
		if loc == nil {
			return 0, 0, false
		}
		return loc[0], loc[1], true
	}
}

// FindAllLineMatches appends all non-overlapping [start, end] match spans in line to dst.
func (m *Matcher) FindAllLineMatches(line []byte, dst [][2]int) [][2]int {
	line = m.trimLineForMatch(line)
	dst = dst[:0]

	switch m.strat {
	case stratSingleLiteral:
		pos := 0
		nLen := m.memmem.NeedleLen()
		for pos <= len(line) {
			idx := m.memmem.Find(line[pos:])
			if idx < 0 {
				break
			}
			s := pos + idx
			e := s + nLen
			if m.checkBoundaries(line, s, e) {
				dst = append(dst, [2]int{s, e})
				pos = e
			} else {
				pos = s + 1
			}
		}
		return dst

	case stratMultiTeddy:
		pos := 0
		for pos < len(line) {
			idx, ln := m.teddy.Find(line[pos:])
			if idx < 0 {
				break
			}
			s := pos + idx
			e := s + ln
			if m.checkBoundaries(line, s, e) {
				dst = append(dst, [2]int{s, e})
				pos = e
			} else {
				pos = s + 1
			}
		}
		return dst

	case stratMultiAC:
		pos := 0
		for pos < len(line) {
			idx, ln := m.ac.Find(line[pos:])
			if idx < 0 {
				break
			}
			s := pos + idx
			e := s + ln
			if m.checkBoundaries(line, s, e) {
				dst = append(dst, [2]int{s, e})
				pos = e
			} else {
				pos = s + 1
			}
		}
		return dst

	default:
		locs := m.re.FindAllIndex(line, -1)
		for _, loc := range locs {
			dst = append(dst, [2]int{loc[0], loc[1]})
		}
		return dst
	}
}

// HasAnyMatch returns true if buf contains at least one match (ultra-fast path for -l / -q / --files-without-match).
func (m *Matcher) HasAnyMatch(buf []byte) bool {
	if m.cfg.Multiline {
		if m.strat == stratPrefilterRegex && m.findPrefilterCandidate(buf) < 0 {
			return false
		}
		return m.re.Match(buf)
	}

	// Fast path when no -w/-x and pure literal/Teddy/AC!
	if !m.cfg.WordRegexp && !m.cfg.LineRegexp {
		switch m.strat {
		case stratSingleLiteral:
			return m.memmem.Find(buf) >= 0
		case stratMultiTeddy:
			pos, _ := m.teddy.Find(buf)
			return pos >= 0
		case stratMultiAC:
			pos, _ := m.ac.Find(buf)
			return pos >= 0
		}
	}

	_, _, ok := m.FindNextMatchingLine(buf, 0)
	return ok
}

// FindNextMatchingLine scans buf starting at offset `from` (which must be a line start)
// using SIMD across line boundaries and returns (lineStart, lineEnd, true) of the next
// matching line (excluding the trailing lineTerm), or (0, 0, false) if no more matches exist.
func (m *Matcher) FindNextMatchingLine(buf []byte, from int) (lineStart, lineEnd int, ok bool) {
	n := len(buf)
	if from >= n {
		return 0, 0, false
	}
	lt := m.lineTerm

	switch m.strat {
	case stratSingleLiteral:
		pos := from
		nLen := m.memmem.NeedleLen()
		for pos < n {
			idx := m.memmem.Find(buf[pos:])
			if idx < 0 {
				return 0, 0, false
			}
			hit := pos + idx
			ls := findLineStart(buf, from, hit, lt)
			le := findLineEnd(buf, hit+nLen, lt)
			if !m.cfg.WordRegexp && !m.cfg.LineRegexp {
				// Make sure needle itself didn't cross a newline (only possible if needle had \n)
				if hit+nLen <= le {
					return ls, le, true
				}
			} else {
				if hit+nLen <= le {
					line := m.trimLineForMatch(buf[ls:le])
					if m.checkBoundaries(line, hit-ls, hit-ls+nLen) {
						return ls, le, true
					}
					// Check remaining occurrences on this same line before skipping line
					if _, _, matched := m.MatchLine(buf[ls:le]); matched {
						return ls, le, true
					}
				}
			}
			// Advance past this line
			if le < n {
				pos = le + 1
				from = pos
			} else {
				return 0, 0, false
			}
		}
		return 0, 0, false

	case stratMultiTeddy:
		pos := from
		for pos < n {
			idx, ln := m.teddy.Find(buf[pos:])
			if idx < 0 {
				return 0, 0, false
			}
			hit := pos + idx
			ls := findLineStart(buf, from, hit, lt)
			le := findLineEnd(buf, hit+ln, lt)
			if hit+ln <= le {
				if !m.cfg.WordRegexp && !m.cfg.LineRegexp {
					return ls, le, true
				}
				if _, _, matched := m.MatchLine(buf[ls:le]); matched {
					return ls, le, true
				}
			}
			if le < n {
				pos = le + 1
				from = pos
			} else {
				return 0, 0, false
			}
		}
		return 0, 0, false

	case stratMultiAC:
		pos := from
		for pos < n {
			idx, ln := m.ac.Find(buf[pos:])
			if idx < 0 {
				return 0, 0, false
			}
			hit := pos + idx
			ls := findLineStart(buf, from, hit, lt)
			le := findLineEnd(buf, hit+ln, lt)
			if hit+ln <= le {
				if !m.cfg.WordRegexp && !m.cfg.LineRegexp {
					return ls, le, true
				}
				if _, _, matched := m.MatchLine(buf[ls:le]); matched {
					return ls, le, true
				}
			}
			if le < n {
				pos = le + 1
				from = pos
			} else {
				return 0, 0, false
			}
		}
		return 0, 0, false

	case stratPrefilterRegex:
		var dfaCache *dfa.Cache
		if m.lazyDFA != nil {
			dfaCache = m.lazyDFA.GetCache()
			defer m.lazyDFA.PutCache(dfaCache)
		} else if m.prefDFA != nil {
			dfaCache = m.prefDFA.GetCache()
			defer m.prefDFA.PutCache(dfaCache)
		}
		pos := from
		for pos < n {
			idx := m.findPrefilterCandidate(buf[pos:])
			if idx < 0 {
				return 0, 0, false
			}
			hit := pos + idx
			ls := findLineStart(buf, from, hit, lt)
			le := findLineEnd(buf, hit, lt)
			line := m.trimLineForMatch(buf[ls:le])
			matched := false
			if m.lazyDFA != nil {
				if ok, fb := m.lazyDFA.MatchLineWithCache(dfaCache, line); !fb {
					matched = ok
				} else {
					matched = m.re.Match(line)
				}
			} else if m.prefDFA != nil {
				if ok, fb := m.prefDFA.MatchLineWithCache(dfaCache, line); !fb {
					if ok {
						matched = m.re.Match(line)
					}
				} else {
					matched = m.re.Match(line)
				}
			} else {
				matched = m.re.Match(line)
			}
			if matched {
				return ls, le, true
			}
			if le < n {
				pos = le + 1
				from = pos
			} else {
				return 0, 0, false
			}
		}
		return 0, 0, false

	case stratLazyDFA:
		ls, le, ok, fb := m.lazyDFA.FindNextMatchingLine(buf, from)
		if !fb {
			return ls, le, ok
		}
		// Fallback to Go regexp if DFA cache thrashed on a pathological pattern
		pos := from
		for pos < n {
			le := findLineEnd(buf, pos, lt)
			line := m.trimLineForMatch(buf[pos:le])
			if m.re.Match(line) {
				return pos, le, true
			}
			if le < n {
				pos = le + 1
			} else {
				return 0, 0, false
			}
		}
		return 0, 0, false

	case stratPrefilterDFA:
		c := m.prefDFA.GetCache()
		defer m.prefDFA.PutCache(c)
		pos := from
		for pos < n {
			ls, le, ok, fb := m.prefDFA.FindNextMatchingLineWithCache(c, buf, pos)
			if fb {
				for pos < n {
					le2 := findLineEnd(buf, pos, lt)
					line := m.trimLineForMatch(buf[pos:le2])
					if m.re.Match(line) {
						return pos, le2, true
					}
					if le2 < n {
						pos = le2 + 1
					} else {
						return 0, 0, false
					}
				}
				return 0, 0, false
			}
			if !ok {
				return 0, 0, false
			}
			line := m.trimLineForMatch(buf[ls:le])
			if m.re.Match(line) {
				return ls, le, true
			}
			if le < n {
				pos = le + 1
			} else {
				return 0, 0, false
			}
		}
		return 0, 0, false

	default:
		// Line-by-line regex scan
		pos := from
		for pos < n {
			le := findLineEnd(buf, pos, lt)
			line := m.trimLineForMatch(buf[pos:le])
			if m.re.Match(line) {
				return pos, le, true
			}
			if le < n {
				pos = le + 1
			} else {
				return 0, 0, false
			}
		}
		return 0, 0, false
	}
}

// FindAllMultiline returns all [start, end] byte spans across buf in multiline mode (-U).
func (m *Matcher) FindAllMultiline(buf []byte) [][]int {
	if m.strat == stratPrefilterRegex && m.findPrefilterCandidate(buf) < 0 {
		return nil
	}
	return m.re.FindAllIndex(buf, -1)
}

// HasReplace returns true if -r / --replace was configured.
func (m *Matcher) HasReplace() bool {
	return m.hasReplace
}

// ReplaceLine replaces all matches in line according to -r / --replace.
func (m *Matcher) ReplaceLine(line []byte) []byte {
	if !m.hasReplace {
		return line
	}
	trimmed := m.trimLineForMatch(line)
	hasCR := len(trimmed) < len(line)
	if m.re != nil {
		replaced := m.re.ReplaceAll(trimmed, []byte(m.replaceStr))
		if !hasCR {
			return replaced
		}
		out := make([]byte, len(replaced)+1)
		copy(out, replaced)
		out[len(replaced)] = '\r'
		return out
	}
	// Pure literal/Teddy/AC replacement without capture groups
	spans := m.FindAllLineMatches(trimmed, nil)
	if len(spans) == 0 {
		return line
	}
	rep := []byte(m.replaceStr)
	var out bytes.Buffer
	out.Grow(len(line))
	prev := 0
	for _, sp := range spans {
		out.Write(trimmed[prev:sp[0]])
		out.Write(rep)
		prev = sp[1]
	}
	out.Write(trimmed[prev:])
	if hasCR {
		out.WriteByte('\r')
	}
	return out.Bytes()
}

// ReplaceMatch returns the replacement bytes for a single match span inside line (for -o -r).
func (m *Matcher) ReplaceMatch(line []byte, start, end int) []byte {
	if !m.hasReplace {
		return line[start:end]
	}
	if m.re != nil {
		sub := m.re.FindSubmatchIndex(line[start:end])
		if sub != nil {
			return m.re.Expand(nil, []byte(m.replaceStr), line[start:end], sub)
		}
	}
	return []byte(m.replaceStr)
}

func findLineStart(buf []byte, minPos, hit int, lt byte) int {
	if hit <= minPos {
		return minPos
	}
	prev := simdsearch.LastIndexByte(buf[minPos:hit], lt)
	if prev < 0 {
		return minPos
	}
	return minPos + prev + 1
}

func findLineEnd(buf []byte, pos int, lt byte) int {
	if pos >= len(buf) {
		return len(buf)
	}
	next := simdsearch.IndexByte(buf[pos:], lt)
	if next < 0 {
		return len(buf)
	}
	return pos + next
}
