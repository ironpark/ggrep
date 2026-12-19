package types

import (
	"fmt"
	"path/filepath"
	"sort"
	"strings"

	"github.com/ironpark/ggrep/internal/ignore"
)

// DefaultTypes contains ripgrep's standard built-in file type definitions.
var DefaultTypes = map[string][]string{
	"asm":        {"*.S", "*.asm", "*.s"},
	"awk":        {"*.awk"},
	"c":          {"*.[ch]", "*.[ch].in", "*.cats"},
	"clojure":    {"*.clj", "*.cljc", "*.cljs", "*.cljx"},
	"cmake":      {"*.cmake", "CMakeLists.txt"},
	"cpp":        {"*.C", "*.H", "*.cc", "*.cpp", "*.cxx", "*.hh", "*.hpp", "*.hxx", "*.ino", "*.ipp"},
	"cs":         {"*.cs", "*.csx"},
	"csharp":     {"*.cs", "*.csx"},
	"css":        {"*.css"},
	"csv":        {"*.csv"},
	"dart":       {"*.dart"},
	"docker":     {"*.dockerfile", "Dockerfile", "Dockerfile.*", "dockerfile", "dockerfile.*"},
	"elisp":      {"*.el"},
	"elixir":     {"*.ex", "*.exs"},
	"erlang":     {"*.erl", "*.hrl"},
	"go":         {"*.go"},
	"graphql":    {"*.gql", "*.graphql"},
	"groovy":     {"*.gradle", "*.groovy"},
	"h":          {"*.h", "*.hh", "*.hpp", "*.hxx"},
	"haskell":    {"*.hs", "*.lhs"},
	"html":       {"*.htm", "*.html"},
	"java":       {"*.java", "*.jsp"},
	"js":         {"*.cjs", "*.js", "*.jsx", "*.mjs"},
	"json":       {"*.json", "*.jsonl", "*.ndjson"},
	"julia":      {"*.jl"},
	"kotlin":     {"*.kt", "*.kts"},
	"less":       {"*.less"},
	"lisp":       {"*.cl", "*.el", "*.lisp", "*.lsp", "*.scm"},
	"log":        {"*.log"},
	"lua":        {"*.lua"},
	"make":       {"*.mak", "*.mk", "GNUmakefile", "Makefile", "makefile"},
	"markdown":   {"*.markdown", "*.md", "*.mdown", "*.mdwn", "*.mdx", "*.mkd", "*.mkdn"},
	"md":         {"*.markdown", "*.md", "*.mdown", "*.mdwn", "*.mdx", "*.mkd", "*.mkdn"},
	"nim":        {"*.nim", "*.nims"},
	"nix":        {"*.nix"},
	"objc":       {"*.h", "*.m"},
	"objcpp":     {"*.h", "*.mm"},
	"ocaml":      {"*.ml", "*.mli"},
	"perl":       {"*.pl", "*.pm", "*.t"},
	"php":        {"*.php", "*.phtml"},
	"protobuf":   {"*.proto"},
	"py":         {"*.py", "*.pyi", "*.pyw"},
	"python":     {"*.py", "*.pyi", "*.pyw"},
	"r":          {"*.R", "*.Rmd", "*.r"},
	"rb":         {"*.rb", "*.rake", "Gemfile", "Rakefile"},
	"ruby":       {"*.rb", "*.rake", "Gemfile", "Rakefile"},
	"rust":       {"*.rs"},
	"sass":       {"*.sass", "*.scss"},
	"scala":      {"*.sbt", "*.scala"},
	"sh":         {"*.bash", "*.sh", "*.zsh", ".bashrc", ".zshrc"},
	"sql":        {"*.sql"},
	"svelte":     {"*.svelte"},
	"svg":        {"*.svg"},
	"swift":      {"*.swift"},
	"tex":        {"*.cls", "*.sty", "*.tex"},
	"tf":         {"*.tf", "*.tfvars"},
	"toml":       {"*.toml"},
	"ts":         {"*.cts", "*.mts", "*.ts", "*.tsx"},
	"txt":        {"*.txt"},
	"vim":        {"*.vim", ".vimrc", "vimrc"},
	"vue":        {"*.vue"},
	"xml":        {"*.xml", "*.xsd", "*.xsl"},
	"yaml":       {"*.yaml", "*.yml"},
	"zig":        {"*.zig"},
}

