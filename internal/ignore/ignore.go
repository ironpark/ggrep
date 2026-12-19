package ignore

import (
	"bufio"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// GlobMatch matches str against a gitignore/ripgrep glob pattern supporting
// *, ?, [...], \x escaping, and ** (globstar matching zero or more path segments).
func GlobMatch(pattern, str string, caseInsensitive bool) bool {
	if caseInsensitive {
		pattern = strings.ToLower(pattern)
		str = strings.ToLower(str)
	}
	return globMatchSegments(pattern, str)
}

func globMatchSegments(pat, s string) bool {
	// Fast path: no ** in pattern
	if !strings.Contains(pat, "**") {
		return matchSingleSegment(pat, s, false)
	}
	pParts := strings.Split(pat, "/")
	sParts := strings.Split(s, "/")
	return matchPathParts(pParts, sParts)
}

func matchPathParts(pParts, sParts []string) bool {
	pi, si := 0, 0
	starPI, starSI := -1, -1
	for si < len(sParts) {
		if pi < len(pParts) && pParts[pi] == "**" {
			starPI = pi
			starSI = si
			pi++
			continue
		}
		if pi < len(pParts) && matchSingleSegment(pParts[pi], sParts[si], true) {
			pi++
			si++
			continue
		}
		if starPI >= 0 {
			starSI++
			si = starSI
			pi = starPI + 1
			continue
		}
		return false
	}
	for pi < len(pParts) && pParts[pi] == "**" {
		pi++
	}
	return pi == len(pParts)
}

// matchSingleSegment matches a pattern without "**" against s.
// If stopAtSlash is false, '*' does not match '/'.
func matchSingleSegment(pat, s string, allowSlash bool) bool {
	pi, si := 0, 0
	starPI, starSI := -1, -1

	for si < len(s) {
		if pi < len(pat) {
			switch pat[pi] {
			case '*':
				starPI = pi
				starSI = si
				pi++
				continue
			case '?':
				if allowSlash || s[si] != '/' {
					pi++
					si++
					continue
				}
			case '\\':
				if pi+1 < len(pat) && pat[pi+1] == s[si] {
					pi += 2
					si++
					continue
				}
			case '[':
				if matched, nextPI := matchCharClass(pat[pi:], s[si]); matched {
					pi += nextPI
					si++
					continue
				}
			default:
				if pat[pi] == s[si] {
					pi++
					si++
					continue
				}
			}
		}

		if starPI >= 0 {
			if !allowSlash && s[starSI] == '/' {
				return false
			}
			starSI++
			si = starSI
			pi = starPI + 1
			continue
		}
		return false
	}

	for pi < len(pat) && pat[pi] == '*' {
		pi++
	}
	return pi == len(pat)
}

func matchCharClass(pat string, c byte) (bool, int) {
	// pat[0] == '['
	i := 1
	if i >= len(pat) {
		return false, 0
	}
	neg := false
	if pat[i] == '!' || pat[i] == '^' {
		neg = true
		i++
	}
	matched := false
	first := true
	for i < len(pat) {
		if pat[i] == ']' && !first {
			if neg {
				return !matched, i + 1
			}
			return matched, i + 1
		}
		first = false
		lo := pat[i]
		if lo == '\\' && i+1 < len(pat) {
			i++
			lo = pat[i]
		}
		if i+2 < len(pat) && pat[i+1] == '-' && pat[i+2] != ']' {
			hi := pat[i+2]
			i += 3
			if c >= lo && c <= hi {
				matched = true
			}
		} else {
			i++
			if c == lo {
				matched = true
			}
		}
	}
	return false, 0
}

type ruleKind int

const (
	ruleGlob ruleKind = iota
	ruleExactBase
	ruleSuffixBase // e.g. *.o, *.log
	rulePrefixBase // e.g. temp*
)

// Rule represents a single parsed gitignore or CLI glob rule.
type Rule struct {
	Pattern         string
	Negated         bool
	DirOnly         bool
	Anchored        bool
	CaseInsensitive bool
	kind            ruleKind
	literal         string // lowercased if CaseInsensitive
}

// ParseRule parses a single gitignore-style line. Returns (rule, false) for blank lines or comments.
func ParseRule(line string, caseInsensitive bool) (Rule, bool) {
	// Strip trailing unescaped spaces (gitignore spec)
	line = strings.TrimRight(line, "\r")
	if len(line) == 0 || line[0] == '#' {
		return Rule{}, false
	}

	// Trim trailing spaces unless escaped with backslash
	for len(line) > 0 && line[len(line)-1] == ' ' {
		if len(line) >= 2 && line[len(line)-2] == '\\' {
			line = line[:len(line)-2] + " "
			break
		}
		line = line[:len(line)-1]
	}
	if len(line) == 0 {
		return Rule{}, false
	}

	r := Rule{CaseInsensitive: caseInsensitive}
	if line[0] == '!' {
		r.Negated = true
		line = line[1:]
		if len(line) == 0 {
			return Rule{}, false
		}
	} else if len(line) >= 2 && line[0] == '\\' && (line[1] == '#' || line[1] == '!') {
		line = line[1:]
	}

	if strings.HasSuffix(line, "/") {
		r.DirOnly = true
		line = strings.TrimSuffix(line, "/")
		if len(line) == 0 {
			return Rule{}, false
		}
	}

	if strings.HasPrefix(line, "/") {
		r.Anchored = true
		line = strings.TrimPrefix(line, "/")
	} else if strings.ContainsRune(line, '/') {
		r.Anchored = true
	}

	r.Pattern = line
	classifyRule(&r)
	return r, true
}

func hasGlobMeta(s string) bool {
	return strings.ContainsAny(s, "*?[\\")
}

func classifyRule(r *Rule) {
	if r.Anchored {
		r.kind = ruleGlob
		return
	}
	p := r.Pattern
	if r.CaseInsensitive {
		p = strings.ToLower(p)
	}
	if !hasGlobMeta(p) {
		r.kind = ruleExactBase
		r.literal = p
		return
	}
	if strings.HasPrefix(p, "*") && !hasGlobMeta(p[1:]) {
		r.kind = ruleSuffixBase
		r.literal = p[1:]
		return
	}
	if strings.HasSuffix(p, "*") && !hasGlobMeta(p[:len(p)-1]) {
		r.kind = rulePrefixBase
		r.literal = p[:len(p)-1]
		return
	}
	r.kind = ruleGlob
}

// Match tests whether this rule matches a path relative to the rule's base directory.
func (r *Rule) Match(relPath, baseName string, isDir bool) bool {
	if r.DirOnly && !isDir {
		return false
	}
	switch r.kind {
	case ruleExactBase:
		if r.CaseInsensitive {
			return strings.EqualFold(baseName, r.literal)
		}
		return baseName == r.literal
	case ruleSuffixBase:
		if len(baseName) < len(r.literal) {
			return false
		}
		if r.CaseInsensitive {
			return strings.EqualFold(baseName[len(baseName)-len(r.literal):], r.literal)
		}
		return strings.HasSuffix(baseName, r.literal)
	case rulePrefixBase:
		if len(baseName) < len(r.literal) {
			return false
		}
		if r.CaseInsensitive {
			return strings.EqualFold(baseName[:len(r.literal)], r.literal)
		}
		return strings.HasPrefix(baseName, r.literal)
	}

	if r.Anchored {
		return GlobMatch(r.Pattern, relPath, r.CaseInsensitive)
	}
	return GlobMatch(r.Pattern, baseName, r.CaseInsensitive)
}

// Scope represents an immutable hierarchical set of ignore rules rooted at BaseDir.
// Child directories create a new Scope pointing to Parent, allowing lock-free concurrent traversal.
type Scope struct {
	Parent  *Scope
	BaseDir string
	Rules   []Rule
}

// MatchResult describes the decision of an ignore evaluation.
type MatchResult int

const (
	NoMatch MatchResult = iota
	Ignored
	Whitelisted
)

// Match evaluates all rules from innermost scope outward (innermost wins, later rule in same file wins).
func (s *Scope) Match(fullPath, baseName string, isDir bool) MatchResult {
	for cur := s; cur != nil; cur = cur.Parent {
		if len(cur.Rules) == 0 {
			continue
		}
		rel := computeRel(cur.BaseDir, fullPath)
		// Last matching rule in the file takes precedence!
		for i := len(cur.Rules) - 1; i >= 0; i-- {
			if cur.Rules[i].Match(rel, baseName, isDir) {
				if cur.Rules[i].Negated {
					return Whitelisted
				}
				return Ignored
			}
		}
	}
	return NoMatch
}

func computeRel(baseDir, fullPath string) string {
	if baseDir == "" || baseDir == "." {
		return strings.TrimPrefix(fullPath, "./")
	}
	if strings.HasPrefix(fullPath, baseDir) {
		rest := fullPath[len(baseDir):]
		if len(rest) == 0 {
			return ""
		}
		if rest[0] == '/' || rest[0] == filepath.Separator {
			return rest[1:]
		}
	}
	rel, err := filepath.Rel(baseDir, fullPath)
	if err != nil {
		return fullPath
	}
	if filepath.Separator != '/' {
		rel = filepath.ToSlash(rel)
	}
	return rel
}

// ParseReader loads all gitignore-style rules from r.
func ParseReader(r io.Reader, caseInsensitive bool) ([]Rule, error) {
	var rules []Rule
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		if rule, ok := ParseRule(sc.Text(), caseInsensitive); ok {
			rules = append(rules, rule)
		}
	}
	return rules, sc.Err()
}

