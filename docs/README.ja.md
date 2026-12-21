<picture>
  <source media="(prefers-reduced-motion: reduce)" srcset="assets/header-e52bf66.svg#still">
  <img src="assets/header-e52bf66.svg" alt="ggrep — Go fast. Grep faster.">
</picture>

<p align="center">
  <a href="../README.md">English</a> · <a href="README.ko.md">한국어</a> · <strong>日本語</strong> · <a href="README.de.md">Deutsch</a>
</p>

**ggrep**（`gg`）は、[ripgrep](https://github.com/BurntSushi/ripgrep)（`rg`）、`grep`、`find`、`fd` をそのまま置き換えられる SIMD 対応の検索ツールです。**Go 1.27+ `GOEXPERIMENT=simd`**（`simd` および `simd/archsimd`）で実装されています。

[![ggrep ベンチマーク概要](assets/bench-summary-93e1a16.svg)](benchmarks.md)

*詳細なベンチマークレポート: [vs `ripgrep`](benchmarks/rg.md) · [`ggrep/regexp` パッケージ](benchmarks/regexp.md) · [vs `grep`](benchmarks/grep.md) · [vs `find`](benchmarks/find.md) · [vs `fd`](benchmarks/fd.md)（[概要](benchmarks.md)）。*

## 主な特徴

- **ハードウェア SIMD 検索**: Go 1.27 `GOEXPERIMENT=simd` による ARM64 NEON、AMD64 AVX-512/AVX2/SSE、ポータブル SIMD（自動ピュア Go フォールバック付き）— 出現頻度の低い 2 バイトを使う `Memmem`、Slim Teddy マルチパターン検索、ベクトル化バイト検索を搭載。
- **AST 正規表現オプティマイザ・Lazy DFA・PCRE VM** — パターンに応じてリテラルの直接検索、必須バイトによる候補行の絞り込み、バイト単位の Lazy DFA を使い分けます。後方参照、先読み・後読み、アトミックグループは Go VM が処理します。
- **ファイル内並列・ディレクトリ並列処理**: 大容量ファイル（≥ 8 MiB）をコアごとに分割処理しつつ逐次実行と同一の出力順を維持。並列ディレクトリウォーカーと低オーバーヘッド Unix I/O（`mmap` / `read-first`）を組み合わせています。
- **`ripgrep` ドロップイン + マルチコール `grep`/`find`/`fd`**: `rg 16.0.0` の全短縮フラグ（42/42）・ロングフラグ（108/108）をサポートし、組み込み `--grep`、並列 zero-stat `--find`、`--fd` モード、および `argv[0]` シンボリックリンクディスパッチを提供。
- **永続 `mmap` トライグラムインデックス**: CLI ではデフォルト有効（`--no-cache` / `GGREP_CACHE=0` で無効化）で、`ggrep.OpenIndex` Go API と増分 `RefreshStrict` / `RefreshManual`（`Invalidate`）により繰り返し検索や AI エージェントによるコードベース探索を高速化。
- **Go ライブラリ・`io/fs.FS`・標準 `regexp` ドロップイン**: インポート可能な `package ggrep`（`Engine`、`SearchFS`、`OpenIndex`）に加え、Go 標準 `regexp` パッケージを 1 行で置き換えられる `github.com/ironpark/ggrep/regexp` を提供。

[エンジン構成](architecture.md) · [検索の最適化](optimizations.md) · [SIMD と DFA の設計](simd-design.md) · [キャッシュの使い方と無効化](cache.md) · [v3 インデックスの設計とアルゴリズム](trigram-index-design.md) · [ベンチマーク](benchmarks.md)

## インストール

**macOS**（`arm64`, `amd64`）、**Linux**（`amd64`, `arm64`）、**Windows**（`amd64`, `arm64`）向けにビルド済みの **`GOEXPERIMENT=simd`** バイナリ（SHA-256 チェックサム検証付き）を提供しています。Go ツールチェーンは不要です。

### Homebrew（macOS & Linux）

```sh
brew install ironpark/tap/ggrep
```

`gg` CLI、`man gg`、および bash/zsh/fish シェル補完をインストールします。

### macOS & Linux（インストールスクリプト）

```sh
curl -fsSL https://raw.githubusercontent.com/ironpark/ggrep/main/scripts/install.sh | sh
```

デフォルトでは `~/.local/bin` に `gg` をインストールします。環境変数でカスタマイズ可能です:

```sh
# バージョン固定やインストール先の変更
curl -fsSL https://raw.githubusercontent.com/ironpark/ggrep/main/scripts/install.sh | GG_VERSION=v0.10.0 GG_INSTALL_DIR=/usr/local/bin sh
```

### Windows（PowerShell — x64 & ARM64）

```powershell
irm https://raw.githubusercontent.com/ironpark/ggrep/main/scripts/install.ps1 | iex
```

`%LOCALAPPDATA%\Programs\gg\bin` に `gg.exe` をインストールし、ユーザー `PATH` に追加します。環境変数でカスタマイズ可能です:

```powershell
$env:GG_VERSION = "v0.10.0"; $env:GG_INSTALL_DIR = "$env:USERPROFILE\bin"; irm https://raw.githubusercontent.com/ironpark/ggrep/main/scripts/install.ps1 | iex
```

<details>
<summary><strong>ソースからビルド / <code>go install</code>（Go 1.27+）</strong></summary>

- 標準の `go build` / `go get` でそのままビルドできます（ピュア Go フォールバック）。
- **`GOEXPERIMENT=simd`** を指定すると、ハードウェア **ARM64 NEON** / **AMD64 AVX2 / AVX-512** SIMD アクセラレーションが有効になります。

```bash
# $GOPATH/bin にインストール
GOEXPERIMENT=simd go install github.com/ironpark/ggrep/cmd/gg@latest

# またはリポジトリをクローンしてローカルビルド
make build
# または: GOEXPERIMENT=simd go build -ldflags="-s -w" -o gg ./cmd/gg
```

</details>

### ドロップイン代替として使用（`rg`, `grep`, `find`, `fd`）

`gg` はマルチコール `argv[0]` ディスパッチ（`rg`, `grep`, `egrep`, `fgrep`, `find`, `fd`）と明示的なモードフラグ（`gg --grep`, `gg --find`, `gg --fd`）の両方をサポートしています。

#### 方法 1: 組み込みリンクマネージャー（シンボリックリンク / Windows ハードリンク）

`gg` と同じディレクトリ（Homebrew インストール時は `brew upgrade` での破損・上書きを防ぐため **`~/.local/bin`** がデフォルト。`--link-dir=DIR` / `--link-*=DIR` で変更可能）にリンクを作成します。`--force-link`（`--force-rg`）を指定しない限り既存の別バイナリを上書きせず、`--unlink*` は `gg` を指すリンクのみを安全に削除します:

```sh
# 個別ツールまたはカンマ区切りでリンク作成
gg --link-rg                      # rg -> gg
gg --link-fd                      # fd -> gg
gg --link-grep                    # grep -> gg
gg --link-find                    # find -> gg
gg --link=rg,fd,grep,find         # 任意の組み合わせ（egrep, fgrep も対応）
gg --link-all                     # rg, grep, egrep, fgrep, find, fd -> gg

# PATH 内の特定ディレクトリに作成（例: ~/.local/bin や /usr/local/bin）
gg --link-all --link-dir=~/.local/bin

# 現在のリンク状態と PATH の解決結果を確認
gg --link-status

# gg が作成したリンクのみ安全に解除
gg --unlink-all                   # または: gg --unlink=grep,find / gg --unlink-rg

# インストール時に自動で rg をリンク
curl -fsSL https://raw.githubusercontent.com/ironpark/ggrep/main/scripts/install.sh | GG_LINK_RG=1 sh
# Windows PowerShell:
# $env:GG_LINK_RG = "1"; irm https://raw.githubusercontent.com/ironpark/ggrep/main/scripts/install.ps1 | iex
```

#### 方法 2: 対話シェルのエイリアス（`grep` / `find` におすすめ）

`/usr/bin/grep` や `/usr/bin/find` に依存するシステムスクリプトやビルドツールに影響を与えずに、対話シェルでのみ高速化したい場合は、`~/.zshrc` または `~/.bashrc` にエイリアスを追加してください:

```sh
alias rg='gg'
alias grep='gg --grep'
alias egrep='gg --grep -E'
alias fgrep='gg --grep -F'
alias find='gg --find'
alias fd='gg --fd'

# オプション: キャッシュは 4 つのモードすべてでデフォルト有効です。必要に応じて環境変数で調整／無効化できます
# export GGREP_CACHE=0                       # デフォルトで無効化
# export GGREP_CACHE_DIR=~/.cache/ggrep/v1   # macOS/Linux デフォルト (Windows: %LOCALAPPDATA%\ggrep\v1)
# export GGREP_CACHE_MAX_SIZE=1G             # LRU 上限 (例: 512M, 2G, unlimited; デフォルト 1G)
```

### 手動ダウンロード & シェル補完

[GitHub Releases](https://github.com/ironpark/ggrep/releases) からアーカイブと `checksums.txt` を直接ダウンロードできます。`gg --generate` でシェル補完や man ページを生成できます:

```sh
gg --generate complete-zsh  > ~/.zfunc/_gg      # zsh
gg --generate complete-bash > ~/.local/share/bash-completion/completions/gg
gg --generate complete-fish > ~/.config/fish/completions/gg.fish
gg --generate complete-powershell > gg.ps1      # PowerShell
gg --generate complete-nushell > gg.nu          # Nushell
```

## Go ライブラリとして使用

Go 1.27+ プロジェクトに `ggrep` を追加します（`GOEXPERIMENT=simd` でビルド・実行）:

```bash
go get github.com/ironpark/ggrep
```

### クイック検索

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

	// .gitignore を尊重し、隠しファイルとバイナリをスキップする並列ディレクトリ検索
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

### 再利用可能な並行安全 `Engine` & ストリーミングコールバック

```go
// 一度コンパイルして複数ゴルーチンから安全に再利用
eng, err := ggrep.Compile(`func [A-Za-z_]+\(`,
	ggrep.WithIgnoreCase(),
	ggrep.WithGlobs("*.go", "!*_test.go"),
)
if err != nil {
	log.Fatal(err)
}

// 早期打ち切り対応のストリーミング受信（false を返すと停止）
err = eng.SearchFunc(ctx, []string{"."}, func(m ggrep.Match) bool {
	fmt.Printf("%s:%d: %s\n", m.Path, m.LineNumber, m.Line)
	return true
})

// 高速インメモリ SIMD/LazyDFA ヘルパー
found := eng.HasMatch(data)
count := eng.Count(data)
inMem := eng.SearchBytes(data)

// 組み込み ripgrep 互換 CLI の呼び出し
exitCode := ggrep.RunCLI([]string{"-n", "pattern", "./src"}, os.Stdin, os.Stdout, os.Stderr)
```

### 任意の `io/fs.FS` を検索（`embed.FS`, `fstest.MapFS`, `zip.Reader`, `os.DirFS`）

```go
// .gitignore・glob・タイプフィルタ付きで任意の io/fs.FS を直接検索
matches, err := ggrep.SearchFS(ctx, embeddedFS, "TODO|FIXME", nil,
	ggrep.WithTypes("go"),
	ggrep.WithSort("path", false),
)

// または WithFS で再利用可能な Engine に fs.FS をバインド
eng, err := ggrep.Compile("needle", ggrep.WithFS(zipReader))
matches, err = eng.Search(ctx)
```

### 永続 `mmap` トライグラムインデックス（反復検索・AI エージェント向け）

```go
// 設定されたキャッシュディレクトリで v3 インデックスを開くか作成する
idx, err := ggrep.OpenIndex(ctx, repoRoot,
	ggrep.WithRefreshMode(ggrep.RefreshStrict), // または RefreshManual + idx.Invalidate(paths...)
)
if err != nil {
	log.Fatal(err)
}
defer idx.Close()

matches, err := idx.Search(ctx, "PM_RESUME", ggrep.WithTypes("c"))
subMatches, err := idx.SearchIn(ctx, `func\s+Compile`, []string{"internal/matcher"})
```

### 標準ライブラリ `regexp` のドロップイン代替

`"regexp"` を `"github.com/ironpark/ggrep/regexp"` に差し替えるだけで、SIMD `Memmem`/`Teddy`、`fastConcat`、AST プリフィルタ、ピュア Go バイト単位 Lazy DFA により `Match`、`Find*`、`FindAll*`、`ReplaceAll*`、`Split` を高速化します（Go 標準 `regexp` に対する 1,000 ケースの `homun` 差分 PBT で検証済み）:

```go
import "github.com/ironpark/ggrep/regexp"

re := regexp.MustCompile(`PANIC|FATAL|ERROR|CRASH`)
if re.Match(buf) {
	loc := re.FindIndex(buf)
	_ = loc
}
```

## CLI の使い方

`gg` は `rg` のドロップイン代替としてそのまま使えます:

```bash
# .gitignore を尊重し、隠しファイルとバイナリを除いて再帰検索
gg "pattern"

# 大文字小文字無視・スマートケース検索
gg -i "unsafe.pointer"
gg -S "func main"

# マルチパターン SIMD Teddy 検索
gg "TODO|FIXME|HACK"
gg -F -e "foo" -e "bar" -e "baz"

# ファイルタイプや glob で絞り込み
gg -t go "archsimd"
gg -g "*.rs" -g "!**/target/**" "fn main"

# 永続 mmap トライグラムインデックス（デフォルト有効、初回はバックグラウンド構築、小規模変更は .idx.delta に増分保存）
gg "PM_RESUME" ./linux
gg --trust-index "PM_RESUME" ./linux       # 毎回の stat 検証を省略（または GGREP_TRUST_INDEX=1）
gg --cache-rebuild "PM_RESUME" ./linux
# gg --cache-clear   # キャッシュディレクトリ内の全ルートのキャッシュを削除
gg --no-cache "init_task_struct" ./linux   # または GGREP_CACHE=0

# コンテキスト表示、件数集計、JSON Lines、置換、戦略デバッグ
gg -C 2 -n "Memmem"
gg -c "sync.Mutex"
gg --json "pattern" file.go
gg --debug "func [A-Za-z_]+\("
```

### マルチコール互換モード（`--grep`, `--find`, `--fd`）

`gg` は同じ SIMD/DFA エンジンと並列ウォーカーを共有する互換モードを内蔵しています。先頭のモードフラグで指定するか、`grep`/`egrep`/`fgrep`、`find`、`fd` としてシンボリックリンクすることで `argv[0]` から自動切替されます:

```bash
# POSIX/GNU grep モード（標準入力デフォルト、.gitignore なしの -r 再帰、BRE->ERE）
gg --grep -rn --include="*.go" --exclude-dir=vendor "func " ./src
gg --grep -rni "PM_RESUME" ./linux
echo "foo+bar" | gg --grep "foo+bar"

# POSIX/GNU find モード（式、-name/-type/-maxdepth/-size/-mtime/-prune/-exec/-delete）
gg --find . \( -name .git -o -name vendor \) -prune -o -type f -name "*.go" -print
gg --find ./linux -name "*.c" -type f
gg --find ./src -type f -size +10k -exec wc -l {} +

# モダン fd モード（スマートケース正規表現、.gitignore 尊重、隠しファイル除外、-x/-X プレースホルダ）
gg --fd "handler" -e go -t f -d 3
gg --fd -e c -t f . ./linux
gg --fd -e md "" . -x echo "{/.}" "{/}"
```

### 設定ファイル

`gg` は macOS/Linux では `~/.config/ggrep/config`（`$XDG_CONFIG_HOME/ggrep/config` 設定時はそちら）、Windows では `%APPDATA%\ggrep\config` の任意の INI/TOML-lite 設定ファイルを読み込みます（`GGREP_CONFIG_PATH` で変更可能）。優先順位は `CLI フラグ > 環境変数 > 設定ファイル > デフォルト` です。

`gg` のデフォルトモード（既定: `rg`）を変更するには、`gg --set-mode=grep` で設定ファイルを直接更新するか、設定ファイルの `mode`（`rg`, `grep`, `egrep`, `fgrep`, `find`, `fd`）または環境変数 `GGREP_MODE` を設定します。先頭モードフラグ（`--rg`, `--grep`, `--egrep`, `--fgrep`, `--find`, `--fd`）、マルチコールシンボリックリンク（`rg`/`grep`/`find`/`fd`）、管理コマンド（`--set-mode`, `--cache-clear`, `--link*`, `--unlink*`, `--generate`）は常にデフォルトモードより優先されます。`--no-config` は設定ファイルの `mode`、`[rg]`、`RIPGREP_CONFIG_PATH`、`[cache].enabled` を無視します（インデックスは `dir` と `max_size` を引き続き参照でき、キャッシュ無効化は `--no-cache` を使用します）。

```ini
# `gg` のデフォルト CLI モード: rg (既定), grep, egrep, fgrep, find, fd
# GGREP_MODE=grep でも設定可能。都度上書きする場合は `gg --rg ...` を使用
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

### `ripgrep` 互換性に関する補足

`gg` は `--pre`/`--pre-glob`、`--hyperlink-format`/`--hostname-bin`、`--line-buffered`、`--generate`（`man`・シェル補完）、`--no-*` 否定フラグを含む `rg 16.0.0` の全短縮フラグ（42/42）およびロングフラグ（108/108）を解析し、`rg 16.0.0` との自動バイト一致テストで検証されています。主なエンジン差異:

- `-P` / `--pcre2` / `--auto-hybrid-regex`: CLI 互換性のため受理されます。`gg` は標準で線形時間の SIMD + Lazy DFA + Go RE2 エンジンを使用し、後方参照（`\1`–`\9`, `\k<name>`, `(?P=name)`）、先読み（`(?=...)`, `(?!...)`）、後読み（`(?<=...)`, `(?<!...)`）、アトミックグループ（`(?>...)`）を含むパターンは SIMD プリフィルタ付きの組み込みゼロ依存ピュア Go VM で自動実行します（`--pcre2-version` は PCRE2 C ライブラリ非搭載を報告します）。
- `-E` / `--encoding`: `auto`（UTF-8 + UTF-16LE/BE BOM 自動検出）、`none`、`utf-8`、`utf-16`、`utf-16le`、`utf-16be`、`latin1`（`iso-8859-1`）、`windows-1252`（`cp1252`）に対応しています。

## テストとベンチマークの再現

```bash
# 単体テスト、homun PBT、rg との 38 ケース・バイト一致テストを実行
make test

# SIMD・matcher・Lazy DFA・ggrep/regexp のマイクロベンチマークを実行
make bench

# coregex、wasilibs/go-re2、grafana/regexp、regexp2、stdlib と ggrep/regexp を比較
make bench-regexp-ecosystem

# 公式 ripgrep benchsuite をダウンロードして実行（ggrep vs rg）
make benchsuite-download
make benchsuite-all
```

## ライセンス

[MIT License](../LICENSE) の下で公開されています。