// Matcher filters filenames according to -t / -T / --type-add / --type-clear.
type Matcher struct {
	defs        map[string][]string
	includeExt  map[string]struct{}
	includeGlob []string
	excludeExt  map[string]struct{}
	excludeGlob []string
	hasInclude  bool
	hasExclude  bool
}

// NewRegistry creates a mutable copy of the built-in file types table.
func NewRegistry() map[string][]string {
	m := make(map[string][]string, len(DefaultTypes))
	for k, v := range DefaultTypes {
		cp := make([]string, len(v))
		copy(cp, v)
		m[k] = cp
	}
	return m
}

// ApplyTypeAdd parses a ripgrep `--type-add NAME:GLOB` spec into defs.
func ApplyTypeAdd(defs map[string][]string, spec string) error {
	name, glob, ok := strings.Cut(spec, ":")
	if !ok || name == "" || glob == "" {
		return fmt.Errorf("invalid --type-add specification %q (expected NAME:GLOB)", spec)
	}
	if strings.HasPrefix(glob, "include:") {
		included := strings.Split(strings.TrimPrefix(glob, "include:"), ",")
		for _, inc := range included {
			defs[name] = append(defs[name], defs[strings.TrimSpace(inc)]...)
		}
		return nil
	}
	defs[name] = append(defs[name], glob)
	return nil
}

// Build constructs a fast file type Matcher. Returns nil if no -t or -T filters are active.
func Build(defs map[string][]string, includeTypes, excludeTypes []string) (*Matcher, error) {
	if len(includeTypes) == 0 && len(excludeTypes) == 0 {
		return nil, nil
	}
	m := &Matcher{
		defs:       defs,
		includeExt: make(map[string]struct{}),
		excludeExt: make(map[string]struct{}),
	}

	addGlobs := func(typeName string, extMap map[string]struct{}, globs *[]string) error {
		patterns, ok := defs[typeName]
		if !ok {
			return fmt.Errorf("unrecognized file type: %s", typeName)
		}
		for _, p := range patterns {
			if strings.HasPrefix(p, "*.") && !strings.ContainsAny(p[2:], "*?[\\/.") {
				extMap[p[1:]] = struct{}{} // stores ".go", ".rs", etc.
			} else {
				*globs = append(*globs, p)
			}
		}
		return nil
	}

	for _, t := range includeTypes {
		if err := addGlobs(t, m.includeExt, &m.includeGlob); err != nil {
			return nil, err
		}
		m.hasInclude = true
	}
	for _, t := range excludeTypes {
		if err := addGlobs(t, m.excludeExt, &m.excludeGlob); err != nil {
			return nil, err
		}
		m.hasExclude = true
	}
	return m, nil
}

// Match returns true if the given filename passes the type filters.
func (m *Matcher) Match(baseName string) bool {
	if m == nil {
		return true
	}
	ext := filepath.Ext(baseName)
	if m.hasExclude {
		if ext != "" {
			if _, ok := m.excludeExt[ext]; ok {
				return false
			}
		}
		for _, g := range m.excludeGlob {
			if ignore.GlobMatch(g, baseName, false) {
				return false
			}
		}
	}
	if m.hasInclude {
		if ext != "" {
			if _, ok := m.includeExt[ext]; ok {
				return true
			}
		}
		for _, g := range m.includeGlob {
			if ignore.GlobMatch(g, baseName, false) {
				return true
			}
		}
		return false
	}
	return true
}

// FormatTypeList returns ripgrep-formatted `--type-list` output.
func FormatTypeList(defs map[string][]string) string {
	names := make([]string, 0, len(defs))
	for k := range defs {
		names = append(names, k)
	}
	sort.Strings(names)
	var sb strings.Builder
	for _, name := range names {
		sb.WriteString(name)
		sb.WriteString(": ")
		sb.WriteString(strings.Join(defs[name], ", "))
		sb.WriteByte('\n')
	}
	return sb.String()
}