// ParseFile loads all rules from an ignore file on disk (such as .gitignore, .ignore, .rgignore).
func ParseFile(path string, caseInsensitive bool) ([]Rule, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return ParseReader(f, caseInsensitive)
}

// ParseFSFile loads all rules from an ignore file inside an io/fs.FS.
func ParseFSFile(fsys fs.FS, name string, caseInsensitive bool) ([]Rule, error) {
	f, err := fsys.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return ParseReader(f, caseInsensitive)
}

// CLIGlobFilter evaluates ripgrep's -g / --glob / --iglob / -G / --glob-not overrides.
type CLIGlobFilter struct {
	rules       []Rule
	hasPositive bool
}

// NewCLIGlobFilter builds a filter from CLI glob specifications.
// Positive globs act as whitelists (if any positive glob exists, only matching files are included);
// negative globs (!pattern) exclude matching files and directories.
func NewCLIGlobFilter(globs []string, iglobs []string, globNots []string, allCaseInsensitive bool) *CLIGlobFilter {
	if len(globs) == 0 && len(iglobs) == 0 && len(globNots) == 0 {
		return nil
	}
	f := &CLIGlobFilter{}
	add := func(raw string, ci bool, forceNeg bool) {
		if forceNeg && !strings.HasPrefix(raw, "!") {
			raw = "!" + raw
		}
		if r, ok := ParseRule(raw, ci); ok {
			if !r.Negated {
				f.hasPositive = true
			}
			f.rules = append(f.rules, r)
		}
	}
	for _, g := range globs {
		add(g, allCaseInsensitive, false)
	}
	for _, g := range iglobs {
		add(g, true, false)
	}
	for _, g := range globNots {
		add(g, allCaseInsensitive, true)
	}
	if len(f.rules) == 0 {
		return nil
	}
	return f
}

