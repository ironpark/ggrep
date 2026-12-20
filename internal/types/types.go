package types

import (
	"fmt"
	"path/filepath"
	"sort"
	"strings"

	"github.com/ironpark/ggrep/internal/ignore"
)

// DefaultTypes contains ripgrep 16.0.0's built-in file type definitions verbatim
// from crates/ignore/src/default_types.rs (globs sorted lexicographically per type).
var DefaultTypes = map[string][]string{
	"ada":           {"*.adb", "*.ads"},
	"agda":          {"*.agda", "*.lagda"},
	"aidl":          {"*.aidl"},
	"alire":         {"alire.toml"},
	"amake":         {"*.bp", "*.mk"},
	"asciidoc":      {"*.adoc", "*.asc", "*.asciidoc"},
	"asm":           {"*.S", "*.asm", "*.s"},
	"asp":           {"*.ascx", "*.ascx.cs", "*.ascx.vb", "*.asp", "*.aspx", "*.aspx.cs", "*.aspx.vb"},
	"ats":           {"*.ats", "*.dats", "*.hats", "*.sats"},
	"avro":          {"*.avdl", "*.avpr", "*.avsc"},
	"awk":           {"*.awk"},
	"bat":           {"*.bat"},
	"batch":         {"*.bat"},
	"bazel":         {"*.BUILD", "*.bazel", "*.bazelrc", "*.bzl", "BUILD", "MODULE.bazel", "WORKSPACE", "WORKSPACE.bazel", "WORKSPACE.bzlmod"},
	"bitbake":       {"*.bb", "*.bbappend", "*.bbclass", "*.conf", "*.inc"},
	"boxlang":       {"*.bx", "*.bxm", "*.bxs"},
	"brotli":        {"*.br"},
	"buildstream":   {"*.bst"},
	"bzip2":         {"*.bz2", "*.tbz2"},
	"c":             {"*.[chH]", "*.[chH].in", "*.cats"},
	"c3":            {"*.c3", "*.c3i", "*.c3t"},
	"cabal":         {"*.cabal"},
	"candid":        {"*.did"},
	"carp":          {"*.carp"},
	"cbor":          {"*.cbor"},
	"ceylon":        {"*.ceylon"},
	"cfml":          {"*.cfc", "*.cfm"},
	"clojure":       {"*.clj", "*.cljc", "*.cljs", "*.cljx"},
	"cmake":         {"*.cmake", "CMakeLists.txt"},
	"cmd":           {"*.bat", "*.cmd"},
	"cml":           {"*.cml"},
	"coffeescript":  {"*.coffee"},
	"config":        {"*.cfg", "*.conf", "*.config", "*.ini"},
	"container":     {"*Containerfile*", "*Dockerfile*"},
	"coq":           {"*.v"},
	"cpp":           {"*.[ChH]", "*.[ChH].in", "*.[ch]pp", "*.[ch]pp.in", "*.[ch]xx", "*.[ch]xx.in", "*.cc", "*.cc.in", "*.hh", "*.hh.in", "*.inl"},
	"creole":        {"*.creole"},
	"crystal":       {"*.cr", "*.ecr", "Projectfile", "shard.yml"},
	"cs":            {"*.cs"},
	"csharp":        {"*.cs"},
	"cshtml":        {"*.cshtml"},
	"csproj":        {"*.csproj"},
	"css":           {"*.css", "*.scss"},
	"csv":           {"*.csv"},
	"cuda":          {"*.cu", "*.cuh"},
	"cython":        {"*.pxd", "*.pxi", "*.pyx"},
	"d":             {"*.d"},
	"dart":          {"*.dart"},
	"devicetree":    {"*.dts", "*.dtsi", "*.dtso"},
	"dhall":         {"*.dhall"},
	"diff":          {"*.diff", "*.patch"},
	"dita":          {"*.dita", "*.ditamap", "*.ditaval"},
	"docker":        {"*Dockerfile*"},
	"dockercompose": {"docker-compose.*.yml", "docker-compose.yml"},
	"dts":           {"*.dts", "*.dtsi"},
	"dvc":           {"*.dvc", "Dvcfile"},
	"ebuild":        {"*.ebuild", "*.eclass"},
	"edn":           {"*.edn"},
	"elisp":         {"*.el"},
	"elixir":        {"*.eex", "*.ex", "*.exs", "*.heex", "*.leex", "*.livemd"},
	"elm":           {"*.elm"},
	"erb":           {"*.erb"},
	"erlang":        {"*.erl", "*.hrl"},
	"fennel":        {"*.fnl"},
	"fidl":          {"*.fidl"},
	"fish":          {"*.fish"},
	"flatbuffers":   {"*.fbs"},
	"fortran":       {"*.F", "*.F77", "*.F90", "*.F95", "*.f", "*.f77", "*.f90", "*.f95", "*.pfo"},
	"fsharp":        {"*.fs", "*.fsi", "*.fsx"},
	"fut":           {"*.fut"},
	"gap":           {"*.g", "*.gap", "*.gd", "*.gi", "*.tst"},
	"gdscript":      {"*.gd"},
	"gleam":         {"*.gleam"},
	"gn":            {"*.gn", "*.gni"},
	"go":            {"*.go"},
	"gprbuild":      {"*.gpr"},
	"gradle":        {"*.gradle", "*.gradle.kts", "gradle-wrapper.*", "gradle.properties", "gradlew", "gradlew.bat"},
	"graphql":       {"*.graphql", "*.graphqls"},
	"groovy":        {"*.gradle", "*.groovy"},
	"gzip":          {"*.gz", "*.tgz"},
	"h":             {"*.h", "*.hh", "*.hpp"},
	"haml":          {"*.haml"},
	"hare":          {"*.ha"},
	"haskell":       {"*.c2hs", "*.cpphs", "*.hs", "*.hsc", "*.lhs"},
	"hbs":           {"*.hbs"},
	"hs":            {"*.hs", "*.lhs"},
	"html":          {"*.ejs", "*.htm", "*.html"},
	"hurl":          {"*.hurl"},
	"hy":            {"*.hy"},
	"idris":         {"*.idr", "*.lidr"},
	"janet":         {"*.janet"},
	"java":          {"*.java", "*.jsp", "*.jspx", "*.properties"},
	"jinja":         {"*.j2", "*.jinja", "*.jinja2"},
	"jl":            {"*.jl"},
	"js":            {"*.cjs", "*.js", "*.jsx", "*.mjs", "*.vue"},
	"json":          {"*.json", "*.sarif", "composer.lock"},
	"jsonl":         {"*.jsonl"},
	"julia":         {"*.jl"},
	"jupyter":       {"*.ipynb", "*.jpynb"},
	"k":             {"*.k"},
	"kconfig":       {"Kconfig", "Kconfig.*"},
	"kotlin":        {"*.kt", "*.kts"},
	"lean":          {"*.lean"},
	"less":          {"*.less"},
	"license":       {"*[.-]LICEN[CS]E*", "AGPL-*[0-9]*", "APACHE-*[0-9]*", "BSD-*[0-9]*", "CC-BY-*", "COPYING", "COPYING[.-]*", "COPYRIGHT", "COPYRIGHT[.-]*", "EULA", "EULA[.-]*", "GFDL-*[0-9]*", "GNU-*[0-9]*", "GPL-*[0-9]*", "LGPL-*[0-9]*", "LICEN[CS]E", "LICEN[CS]E[.-]*", "MIT-*[0-9]*", "MPL-*[0-9]*", "NOTICE", "NOTICE[.-]*", "OFL-*[0-9]*", "PATENTS", "PATENTS[.-]*", "UNLICEN[CS]E", "UNLICEN[CS]E[.-]*", "agpl[.-]*", "gpl[.-]*", "lgpl[.-]*", "licen[cs]e", "licen[cs]e.*"},
	"lilypond":      {"*.ily", "*.ly"},
	"lisp":          {"*.el", "*.jl", "*.lisp", "*.lsp"},
	"llvm":          {"*.ll"},
	"lock":          {"*.lock", ".terraform.lock.hcl", "gradle.lockfile", "package-lock.json", "pnpm-lock.yaml", "pylock*.toml"},
	"log":           {"*.log"},
	"lua":           {"*.lua"},
	"lz4":           {"*.lz4"},
	"lzma":          {"*.lzma"},
	"m4":            {"*.ac", "*.m4"},
	"make":          {"*.mak", "*.mk", "Makefile.*", "[Gg][Nn][Uu]makefile", "[Gg][Nn][Uu]makefile.am", "[Gg][Nn][Uu]makefile.in", "[Mm]akefile", "[Mm]akefile.am", "[Mm]akefile.in"},
	"mako":          {"*.mako", "*.mao"},
	"man":           {"*.[0-9][cEFMmpSx]", "*.[0-9lnpx]"},
	"markdown":      {"*.markdown", "*.md", "*.mdown", "*.mdwn", "*.mdx", "*.mkd", "*.mkdn"},
	"matlab":        {"*.m"},
	"md":            {"*.markdown", "*.md", "*.mdown", "*.mdwn", "*.mdx", "*.mkd", "*.mkdn"},
	"meson":         {"meson.build", "meson.options", "meson_options.txt"},
	"minified":      {"*.min.css", "*.min.html", "*.min.js"},
	"mint":          {"*.mint"},
	"mk":            {"mkfile"},
	"ml":            {"*.ml"},
	"mojo":          {"*.mojo"},
	"motoko":        {"*.mo"},
	"msbuild":       {"*.csproj", "*.fsproj", "*.proj", "*.props", "*.sln", "*.slnf", "*.slnx", "*.targets", "*.vcxproj"},
	"nim":           {"*.nim", "*.nimble", "*.nimf", "*.nims"},
	"ninja":         {"*.ninja"},
	"nix":           {"*.nix"},
	"objc":          {"*.h", "*.m"},
	"objcpp":        {"*.h", "*.mm"},
	"ocaml":         {"*.ml", "*.mli", "*.mll", "*.mly"},
	"org":           {"*.org", "*.org_archive"},
	"pants":         {"BUILD"},
	"pascal":        {"*.dpr", "*.inc", "*.lpr", "*.pas", "*.pp"},
	"pdf":           {"*.pdf"},
	"perl":          {"*.PL", "*.perl", "*.pl", "*.plh", "*.plx", "*.pm", "*.t"},
	"php":           {"*.php", "*.php3", "*.php4", "*.php5", "*.php7", "*.php8", "*.pht", "*.phtml"},
	"pkgbuild":      {"PKGBUILD"},
	"po":            {"*.po"},
	"pod":           {"*.pod"},
	"postscript":    {"*.eps", "*.ps"},
	"powershell":    {"*.cdxml", "*.ps1", "*.ps1xml", "*.psc1", "*.psd1", "*.psm1", "*.psr", "*.psrc", "*.pssc", "*.psxml"},
	"prolog":        {"*.P", "*.pl", "*.pro", "*.prolog"},
	"proto":         {"*.proto"},
	"protobuf":      {"*.proto"},
	"ps":            {"*.cdxml", "*.ps1", "*.ps1xml", "*.psc1", "*.psd1", "*.psm1", "*.psr", "*.psrc", "*.pssc", "*.psxml"},
	"puppet":        {"*.epp", "*.erb", "*.pp", "*.rb"},
	"purs":          {"*.purs"},
	"pwsh":          {"*.cdxml", "*.ps1", "*.ps1xml", "*.psc1", "*.psd1", "*.psm1", "*.psr", "*.psrc", "*.pssc", "*.psxml"},
	"py":            {"*.py", "*.pyi"},
	"python":        {"*.py", "*.pyi"},
	"qmake":         {"*.prf", "*.pri", "*.pro"},
	"qml":           {"*.qml"},
	"qrc":           {"*.qrc"},
	"qui":           {"*.ui"},
	"r":             {"*.R", "*.Rmd", "*.Rnw", "*.r", "*.rmd", "*.rnw"},
	"racket":        {"*.rkt"},
	"raku":          {"*.p6", "*.pl6", "*.pm6", "*.raku", "*.rakudoc", "*.rakumod", "*.rakutest"},
	"rdoc":          {"*.rdoc"},
	"readme":        {"*README", "README*"},
	"reasonml":      {"*.re", "*.rei"},
	"red":           {"*.r", "*.red", "*.reds"},
	"rego":          {"*.rego"},
	"rescript":      {"*.res", "*.resi"},
	"robot":         {"*.robot"},
	"rocq":          {"*.v"},
	"rst":           {"*.rst"},
	"ruby":          {"*.gemspec", "*.rake", "*.rb", "*.rbw", ".irbrc", "Gemfile", "Rakefile", "config.ru"},
	"rust":          {"*.rs"},
	"sass":          {"*.sass", "*.scss"},
	"scala":         {"*.sbt", "*.scala"},
	"scdoc":         {"*.scd", "*.scdoc"},
	"scheme":        {"*.sc", "*.scm", "*.sld", "*.ss"},
	"seed7":         {"*.s7i", "*.sd7"},
	"sh":            {"*.bash", "*.bashrc", "*.csh", "*.cshrc", "*.env", "*.ksh", "*.kshrc", "*.sh", "*.tcsh", "*.zsh", ".bash_login", ".bash_logout", ".bash_profile", ".bashrc", ".cshrc", ".env", ".kshrc", ".login", ".logout", ".profile", ".tcshrc", ".zlogin", ".zlogout", ".zprofile", ".zshenv", ".zshrc", "bash_login", "bash_logout", "bash_profile", "bashrc", "profile", "zlogin", "zlogout", "zprofile", "zshenv", "zshrc"},
	"slim":          {"*.skim", "*.slim", "*.slime"},
	"smarty":        {"*.tpl"},
	"sml":           {"*.sig", "*.sml"},
	"solidity":      {"*.sol"},
	"soy":           {"*.soy"},
	"spark":         {"*.spark"},
	"spec":          {"*.spec"},
	"sql":           {"*.psql", "*.sql"},
	"ssa":           {"*.ssa"},
	"stylus":        {"*.styl"},
	"sv":            {"*.h", "*.sv", "*.svh", "*.v", "*.vg"},
	"svelte":        {"*.svelte", "*.svelte.ts"},
	"svg":           {"*.svg"},
	"swift":         {"*.swift"},
	"swig":          {"*.def", "*.i"},
	"systemd":       {"*.automount", "*.conf", "*.device", "*.link", "*.mount", "*.path", "*.scope", "*.service", "*.slice", "*.socket", "*.swap", "*.target", "*.timer"},
	"taskpaper":     {"*.taskpaper"},
	"tcl":           {"*.tcl"},
	"tex":           {"*.bib", "*.cls", "*.dtx", "*.ins", "*.ltx", "*.sty", "*.tex"},
	"texinfo":       {"*.texi"},
	"textile":       {"*.textile"},
	"tf":            {"*.terraform.lock.hcl", "*.terraformrc", "*.tf", "*.tf.json", "*.tfrc", "*.tfvars", "*.tfvars.json", "terraform.rc"},
	"thrift":        {"*.thrift"},
	"toit":          {"*.toit"},
	"toml":          {"*.toml", "Cargo.lock"},
	"ts":            {"*.cts", "*.mts", "*.ts", "*.tsx"},
	"twig":          {"*.twig"},
	"txt":           {"*.txt"},
	"typescript":    {"*.cts", "*.mts", "*.ts", "*.tsx"},
	"typoscript":    {"*.ts", "*.typoscript"},
	"typst":         {"*.typ"},
	"usd":           {"*.usd", "*.usda", "*.usdc"},
	"v":             {"*.v", "*.vsh"},
	"vala":          {"*.vala"},
	"vb":            {"*.vb"},
	"vcl":           {"*.vcl"},
	"verilog":       {"*.sv", "*.svh", "*.v", "*.vh"},
	"vhdl":          {"*.vhd", "*.vhdl"},
	"vim":           {"*.vim", ".gvimrc", ".vimrc", "_gvimrc", "_vimrc", "gvimrc", "vimrc"},
	"vimscript":     {"*.vim", ".gvimrc", ".vimrc", "_gvimrc", "_vimrc", "gvimrc", "vimrc"},
	"vue":           {"*.vue"},
	"webidl":        {"*.idl", "*.webidl", "*.widl"},
	"wgsl":          {"*.wgsl"},
	"wiki":          {"*.mediawiki", "*.wiki"},
	"xml":           {"*.dtd", "*.rng", "*.sch", "*.xhtml", "*.xjb", "*.xml", "*.xml.dist", "*.xsd", "*.xsl", "*.xslt"},
	"xz":            {"*.txz", "*.xz"},
	"yacc":          {"*.y"},
	"yaml":          {"*.yaml", "*.yml"},
	"yang":          {"*.yang"},
	"z":             {"*.Z"},
	"zig":           {"*.zig"},
	"zsh":           {"*.zsh", ".zlogin", ".zlogout", ".zprofile", ".zshenv", ".zshrc", "zlogin", "zlogout", "zprofile", "zshenv", "zshrc"},
	"zstd":          {"*.zst", "*.zstd"},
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
	if after, ok0 := strings.CutPrefix(glob, "include:"); ok0 {
		included := strings.SplitSeq(after, ",")
		for inc := range included {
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
