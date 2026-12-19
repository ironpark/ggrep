package matcher

import (
	"os"
	"testing"
)

// Corpus benchmarks run against the ripgrep benchsuite files when present:
//
//	make benchsuite-download
//	GOEXPERIMENT=simd go test -run XXX -bench Corpus ./internal/matcher
//
// Only the first 256 MB is used so one iteration stays short.
const corpusDir = "../../benchsuite/data/subtitles/"

func loadCorpus(b *testing.B, name string) []byte {
	b.Helper()
	f, err := os.Open(corpusDir + name)
	if err != nil {
		b.Skipf("corpus %s not downloaded", name)
	}
	defer f.Close()
	buf := make([]byte, 256<<20)
	n, _ := f.Read(buf)
	buf = buf[:n]
	for len(buf) > 0 && buf[len(buf)-1] != '\n' {
		buf = buf[:len(buf)-1]
	}
	return buf
}

func benchCorpus(b *testing.B, corpus string, cfg Config) {
	data := loadCorpus(b, corpus)
	m, err := Compile(cfg)
	if err != nil {
		b.Fatal(err)
	}
	b.Logf("strategy=%s", m.StrategyName())
	b.SetBytes(int64(len(data)))
	b.ResetTimer()
	for b.Loop() {
		pos, lines := 0, 0
		for pos < len(data) {
			_, le, ok := m.FindNextMatchingLine(data, pos)
			if !ok {
				break
			}
			lines++
			pos = le + 1
		}
		_ = lines
	}
}

const noLiteral = `\w{5}\s+\w{5}\s+\w{5}\s+\w{5}\s+\w{5}\s+\w{5}\s+\w{5}`

func BenchmarkCorpusEnNoLiteral(b *testing.B) {
	benchCorpus(b, "en.sample.txt", Config{Patterns: []string{noLiteral}})
}

func BenchmarkCorpusEnNoLiteralASCII(b *testing.B) {
	benchCorpus(b, "en.sample.txt", Config{Patterns: []string{`(?-u)` + noLiteral}})
}

func BenchmarkCorpusRuNoLiteral(b *testing.B) {
	benchCorpus(b, "ru.txt", Config{Patterns: []string{noLiteral}})
}

func BenchmarkCorpusRuAlternateCasei(b *testing.B) {
	benchCorpus(b, "ru.txt", Config{IgnoreCase: true, Patterns: []string{
		"Шерлок Холмс|Джон Уотсон|Ирен Адлер|инспектор Лестрейд|профессор Мориарти"}})
}

func BenchmarkCorpusEnAlternateCasei(b *testing.B) {
	benchCorpus(b, "en.sample.txt", Config{IgnoreCase: true, Patterns: []string{
		"Sherlock Holmes|John Watson|Irene Adler|Inspector Lestrade|Professor Moriarty"}})
}
