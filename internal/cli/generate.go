package cli

import (
	"fmt"
	"io"
	"strings"
)

var completionLongFlags = []string{
	"--after-context", "--auto-hybrid-regex", "--before-context", "--binary",
	"--block-buffered", "--byte-offset", "--cache", "--cache-clear", "--cache-dir",
	"--cache-rebuild", "--case-sensitive", "--color", "--colors",
	"--column", "--context", "--context-separator", "--count", "--count-matches",
	"--crlf", "--debug", "--dfa-size-limit", "--egrep", "--encoding", "--engine", "--fd",
	"--fgrep", "--field-context-separator", "--field-match-separator", "--file", "--files",
	"--files-with-matches", "--files-without-match", "--find", "--fixed-strings", "--follow",
	"--force-link", "--force-rg", "--generate", "--glob", "--glob-case-insensitive", "--glob-not", "--grep", "--heading",
	"--help", "--hidden", "--hostname-bin", "--hyperlink-format", "--iglob",
	"--ignore", "--ignore-case", "--ignore-file", "--ignore-file-case-insensitive",
	"--in", "--in0", "--include-zero", "--invert-match", "--json", "--line-buffered",
	"--line-number", "--line-regexp", "--link", "--link-all", "--link-dir", "--link-fd",
	"--link-find", "--link-grep", "--link-rg", "--link-status", "--max-bytes", "--max-columns",
	"--max-columns-preview", "--max-count", "--max-depth", "--max-filesize",
	"--mmap", "--multiline", "--multiline-dotall", "--no-auto-hybrid-regex",
	"--no-binary", "--no-block-buffered", "--no-byte-offset", "--no-cache", "--no-column",
	"--no-config", "--no-context-separator", "--no-crlf", "--no-encoding",
	"--no-filename", "--no-fixed-strings", "--no-follow", "--no-glob-case-insensitive",
	"--no-heading", "--no-hidden", "--no-ignore", "--no-ignore-case",
	"--no-ignore-dot", "--no-ignore-exclude", "--no-ignore-file-case-insensitive",
	"--no-ignore-files", "--no-ignore-global", "--no-ignore-messages",
	"--no-ignore-parent", "--no-ignore-vcs", "--no-include-zero", "--no-invert-match",
	"--no-json", "--no-line-buffered", "--no-line-number", "--no-line-regexp",
	"--no-max-columns-preview", "--no-messages", "--no-mmap", "--no-multiline",
	"--no-multiline-dotall", "--no-null-data", "--no-one-file-system", "--no-pcre2",
	"--no-pcre2-unicode", "--no-pre", "--no-require-git", "--no-search-zip",
	"--no-smart-case", "--no-sort-files", "--no-stats", "--no-text", "--no-trim",
	"--no-unicode", "--no-word-regexp", "--null", "--null-data", "--one-file-system",
	"--only-matching", "--passthru", "--path-separator", "--pcre2", "--pcre2-unicode",
	"--pcre2-version", "--pre", "--pre-glob", "--pretty", "--quiet", "--regex-size-limit",
	"--regexp", "--replace", "--rg", "--search-zip", "--set-mode", "--smart-case", "--sort", "--sort-files",
	"--sortr", "--stats", "--stop-on-nonmatch", "--text", "--threads", "--trace",
	"--trim", "--trust-index", "--type", "--type-add", "--type-clear", "--type-list", "--type-not",
	"--unicode", "--unlink", "--unlink-all", "--unlink-fd", "--unlink-find", "--unlink-grep",
	"--unlink-rg", "--unrestricted", "--version", "--vimgrep", "--with-filename",
	"--word-regexp",
}

func generateOutput(kind string, w io.Writer) error {
	switch kind {
	case "man":
		_, err := fmt.Fprintf(w, manPageTemplate, resolvedVersion())
		return err
	case "complete-bash":
		_, err := fmt.Fprintf(w, bashCompletionTemplate, strings.Join(completionLongFlags, " "))
		return err
	case "complete-zsh":
		var lines strings.Builder
		for _, f := range completionLongFlags {
			fmt.Fprintf(&lines, "    '%s'\n", f)
		}
		_, err := fmt.Fprintf(w, zshCompletionTemplate, lines.String())
		return err
	case "complete-fish":
		var lines strings.Builder
		for _, f := range completionLongFlags {
			name := strings.TrimPrefix(f, "--")
			fmt.Fprintf(&lines, "complete -c gg -l %s\n", name)
		}
		_, err := io.WriteString(w, lines.String())
		return err
	case "complete-powershell":
		var quoted []string
		for _, f := range completionLongFlags {
			quoted = append(quoted, "'"+f+"'")
		}
		_, err := fmt.Fprintf(w, powershellCompletionTemplate, strings.Join(quoted, ", "))
		return err
	case "complete-nushell":
		var lines strings.Builder
		lines.WriteString("export extern gg [\n")
		for _, f := range completionLongFlags {
			fmt.Fprintf(&lines, "  %s\n", f)
		}
		lines.WriteString("  ...args: string\n]\n")
		_, err := io.WriteString(w, lines.String())
		return err
	default:
		return fmt.Errorf("invalid --generate kind %q (expected: man, complete-bash, complete-zsh, complete-fish, complete-powershell, complete-nushell)", kind)
	}
}

