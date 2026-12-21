<picture>
  <source media="(prefers-reduced-motion: reduce)" srcset="assets/header-e52bf66.svg#still">
  <img src="assets/header-e52bf66.svg" alt="ggrep — Go fast. Grep faster.">
</picture>

<p align="center">
  <a href="../README.md">English</a> · <a href="README.ko.md">한국어</a> · <a href="README.ja.md">日本語</a> · <strong>Deutsch</strong>
</p>

**ggrep** (`gg`) ist ein SIMD-beschleunigter Drop-in-Ersatz für [ripgrep](https://github.com/BurntSushi/ripgrep) (`rg`), `grep`, `find` und `fd`. Das Programm nutzt **Go 1.27+ `GOEXPERIMENT=simd`** (`simd` und `simd/archsimd`).

[![ggrep Benchmark-Highlights](assets/bench-summary-93e1a16.svg)](benchmarks.md)

*Vollständige Benchmark-Berichte: [vs `ripgrep`](benchmarks/rg.md) · [`ggrep/regexp`-Paket](benchmarks/regexp.md) · [vs `grep`](benchmarks/grep.md) · [vs `find`](benchmarks/find.md) · [vs `fd`](benchmarks/fd.md) ([Übersicht](benchmarks.md)).*

## Highlights

- **Hardware-SIMD-Suche**: ARM64 NEON, AMD64 AVX-512/AVX2/SSE und portables SIMD über Go 1.27 `GOEXPERIMENT=simd` (mit automatischem Pure-Go-Fallback) — Two-Rare-Bytes-`Memmem`, Slim-Teddy-Multi-Pattern-Suche und vektorisierte Bytesuche.
- **AST-Regex-Optimierer, Lazy DFA & PCRE-VM** — Je nach Muster sucht der Matcher direkt nach Literalen, filtert Zeilen anhand erforderlicher Bytes oder verwendet einen bytebasierten Lazy DFA. Eine Go-VM verarbeitet Rückverweise, Lookarounds und atomare Gruppen.
- **Dateiinterne & Verzeichnis-Parallelität**: Teilt große Dateien (≥ 8 MiB) über mehrere Kerne hinweg bei identischer sequenzieller Ausgabe, kombiniert mit einem parallelen Directory-Walker und verlustarmem Unix-I/O (`mmap` / `read-first`).
- **Drop-in-`ripgrep` + Multi-Call-`grep`/`find`/`fd`**: Parst alle kurzen (42/42) und langen (108/108) Flags von `rg 16.0.0` sowie integrierte `--grep`-, parallele Zero-Stat-`--find`- und `--fd`-Modi inklusive `argv[0]`-Symlink-Dispatch.
- **Persistenter `mmap`-Trigramm-Index**: In der CLI standardmäßig aktiviert (deaktivierbar über `--no-cache` / `GGREP_CACHE=0`) sowie per `ggrep.OpenIndex`-Go-API mit inkrementellem `RefreshStrict` / `RefreshManual` (`Invalidate`) für schnelle wiederholte Suchen und KI-Agenten.
- **Go-Bibliothek, `io/fs.FS` & Standard-`regexp`-Drop-in**: Importierbares `package ggrep` (`Engine`, `SearchFS`, `OpenIndex`) sowie `github.com/ironpark/ggrep/regexp` als 1-Zeilen-Drop-in-Ersatz für Go's Standardpaket `regexp`.

[Architektur](architecture.md) · [Suchoptimierung](optimizations.md) · [SIMD- und DFA-Design](simd-design.md) · [Cache und Invalidierung](cache.md) · [Aufbau und Algorithmen des v3-Index](trigram-index-design.md) · [Benchmarks](benchmarks.md)

## Installation

Vorkompilierte **`GOEXPERIMENT=simd`**-Binärdateien (mit SHA-256-Prüfsummenverifikation) sind für **macOS** (`arm64`, `amd64`), **Linux** (`amd64`, `arm64`) und **Windows** (`amd64`, `arm64`) verfügbar — keine Go-Toolchain erforderlich.

### Homebrew (macOS & Linux)

```sh
brew install ironpark/tap/ggrep
```

Installiert die `gg`-CLI, `man gg` sowie Shell-Vervollständigungen für bash, zsh und fish.

### macOS & Linux (Installationsskript)

```sh
curl -fsSL https://raw.githubusercontent.com/ironpark/ggrep/main/scripts/install.sh | sh
```

Installiert `gg` standardmäßig nach `~/.local/bin`. Anpassbar über Umgebungsvariablen:

```sh
# Bestimmte Version festlegen oder Zielverzeichnis ändern
curl -fsSL https://raw.githubusercontent.com/ironpark/ggrep/main/scripts/install.sh | GG_VERSION=v0.10.0 GG_INSTALL_DIR=/usr/local/bin sh
```

### Windows (PowerShell — x64 & ARM64)

```powershell
irm https://raw.githubusercontent.com/ironpark/ggrep/main/scripts/install.ps1 | iex
```

Installiert `gg.exe` in `%LOCALAPPDATA%\Programs\gg\bin` und fügt den Pfad dem Benutzer-`PATH` hinzu. Anpassbar über Umgebungsvariablen:

```powershell
$env:GG_VERSION = "v0.10.0"; $env:GG_INSTALL_DIR = "$env:USERPROFILE\bin"; irm https://raw.githubusercontent.com/ironpark/ggrep/main/scripts/install.ps1 | iex
```

<details>
<summary><strong>Aus dem Quellcode bauen / <code>go install</code> (Go 1.27+)</strong></summary>

- Lässt sich direkt mit normalem `go build` / `go get` kompilieren (Pure-Go-Fallback).
- Mit **`GOEXPERIMENT=simd`** wird Hardware-SIMD-Beschleunigung für **ARM64 NEON** / **AMD64 AVX2 / AVX-512** aktiviert.

```bash
# In $GOPATH/bin installieren
GOEXPERIMENT=simd go install github.com/ironpark/ggrep/cmd/gg@latest

# Oder lokal aus einem geklonten Repository bauen
make build
# oder: GOEXPERIMENT=simd go build -ldflags="-s -w" -o gg ./cmd/gg
```

</details>

### Als Drop-in-Ersatz verwenden (`rg`, `grep`, `find`, `fd`)

`gg` unterstützt Multi-Call-`argv[0]`-Dispatch (`rg`, `grep`, `egrep`, `fgrep`, `find`, `fd`) sowie explizite Modus-Flags (`gg --grep`, `gg --find`, `gg --fd`).

#### Option 1: Integrierter Link-Manager (Symlink / Windows-Hardlink)

Erstellt Links im Verzeichnis von `gg` — bei Homebrew-Installationen standardmäßig in **`~/.local/bin`**, damit Links ein `brew upgrade` überleben und nicht überschrieben werden (anpassbar über `--link-dir=DIR` / `--link-*=DIR`). Bestehende, fremde Binärdateien werden ohne `--force-link` (`--force-rg`) niemals überschrieben, und `--unlink*` entfernt ausschließlich Links, die auf `gg` zeigen:

```sh
# Einzelne Tools oder eine kommagetrennte Liste verlinken
gg --link-rg                      # rg -> gg
gg --link-fd                      # fd -> gg
gg --link-grep                    # grep -> gg
gg --link-find                    # find -> gg
gg --link=rg,fd,grep,find         # eigene Auswahl (auch egrep, fgrep)
gg --link-all                     # rg, grep, egrep, fgrep, find, fd -> gg

# Bestimmtes Verzeichnis im PATH als Ziel angeben (z. B. ~/.local/bin oder /usr/local/bin)
gg --link-all --link-dir=~/.local/bin

# Aktiven PATH-Auflösungs- & Link-Status prüfen
gg --link-status

# Von gg erstellte Links sicher entfernen
gg --unlink-all                   # oder: gg --unlink=grep,find / gg --unlink-rg

# Oder rg direkt während der Installation verlinken
curl -fsSL https://raw.githubusercontent.com/ironpark/ggrep/main/scripts/install.sh | GG_LINK_RG=1 sh
# Windows PowerShell:
# $env:GG_LINK_RG = "1"; irm https://raw.githubusercontent.com/ironpark/ggrep/main/scripts/install.ps1 | iex
```

#### Option 2: Interaktive Shell-Aliase (empfohlen für `grep` / `find`)

Wenn Sie schnellere interaktive Befehle möchten, ohne Systemskripte oder Build-Tools zu beeinflussen, die `/usr/bin/grep` oder `/usr/bin/find` erwarten, fügen Sie Aliase in `~/.zshrc` oder `~/.bashrc` hinzu:

```sh
alias rg='gg'
alias grep='gg --grep'
alias egrep='gg --grep -E'
alias fgrep='gg --grep -F'
alias find='gg --find'
alias fd='gg --fd'

# Optional: Cache ist in allen 4 Modi standardmäßig aktiv; per Umgebungsvariable anpassbar oder deaktivierbar
# export GGREP_CACHE=0                       # Cache standardmäßig deaktivieren
# export GGREP_CACHE_DIR=~/.cache/ggrep/v1   # Standard unter macOS/Linux (Windows: %LOCALAPPDATA%\ggrep\v1)
# export GGREP_CACHE_MAX_SIZE=1G             # LRU-Limit (z. B. 512M, 2G, unlimited; Standard 1G)
```

### Manueller Download & Shell-Vervollständigungen

Archive und `checksums.txt` sind direkt unter [GitHub Releases](https://github.com/ironpark/ggrep/releases) verfügbar. Shell-Vervollständigungen oder Manpages lassen sich mit `gg --generate` erzeugen:

```sh
gg --generate complete-zsh  > ~/.zfunc/_gg      # zsh
gg --generate complete-bash > ~/.local/share/bash-completion/completions/gg
gg --generate complete-fish > ~/.config/fish/completions/gg.fish
gg --generate complete-powershell > gg.ps1      # PowerShell
gg --generate complete-nushell > gg.nu          # Nushell
```

## Verwendung als Go-Bibliothek

Fügen Sie `ggrep` Ihrem Go-1.27+-Projekt hinzu (mit `GOEXPERIMENT=simd` bauen/ausführen):

```bash
go get github.com/ironpark/ggrep
```

### Schnellsuche

```go
package main

import (
	"context"
	"fmt"
	"log"

	"github.com/ironpark/ggrep"
)

func main() {
	ctx := context.Background()

	// Parallele Verzeichnissuche unter Berücksichtigung von .gitignore; überspringt versteckte & Binärdateien
	matches, err := ggrep.Search(ctx, "TODO|FIXME", []string{"./src"},
		ggrep.WithTypes("go"),
		ggrep.WithContext(1),
	)
	if err != nil {
		log.Fatal(err)
	}
	for _, m := range matches {
		fmt.Printf("%s:%d:%d: %s\n", m.Path, m.LineNumber, m.Column, m.Line)
	}
}
```

### Wiederverwendbare nebenläufige `Engine` & Streaming-Callbacks

```go
// Einmal kompilieren, sicher über mehrere Goroutinen wiederverwenden
eng, err := ggrep.Compile(`func [A-Za-z_]+\(`,
	ggrep.WithIgnoreCase(),
	ggrep.WithGlobs("*.go", "!*_test.go"),
)
if err != nil {
	log.Fatal(err)
}

// Ergebnisse streamen mit vorzeitigem Abbruch (false beendet die Suche)
err = eng.SearchFunc(ctx, []string{"."}, func(m ggrep.Match) bool {
	fmt.Printf("%s:%d: %s\n", m.Path, m.LineNumber, m.Line)
	return true
})

// Schnelle In-Memory-SIMD/LazyDFA-Helfer
found := eng.HasMatch(data)
count := eng.Count(data)
inMem := eng.SearchBytes(data)

// Eingebettete ripgrep-kompatible CLI
exitCode := ggrep.RunCLI([]string{"-n", "pattern", "./src"}, os.Stdin, os.Stdout, os.Stderr)
```

### Beliebiges `io/fs.FS` durchsuchen (`embed.FS`, `fstest.MapFS`, `zip.Reader`, `os.DirFS`)

```go
// Direkt über jedes io/fs.FS mit vollem .gitignore-, Glob- und Typ-Filter suchen
matches, err := ggrep.SearchFS(ctx, embeddedFS, "TODO|FIXME", nil,
	ggrep.WithTypes("go"),
	ggrep.WithSort("path", false),
)

// Oder ein fs.FS über WithFS an eine wiederverwendbare Engine binden
eng, err := ggrep.Compile("needle", ggrep.WithFS(zipReader))
matches, err = eng.Search(ctx)
```

### Persistenter `mmap`-Trigramm-Index (für wiederholte Suchen / KI-Agenten)

```go
// v3-Index im konfigurierten Cache-Verzeichnis öffnen oder erstellen
idx, err := ggrep.OpenIndex(ctx, repoRoot,
	ggrep.WithRefreshMode(ggrep.RefreshStrict), // oder RefreshManual + idx.Invalidate(paths...)
)
if err != nil {
	log.Fatal(err)
}
defer idx.Close()

matches, err := idx.Search(ctx, "PM_RESUME", ggrep.WithTypes("c"))
subMatches, err := idx.SearchIn(ctx, `func\s+Compile`, []string{"internal/matcher"})
```

### Drop-in-Ersatz für Go's Standardbibliothek `regexp`

Ersetzen Sie `"regexp"` durch `"github.com/ironpark/ggrep/regexp"`, um `Match`, `Find*`, `FindAll*`, `ReplaceAll*` und `Split` mit SIMD-`Memmem`/`Teddy`, `fastConcat`, AST-Prefiltering und dem Pure-Go-Byte-Lazy-DFA zu beschleunigen (verifiziert durch 1.000 `homun`-Differential-PBT-Prüfungen gegen Go's Standard-`regexp`):

```go
import "github.com/ironpark/ggrep/regexp"

re := regexp.MustCompile(`PANIC|FATAL|ERROR|CRASH`)
if re.Match(buf) {
	loc := re.FindIndex(buf)
	_ = loc
}
```

## CLI-Verwendung

`gg` ist ein Drop-in-Ersatz für `rg`:

```bash
# Rekursive Suche mit .gitignore, ohne versteckte & Binärdateien
gg "pattern"

# Groß-/Kleinschreibung ignorieren & Smart-Case
gg -i "unsafe.pointer"
gg -S "func main"

# Multi-Pattern-SIMD-Teddy-Suche
gg "TODO|FIXME|HACK"
gg -F -e "foo" -e "bar" -e "baz"

# Nach Dateityp oder Glob filtern
gg -t go "archsimd"
gg -g "*.rs" -g "!**/target/**" "fn main"

# Persistenter mmap-Trigramm-Index (standardmäßig aktiv; Kaltstart baut im Hintergrund, kleine Änderungen landen in .idx.delta)
gg "PM_RESUME" ./linux
gg --trust-index "PM_RESUME" ./linux       # Stat-Prüfung pro Aufruf überspringen (oder GGREP_TRUST_INDEX=1)
gg --cache-rebuild "PM_RESUME" ./linux
# gg --cache-clear   # Cache für alle Suchwurzeln im Cache-Verzeichnis löschen
gg --no-cache "init_task_struct" ./linux   # oder GGREP_CACHE=0

# Kontextzeilen, Trefferanzahl, JSON Lines, Ersetzung, Strategie-Debugging
gg -C 2 -n "Memmem"
gg -c "sync.Mutex"
gg --json "pattern" file.go
gg --debug "func [A-Za-z_]+\("
```

### Multi-Call-Kompatibilitätsmodi (`--grep`, `--find`, `--fd`)

`gg` bietet integrierte Kompatibilitätsmodi auf Basis derselben SIMD/DFA-Engine und desselben parallelen Walkers — nutzbar über ein führendes Modus-Flag oder automatisch via `argv[0]` bei Verlinkung als `grep`/`egrep`/`fgrep`, `find` oder `fd`:

```bash
# POSIX/GNU-grep-Modus (Standard: stdin, rekursiv mit -r ohne .gitignore, BRE->ERE)
gg --grep -rn --include="*.go" --exclude-dir=vendor "func " ./src
gg --grep -rni "PM_RESUME" ./linux
echo "foo+bar" | gg --grep "foo+bar"

# POSIX/GNU-find-Modus (Ausdrücke, -name/-type/-maxdepth/-size/-mtime/-prune/-exec/-delete)
gg --find . \( -name .git -o -name vendor \) -prune -o -type f -name "*.go" -print
gg --find ./linux -name "*.c" -type f
gg --find ./src -type f -size +10k -exec wc -l {} +

# Moderner fd-Modus (Smart-Case-Regex, beachtet .gitignore, überspringt versteckte Dateien, -x/-X-Platzhalter)
gg --fd "handler" -e go -t f -d 3
gg --fd -e c -t f . ./linux
gg --fd -e md "" . -x echo "{/.}" "{/}"
```

### Konfigurationsdatei

`gg` liest optional eine INI/TOML-lite-Konfigurationsdatei unter `~/.config/ggrep/config` (macOS/Linux, bzw. `$XDG_CONFIG_HOME/ggrep/config`) oder `%APPDATA%\ggrep\config` (Windows; überschreibbar per `GGREP_CONFIG_PATH`). Vorrang: `CLI-Flags > Umgebungsvariablen > Konfigurationsdatei > Standard`.

Um den Standardmodus von `gg` (Standard: `rg`) zu ändern, führen Sie `gg --set-mode=grep` aus (aktualisiert die Konfigurationsdatei direkt), setzen `mode` (`rg`, `grep`, `egrep`, `fgrep`, `find`, `fd`) in der Konfigurationsdatei oder setzen `GGREP_MODE` als Umgebungsvariable. Führende Modus-Flags (`--rg`, `--grep`, `--egrep`, `--fgrep`, `--find`, `--fd`), Multi-Call-Symlinks (`rg`/`grep`/`find`/`fd`) und Verwaltungsbefehle (`--set-mode`, `--cache-clear`, `--link*`, `--unlink*`, `--generate`) überschreiben den Standardmodus immer. `--no-config` überspringt `mode`, `[rg]`, `RIPGREP_CONFIG_PATH` und `[cache].enabled` (der Index kann weiterhin `dir` und `max_size` lesen; mit `--no-cache` lässt sich der Cache abschalten).

```ini
# Standard-CLI-Modus für `gg`: rg (Standard), grep, egrep, fgrep, find, fd
# Auch per GGREP_MODE=grep konfigurierbar; einmalig überschreibbar per `gg --rg ...`
mode = "rg"

[cache]
enabled = true
trust = false
dir = ~/.cache/ggrep/v1
max_size = 2G

[rg]
smart-case = true
glob = ["!**/node_modules/**"]
```

### Hinweise zur `ripgrep`-Kompatibilität

`gg` parst alle kurzen (42/42) und langen (108/108) Flags von `rg 16.0.0`, einschließlich `--pre`/`--pre-glob`, `--hyperlink-format`/`--hostname-bin`, `--line-buffered`, `--generate` (`man` & Shell-Vervollständigungen) sowie `--no-*`-Negationen, und wird durch automatisierte Byte-für-Byte-Paritätstests gegen `rg 16.0.0` verifiziert. Bekannte Engine-Unterschiede:

- `-P` / `--pcre2` / `--auto-hybrid-regex`: für CLI-Kompatibilität akzeptiert; `gg` verwendet standardmäßig seine Linearzeit-Engine aus SIMD + Lazy DFA + Go RE2 und führt Backreferences (`\1`–`\9`, `\k<name>`, `(?P=name)`), Lookahead (`(?=...)`, `(?!...)`), Lookbehind (`(?<=...)`, `(?<!...)`) sowie atomare Gruppen (`(?>...)`) automatisch über eine integrierte, abhängigkeitsfreie Pure-Go-VM mit SIMD-Prefiltering aus (`--pcre2-version` meldet, dass die PCRE2-C-Bibliothek nicht verfügbar ist).
- `-E` / `--encoding`: unterstützt `auto` (UTF-8 + automatische UTF-16LE/BE-BOM-Erkennung), `none`, `utf-8`, `utf-16`, `utf-16le`, `utf-16be`, `latin1` (`iso-8859-1`) und `windows-1252` (`cp1252`).

## Tests & Benchmarks reproduzieren

```bash
# Unit-Tests, homun-PBT und 38 Byte-für-Byte-Paritätstests gegen rg ausführen
make test

# SIMD-, Matcher-, Lazy-DFA- und ggrep/regexp-Mikrobenchmarks ausführen
make bench

# ggrep/regexp mit coregex, wasilibs/go-re2, grafana/regexp, regexp2 und stdlib vergleichen
make bench-regexp-ecosystem

# Offizielle ripgrep-Benchsuite herunterladen und ausführen (ggrep vs rg)
make benchsuite-download
make benchsuite-all
```

## Lizenz

Veröffentlicht unter der [MIT-Lizenz](../LICENSE).
