//go:build windows

package searcher

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestWithFileBytesWindows(t *testing.T) {
	dir := t.TempDir()

	// Empty file
	emptyPath := filepath.Join(dir, "empty.txt")
	if err := os.WriteFile(emptyPath, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	var gotEmpty []byte
	if _, err := WithFileBytes(emptyPath, true, 0, false, nil, func(data []byte) bool {
		gotEmpty = append([]byte(nil), data...)
		return true
	}); err != nil {
		t.Fatalf("empty file error: %v", err)
	}
	if len(gotEmpty) != 0 {
		t.Fatalf("expected empty bytes, got %d", len(gotEmpty))
	}

	// Small file (< mmapThreshold) reuses scratch buffer
	smallData := []byte("hello windows scratch buffer\n")
	smallPath := filepath.Join(dir, "small.txt")
	if err := os.WriteFile(smallPath, smallData, 0o644); err != nil {
		t.Fatal(err)
	}
	scratch := make([]byte, 0, 128)
	ptr0 := &scratch[:1][0]
	var gotSmall []byte
	if _, err := WithFileBytes(smallPath, true, 0, false, &scratch, func(data []byte) bool {
		if &data[0] != ptr0 {
			t.Errorf("expected scratch buffer to be reused")
		}
		gotSmall = append([]byte(nil), data...)
		return true
	}); err != nil {
		t.Fatalf("small file error: %v", err)
	}
	if !bytes.Equal(gotSmall, smallData) {
		t.Fatalf("small mismatch: got %q want %q", gotSmall, smallData)
	}

	// Large file (>= mmapThreshold) works with both mmap=true and mmap=false, plus maxBytes
	largeData := bytes.Repeat([]byte("0123456789abcdef"), (mmapThreshold/16)+100)
	largePath := filepath.Join(dir, "large.txt")
	if err := os.WriteFile(largePath, largeData, 0o644); err != nil {
		t.Fatal(err)
	}
	for _, useMmap := range []bool{true, false} {
		var got []byte
		if _, err := WithFileBytes(largePath, useMmap, 0, false, &scratch, func(data []byte) bool {
			got = append([]byte(nil), data...)
			return true
		}); err != nil {
			t.Fatalf("large file (useMmap=%v) error: %v", useMmap, err)
		}
		if !bytes.Equal(got, largeData) {
			t.Fatalf("large mismatch (useMmap=%v): len got=%d want=%d", useMmap, len(got), len(largeData))
		}
	}

	// maxBytes cap on mmap path
	const capLen = mmapThreshold + 17
	var gotCap []byte
	if _, err := WithFileBytes(largePath, true, capLen, false, nil, func(data []byte) bool {
		gotCap = append([]byte(nil), data...)
		return true
	}); err != nil {
		t.Fatalf("capped mmap error: %v", err)
	}
	if !bytes.Equal(gotCap, largeData[:capLen]) {
		t.Fatalf("capped mismatch: len got=%d want=%d", len(gotCap), capLen)
	}

	// Verify file is unmapped & unlocked immediately after WithFileBytes returns
	renamed := filepath.Join(dir, "large_renamed.txt")
	if err := os.Rename(largePath, renamed); err != nil {
		t.Fatalf("expected mapped file to be unlocked after WithFileBytes return: %v", err)
	}

	// Directory path returns nil without error
	called := false
	if _, err := WithFileBytes(dir, true, 0, false, nil, func(data []byte) bool {
		called = true
		return true
	}); err != nil {
		t.Fatalf("dir error: %v", err)
	}
	if called {
		t.Fatalf("expected callback not to run for directory")
	}
}