const manPageTemplate = `.TH GG 1 "" "gg %s" "User Commands"
.SH NAME
gg \- fast SIMD-accelerated drop-in replacement for ripgrep (ggrep)
.SH SYNOPSIS
.B gg
[\fIOPTIONS\fR] \fIPATTERN\fR [\fIPATH\fR ...]
.br
.B gg
[\fIOPTIONS\fR] \fB\-e\fR \fIPATTERN\fR ... [\fIPATH\fR ...]
.br
.B gg
[\fIOPTIONS\fR] \fB\-f\fR \fIPATTERNFILE\fR ... [\fIPATH\fR ...]
.br
.B gg
[\fIOPTIONS\fR] \fB\-\-files\fR [\fIPATH\fR ...]
.SH DESCRIPTION
.B gg
recursively searches the current directory for a regex pattern while respecting
gitignore rules and automatically skipping hidden and binary files. It uses Go 1.27+
hardware SIMD instructions (ARM64 NEON / AMD64 AVX2) when built with
\fBGOEXPERIMENT=simd\fR, with an automatic pure-Go fallback.
.SH OPTIONS
.TP
\fB\-e\fR, \fB\-\-regexp\fR=\fIPATTERN\fR
Search for the given pattern (may be given multiple times).
.TP
\fB\-f\fR, \fB\-\-file\fR=\fIPATTERNFILE\fR
Search for patterns read from a file, one per line.
.TP
\fB\-F\fR, \fB\-\-fixed\-strings\fR
Treat patterns as literal strings rather than regular expressions.
.TP
\fB\-i\fR, \fB\-\-ignore\-case\fR
Case-insensitive search.
.TP
\fB\-S\fR, \fB\-\-smart\-case\fR
Case-insensitive search if the pattern is all lowercase.
.TP
\fB\-w\fR, \fB\-\-word\-regexp\fR
Only show matches surrounded by word boundaries.
.TP
\fB\-x\fR, \fB\-\-line\-regexp\fR
Only show matches surrounded by line boundaries.
.TP
\fB\-v\fR, \fB\-\-invert\-match\fR
Show lines that do not match.
.TP
\fB\-U\fR, \fB\-\-multiline\fR
Enable matching across multiple lines.
.TP
\fB\-g\fR, \fB\-\-glob\fR=\fIGLOB\fR
Include or exclude files and directories matching the given glob.
.TP
\fB\-t\fR, \fB\-\-type\fR=\fITYPE\fR
Only search files matching the given file type.
.TP
\fB\-T\fR, \fB\-\-type\-not\fR=\fITYPE\fR
Do not search files matching the given file type.
.TP
\fB\-A\fR, \fB\-B\fR, \fB\-C\fR \fINUM\fR
Show \fINUM\fR lines of trailing, leading, or surrounding context.
.TP
\fB\-\-pre\fR=\fICOMMAND\fR
Run \fICOMMAND\fR with each file path and search its stdout.
.TP
\fB\-\-pre\-glob\fR=\fIGLOB\fR
Restrict \fB\-\-pre\fR to files matching the given glob.
.TP
\fB\-\-hyperlink\-format\fR=\fIFORMAT\fR
Emit OSC 8 terminal hyperlinks for matching paths and line numbers.
.TP
\fB\-\-json\fR
Emit results in ripgrep JSON Lines format.
.TP
\fB\-\-generate\fR=\fIKIND\fR
Generate man page or shell completion scripts (\fBman\fR, \fBcomplete-bash\fR, \fBcomplete-zsh\fR, \fBcomplete-fish\fR, \fBcomplete-powershell\fR, \fBcomplete-nushell\fR).
.SH EXIT STATUS
.TP
\fB0\fR
At least one match was found (or an informational flag succeeded).
.TP
\fB1\fR
No matches were found.
.TP
\fB2\fR
An error occurred.
`

const bashCompletionTemplate = `_gg() {
    local cur="${COMP_WORDS[COMP_CWORD]}"
    if [[ "$cur" == -* ]]; then
        COMPREPLY=( $(compgen -W "%s" -- "$cur") )
        return 0
    fi
    COMPREPLY=( $(compgen -f -- "$cur") )
}
complete -F _gg gg
`

const zshCompletionTemplate = `#compdef gg
_gg() {
  local -a opts
  opts=(
%s  )
  _arguments -s $opts '*:file:_files'
}
_gg "$@"
`

const powershellCompletionTemplate = `Register-ArgumentCompleter -Native -CommandName 'gg' -ScriptBlock {
    param($wordToComplete, $commandAst, $cursorPosition)
    $flags = @(%s)
    $flags | Where-Object { $_ -like "$wordToComplete*" } | ForEach-Object {
        [System.Management.Automation.CompletionResult]::new($_, $_, 'ParameterValue', $_)
    }
}
`
