<picture>
  <source media="(prefers-reduced-motion: reduce)" srcset="assets/header-e52bf66.svg#still">
  <img src="assets/header-e52bf66.svg" alt="ggrep — Go fast. Grep faster.">
</picture>

<p align="center">
  <a href="../README.md">English</a> · <strong>한국어</strong> · <a href="README.ja.md">日本語</a> · <a href="README.de.md">Deutsch</a>
</p>

**ggrep**(`gg`)은 [ripgrep](https://github.com/BurntSushi/ripgrep)(`rg`), `grep`, `find`, `fd`를 명령어 변경 없이 대체할 수 있는 SIMD 가속 검색 도구입니다. **Go 1.27+ `GOEXPERIMENT=simd`**(`simd` 및 `simd/archsimd`)로 구현했습니다.

[![ggrep 벤치마크 요약](assets/bench-summary-93e1a16.svg)](benchmarks.md)

*전체 벤치마크 리포트: [vs `ripgrep`](benchmarks/rg.md) · [`ggrep/regexp` 패키지](benchmarks/regexp.md) · [vs `grep`](benchmarks/grep.md) · [vs `find`](benchmarks/find.md) · [vs `fd`](benchmarks/fd.md) ([개요](benchmarks.md)).*

## 주요 특징

- **하드웨어 SIMD 검색**: Go 1.27 `GOEXPERIMENT=simd` 기반 ARM64 NEON, AMD64 AVX-512/AVX2/SSE 및 포터블 SIMD(자동 순수 Go 폴백 지원) — 등장 빈도가 낮은 두 바이트를 이용하는 `Memmem`, Slim Teddy 멀티 패턴 매칭, 벡터화 바이트 검색을 제공합니다.
- **AST 정규식 옵티마이저, Lazy DFA & PCRE VM** — 패턴에 따라 리터럴을 직접 검색하거나, 필수 바이트로 후보 줄을 추리거나, 바이트 단위 Lazy DFA를 실행합니다. 역참조, 전후방 탐색, 아토믹 그룹은 Go VM이 처리합니다.
- **파일 내부 & 디렉터리 병렬 처리**: 대용량 파일(≥ 8 MiB)을 코어별로 분할 검색하면서도 순차 실행과 동일한 출력 순서를 보장하며, 병렬 디렉터리 워커와 저오버헤드 Unix I/O(`mmap` / `read-first`)를 결합했습니다.
- **`ripgrep` 드롭인 + 멀티콜 `grep`/`find`/`fd`**: `rg 16.0.0`의 모든 단축 플래그(42/42)와 롱 플래그(108/108)를 지원하며, 내장 `--grep`, 병렬 zero-stat `--find`, `--fd` 모드 및 `argv[0]` 심링크 디스패치를 제공합니다.
- **영속 `mmap` 트라이그램 인덱스**: CLI에서 기본 활성화(`--no-cache` / `GGREP_CACHE=0`으로 비활성화)되며 `ggrep.OpenIndex` Go API와 함께 증분 `RefreshStrict` / `RefreshManual` (`Invalidate`) 모드로 반복 검색 및 AI 에이전트 코드베이스 탐색을 가속합니다.
- **Go 라이브러리, `io/fs.FS` & 표준 `regexp` 드롭인**: 임포트 가능한 `package ggrep`(`Engine`, `SearchFS`, `OpenIndex`)과 Go 표준 `regexp` 패키지를 1줄 교체로 대체하는 `github.com/ironpark/ggrep/regexp`를 제공합니다.

[엔진 아키텍처](architecture.md) · [검색 최적화](optimizations.md) · [SIMD와 DFA 설계](simd-design.md) · [캐시 사용법과 무효화](cache.md) · [v3 인덱스 설계와 알고리즘](trigram-index-design.md) · [벤치마크](benchmarks.md)

## 설치

**macOS** (`arm64`, `amd64`), **Linux** (`amd64`, `arm64`), **Windows** (`amd64`, `arm64`)용 사전 빌드된 **`GOEXPERIMENT=simd`** 바이너리(SHA-256 체크섬 검증 포함)를 제공합니다. Go 툴체인 없이 바로 설치할 수 있습니다.

### Homebrew (macOS & Linux)

```sh
brew install ironpark/tap/ggrep
```

`gg` CLI, `man gg`, 그리고 bash/zsh/fish 셸 자동완성을 함께 설치합니다.

### macOS & Linux (설치 스크립트)

```sh
curl -fsSL https://raw.githubusercontent.com/ironpark/ggrep/main/scripts/install.sh | sh
```

기본적으로 `~/.local/bin`에 `gg`를 설치합니다. 환경 변수로 버전이나 경로를 지정할 수 있습니다:

```sh
# 특정 버전 고정 또는 설치 디렉터리 변경
curl -fsSL https://raw.githubusercontent.com/ironpark/ggrep/main/scripts/install.sh | GG_VERSION=v0.10.0 GG_INSTALL_DIR=/usr/local/bin sh
```

### Windows (PowerShell — x64 & ARM64)

```powershell
irm https://raw.githubusercontent.com/ironpark/ggrep/main/scripts/install.ps1 | iex
```

`%LOCALAPPDATA%\Programs\gg\bin`에 `gg.exe`를 설치하고 사용자 `PATH`에 추가합니다. 환경 변수로 커스터마이징할 수 있습니다:

```powershell
$env:GG_VERSION = "v0.10.0"; $env:GG_INSTALL_DIR = "$env:USERPROFILE\bin"; irm https://raw.githubusercontent.com/ironpark/ggrep/main/scripts/install.ps1 | iex
```

<details>
<summary><strong>소스에서 빌드 / <code>go install</code> (Go 1.27+)</strong></summary>

- 표준 `go build` / `go get`만으로 바로 빌드됩니다(순수 Go 폴백).
- **`GOEXPERIMENT=simd`**를 지정하면 하드웨어 **ARM64 NEON** / **AMD64 AVX2 / AVX-512** SIMD 가속이 활성화됩니다.

```bash
# $GOPATH/bin에 설치
GOEXPERIMENT=simd go install github.com/ironpark/ggrep/cmd/gg@latest

# 또는 저장소를 클론해 로컬 빌드
make build
# 또는: GOEXPERIMENT=simd go build -ldflags="-s -w" -o gg ./cmd/gg
```

</details>

### 드롭인 대체 도구로 사용하기 (`rg`, `grep`, `find`, `fd`)

`gg`는 멀티콜 `argv[0]` 디스패치(`rg`, `grep`, `egrep`, `fgrep`, `find`, `fd`)와 명시적 모드 플래그(`gg --grep`, `gg --find`, `gg --fd`)를 모두 지원합니다.

#### 방법 1: 내장 링크 매니저 (심링크 / Windows 하드링크)

`gg`가 있는 디렉터리 — 단 Homebrew 설치 시에는 `brew upgrade` 시 링크 깨짐/덮어쓰기를 막기 위해 **`~/.local/bin`**을 기본 경로로 사용합니다(`--link-dir=DIR` / `--link-*=DIR`로 변경 가능). `--force-link`(`--force-rg`)를 명시하지 않는 한 기존 바이너리를 덮어쓰지 않으며, `--unlink*`는 `gg`에 연결된 링크만 안전하게 제거합니다:

```sh
# 개별 도구 또는 콤마로 구분된 목록 링크
gg --link-rg                      # rg -> gg
gg --link-fd                      # fd -> gg
gg --link-grep                    # grep -> gg
gg --link-find                    # find -> gg
gg --link=rg,fd,grep,find         # 원하는 조합만 지정 (egrep, fgrep 지원)
gg --link-all                     # rg, grep, egrep, fgrep, find, fd -> gg

# PATH에 포함된 특정 디렉터리에 링크 생성 (예: ~/.local/bin 또는 /usr/local/bin)
gg --link-all --link-dir=~/.local/bin

# 현재 링크 상태 및 PATH 우선순위 확인
gg --link-status

# gg가 생성한 링크만 안전하게 되돌리기
gg --unlink-all                   # 또는: gg --unlink=grep,find / gg --unlink-rg

# 설치 스크립트 실행 시 rg 자동 링크
curl -fsSL https://raw.githubusercontent.com/ironpark/ggrep/main/scripts/install.sh | GG_LINK_RG=1 sh
# Windows PowerShell:
# $env:GG_LINK_RG = "1"; irm https://raw.githubusercontent.com/ironpark/ggrep/main/scripts/install.ps1 | iex
```

#### 방법 2: 인터랙티브 셸 Alias (`grep` / `find`에 권장)

`/usr/bin/grep`이나 `/usr/bin/find`에 의존하는 시스템 스크립트나 빌드 도구에는 영향을 주지 않고, 터미널에서 직접 입력할 때만 빠르게 쓰고 싶다면 `~/.zshrc` 또는 `~/.bashrc`에 alias를 추가하세요:

```sh
alias rg='gg'
alias grep='gg --grep'
alias egrep='gg --grep -E'
alias fgrep='gg --grep -F'
alias find='gg --find'
alias fd='gg --fd'

# 선택 사항: 캐시는 4개 모드 모두 기본 활성화됩니다. 필요 시 환경변수로 조정/비활성화하세요
# export GGREP_CACHE=0                       # 캐시 기본 비활성화
# export GGREP_CACHE_DIR=~/.cache/ggrep/v1   # macOS·Linux 기본값 (Windows: %LOCALAPPDATA%\ggrep\v1)
# export GGREP_CACHE_MAX_SIZE=1G             # LRU 상한 (예: 512M, 2G, unlimited; 기본 1G)
```

### 수동 다운로드 & 셸 자동완성

[GitHub Releases](https://github.com/ironpark/ggrep/releases)에서 아카이브와 `checksums.txt`를 직접 다운로드할 수 있습니다. `gg --generate`로 셸 자동완성과 man 페이지를 생성할 수 있습니다:

```sh
gg --generate complete-zsh  > ~/.zfunc/_gg      # zsh
gg --generate complete-bash > ~/.local/share/bash-completion/completions/gg
gg --generate complete-fish > ~/.config/fish/completions/gg.fish
gg --generate complete-powershell > gg.ps1      # PowerShell
gg --generate complete-nushell > gg.nu          # Nushell
```

## Go 라이브러리로 사용하기

Go 1.27+ 프로젝트에 `ggrep`을 추가합니다(`GOEXPERIMENT=simd`로 빌드/실행):

```bash
go get github.com/ironpark/ggrep
```

### 빠른 검색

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

	// .gitignore 준수, 숨김/바이너리 파일 제외 병렬 디렉터리 검색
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

### 재사용 가능한 동시성 안전 `Engine` & 스트리밍 콜백

```go
// 한 번 컴파일해 여러 고루틴에서 안전하게 재사용
eng, err := ggrep.Compile(`func [A-Za-z_]+\(`,
	ggrep.WithIgnoreCase(),
	ggrep.WithGlobs("*.go", "!*_test.go"),
)
if err != nil {
	log.Fatal(err)
}

// 조기 종료를 지원하는 스트리밍 결과 수신 (false 반환 시 중단)
err = eng.SearchFunc(ctx, []string{"."}, func(m ggrep.Match) bool {
	fmt.Printf("%s:%d: %s\n", m.Path, m.LineNumber, m.Line)
	return true
})

// 빠른 인메모리 SIMD/LazyDFA 헬퍼
found := eng.HasMatch(data)
count := eng.Count(data)
inMem := eng.SearchBytes(data)

// 내장 ripgrep 호환 CLI 실행
exitCode := ggrep.RunCLI([]string{"-n", "pattern", "./src"}, os.Stdin, os.Stdout, os.Stderr)
```

### 모든 `io/fs.FS` 검색 (`embed.FS`, `fstest.MapFS`, `zip.Reader`, `os.DirFS`)

```go
// .gitignore, glob, 타입 필터를 모두 적용해 임의의 io/fs.FS를 직접 검색
matches, err := ggrep.SearchFS(ctx, embeddedFS, "TODO|FIXME", nil,
	ggrep.WithTypes("go"),
	ggrep.WithSort("path", false),
)

// 또는 WithFS로 재사용 가능한 Engine에 fs.FS 바인딩
eng, err := ggrep.Compile("needle", ggrep.WithFS(zipReader))
matches, err = eng.Search(ctx)
```

### 영속 `mmap` 트라이그램 인덱스 (반복 검색 / AI 에이전트용)

```go
// 설정된 캐시 디렉터리에서 v3 인덱스 열기 또는 생성
idx, err := ggrep.OpenIndex(ctx, repoRoot,
	ggrep.WithRefreshMode(ggrep.RefreshStrict), // 또는 RefreshManual + idx.Invalidate(paths...)
)
if err != nil {
	log.Fatal(err)
}
defer idx.Close()

matches, err := idx.Search(ctx, "PM_RESUME", ggrep.WithTypes("c"))
subMatches, err := idx.SearchIn(ctx, `func\s+Compile`, []string{"internal/matcher"})
```

### Go 표준 `regexp` 패키지 드롭인 대체

`"regexp"` 임포트를 `"github.com/ironpark/ggrep/regexp"`로 바꾸면 SIMD `Memmem`/`Teddy`, `fastConcat`, AST 프리필터, 순수 Go 바이트 단위 Lazy DFA를 통해 `Match`, `Find*`, `FindAll*`, `ReplaceAll*`, `Split`을 가속합니다(표준 `regexp` 대비 1,000-체크 `homun` 차분 PBT로 검증됨):

```go
import "github.com/ironpark/ggrep/regexp"

re := regexp.MustCompile(`PANIC|FATAL|ERROR|CRASH`)
if re.Match(buf) {
	loc := re.FindIndex(buf)
	_ = loc
}
```

## CLI 사용법

`gg`는 `rg`의 드롭인 대체 도구입니다:

```bash
# .gitignore를 준수하며 숨김/바이너리 파일을 제외한 재귀 검색
gg "pattern"

# 대소문자 무시 및 스마트 케이스 검색
gg -i "unsafe.pointer"
gg -S "func main"

# 멀티 패턴 SIMD Teddy 검색
gg "TODO|FIXME|HACK"
gg -F -e "foo" -e "bar" -e "baz"

# 파일 타입 또는 glob 필터링
gg -t go "archsimd"
gg -g "*.rs" -g "!**/target/**" "fn main"

# 영속 mmap 트라이그램 인덱스 (기본 활성화, 콜드 스타트 시 백그라운드 빌드, 소규모 변경은 .idx.delta 증분 유지)
gg "PM_RESUME" ./linux
gg --trust-index "PM_RESUME" ./linux       # 매 실행 stat 검증 생략 (또는 GGREP_TRUST_INDEX=1)
gg --cache-rebuild "PM_RESUME" ./linux
# gg --cache-clear   # 캐시 디렉터리에 있는 모든 검색 루트의 캐시 삭제
gg --no-cache "init_task_struct" ./linux   # 또는 GGREP_CACHE=0

# 전후 문맥, 매치 개수, JSON Lines, 치환, 전략 디버그
gg -C 2 -n "Memmem"
gg -c "sync.Mutex"
gg --json "pattern" file.go
gg --debug "func [A-Za-z_]+\("
```

### 멀티콜 호환 모드 (`--grep`, `--find`, `--fd`)

`gg`는 동일한 SIMD/DFA 엔진과 병렬 워커를 공유하는 호환 모드를 내장하고 있습니다. 선두 모드 플래그로 직접 호출하거나 `grep`/`egrep`/`fgrep`, `find`, `fd`로 심링크하면 `argv[0]`에 따라 자동 실행됩니다:

```bash
# POSIX/GNU grep 모드 (기본 stdin, .gitignore 미적용 -r 재귀, BRE->ERE)
gg --grep -rn --include="*.go" --exclude-dir=vendor "func " ./src
gg --grep -rni "PM_RESUME" ./linux
echo "foo+bar" | gg --grep "foo+bar"

# POSIX/GNU find 모드 (표현식, -name/-type/-maxdepth/-size/-mtime/-prune/-exec/-delete)
gg --find . \( -name .git -o -name vendor \) -prune -o -type f -name "*.go" -print
gg --find ./linux -name "*.c" -type f
gg --find ./src -type f -size +10k -exec wc -l {} +

# 모던 fd 모드 (스마트 케이스 정규식, .gitignore 준수, 숨김 제외, -x/-X 플레이스홀더)
gg --fd "handler" -e go -t f -d 3
gg --fd -e c -t f . ./linux
gg --fd -e md "" . -x echo "{/.}" "{/}"
```

### 설정 파일

`gg`는 macOS·Linux의 `~/.config/ggrep/config`(`$XDG_CONFIG_HOME/ggrep/config` 설정 시 해당 경로) 또는 Windows의 `%APPDATA%\ggrep\config`에서 선택적 INI/TOML-lite 설정 파일을 읽습니다(`GGREP_CONFIG_PATH`로 경로 변경 가능). 우선순위는 `CLI 플래그 > 환경변수 > 설정 파일 > 기본값`입니다.

`gg`의 기본 모드(기본값: `rg`)를 바꾸려면 `gg --set-mode=grep`으로 설정 파일을 바로 갱신하거나, 설정 파일의 `mode`(`rg`, `grep`, `egrep`, `fgrep`, `find`, `fd`) 또는 `GGREP_MODE` 환경변수를 설정하세요. 선두 모드 플래그(`--rg`, `--grep`, `--egrep`, `--fgrep`, `--find`, `--fd`), 멀티콜 심링크(`rg`/`grep`/`find`/`fd`), 관리 명령(`--set-mode`, `--cache-clear`, `--link*`, `--unlink*`, `--generate`)은 항상 기본 모드보다 우선합니다. `--no-config`는 설정 파일의 `mode`, `[rg]`, `RIPGREP_CONFIG_PATH`, `[cache].enabled`를 건너뜁니다(인덱스는 `dir`과 `max_size`를 계속 읽을 수 있으며, 캐시를 끄려면 `--no-cache`를 사용하세요).

```ini
# `gg` 기본 CLI 모드: rg (기본값), grep, egrep, fgrep, find, fd
# GGREP_MODE=grep 환경변수로도 설정 가능하며, 1회성 전환은 `gg --rg ...` 사용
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

### `ripgrep` 호환성 참고 사항

`gg`는 `--pre`/`--pre-glob`, `--hyperlink-format`/`--hostname-bin`, `--line-buffered`, `--generate`(`man` 및 셸 자동완성), `--no-*` 부정 옵션을 포함해 `rg 16.0.0`의 모든 단축(42/42) 및 롱(108/108) 플래그를 파싱하며, `rg 16.0.0`과의 자동 바이트 동일성 테스트로 검증됩니다. 알려진 엔진 차이점:

- `-P` / `--pcre2` / `--auto-hybrid-regex`: CLI 호환을 위해 허용됩니다. `gg`는 기본적으로 선형 시간 SIMD + Lazy DFA + Go RE2 엔진을 사용하며, 역참조(`\1`–`\9`, `\k<name>`, `(?P=name)`), 전방탐색(`(?=...)`, `(?!...)`), 후방탐색(`(?<=...)`, `(?<!...)`), 아토믹 그룹(`(?>...)`)이 포함된 패턴은 SIMD 프리필터가 결합된 내장 무의존성 순수 Go VM으로 자동 실행합니다(`--pcre2-version`은 PCRE2 C 라이브러리 미포함을 보고합니다).
- `-E` / `--encoding`: `auto`(UTF-8 + 자동 UTF-16LE/BE BOM 감지), `none`, `utf-8`, `utf-16`, `utf-16le`, `utf-16be`, `latin1`(`iso-8859-1`), `windows-1252`(`cp1252`)를 지원합니다.

## 테스트 및 벤치마크 재현

```bash
# 단위 테스트, homun PBT, rg 대비 38개 바이트 동일성 테스트 실행
make test

# SIMD, matcher, Lazy DFA, ggrep/regexp 마이크로벤치마크 실행
make bench

# coregex, wasilibs/go-re2, grafana/regexp, regexp2, stdlib 대비 ggrep/regexp 비교 벤치마크
make bench-regexp-ecosystem

# 공식 ripgrep 벤치스위트 다운로드 및 실행 (ggrep vs rg)
make benchsuite-download
make benchsuite-all
```

## 라이선스

[MIT License](../LICENSE)에 따라 배포됩니다.