// Match returns Ignored if excluded, Whitelisted if explicitly included, or NoMatch.
// For directories when only positive file globs exist (like `-g '*.go'`), returns NoMatch
// so traversal still descends into directories unless explicitly excluded by `!dir`!
func (f *CLIGlobFilter) Match(relPath, baseName string, isDir bool) MatchResult {
	if f == nil {
		return NoMatch
	}
	// Evaluate last matching rule first (ripgrep override precedence).
	for i := len(f.rules) - 1; i >= 0; i-- {
		r := &f.rules[i]
		if r.Match(relPath, baseName, isDir) {
			if r.Negated {
				return Ignored
			}
			return Whitelisted
		}
	}
	if f.hasPositive && !isDir {
		return Ignored
	}
	return NoMatch
}

// LoadGlobalGitignore attempts to load the user's global gitignore file.
func LoadGlobalGitignore(caseInsensitive bool) []Rule {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil
	}
	// Check ~/.gitconfig for excludesfile first, then XDG default ~/.config/git/ignore
	candidates := []string{}
	if xdg := os.Getenv("XDG_CONFIG_HOME"); xdg != "" {
		candidates = append(candidates, filepath.Join(xdg, "git", "ignore"))
	} else {
		candidates = append(candidates, filepath.Join(home, ".config", "git", "ignore"))
	}
	if cfgPath := findGitConfigExcludesFile(filepath.Join(home, ".gitconfig"), home); cfgPath != "" {
		candidates = append([]string{cfgPath}, candidates...)
	}
	for _, p := range candidates {
		if rules, err := ParseFile(p, caseInsensitive); err == nil && len(rules) > 0 {
			return rules
		}
	}
	return nil
}

func findGitConfigExcludesFile(gitconfigPath, home string) string {
	f, err := os.Open(gitconfigPath)
	if err != nil {
		return ""
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	inCore := false
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if strings.HasPrefix(line, "[") {
			inCore = strings.EqualFold(line, "[core]")
			continue
		}
		if inCore {
			if k, v, ok := strings.Cut(line, "="); ok {
				if strings.EqualFold(strings.TrimSpace(k), "excludesfile") {
					val := strings.TrimSpace(v)
					val = strings.Trim(val, `"'`)
					if strings.HasPrefix(val, "~/") {
						val = filepath.Join(home, val[2:])
					}
					return val
				}
			}
		}
	}
	return ""
}
