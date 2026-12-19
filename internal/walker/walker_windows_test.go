//go:build windows

package walker

import (
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"sync"
	"syscall"
	"testing"
)

func setWinHidden(t *testing.T, path string) {
	t.Helper()
	p, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	attrs, err := syscall.GetFileAttributes(p)
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.SetFileAttributes(p, attrs|syscall.FILE_ATTRIBUTE_HIDDEN); err != nil {
		t.Fatal(err)
	}
}

func walkNames(cfg Config) []string {
	var mu sync.Mutex
	var out []string
	Walk(cfg, func(_ int, _, disp string) bool {
		mu.Lock()
		out = append(out, disp)
		mu.Unlock()
		return true
	})
	sort.Strings(out)
	return out
}

func TestWindowsHiddenAttributesAndJunction(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "root")
	target := filepath.Join(base, "target")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(target, 0o755); err != nil {
		t.Fatal(err)
	}

	write := func(p string) {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("needle\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	write(filepath.Join(root, "normal.txt"))
	hidFile := filepath.Join(root, "winhidden.txt")
	write(hidFile)
	setWinHidden(t, hidFile)

	hidDir := filepath.Join(root, "winhidden_dir")
	write(filepath.Join(hidDir, "inside.txt"))
	setWinHidden(t, hidDir)

	write(filepath.Join(root, ".dotfile.txt"))
	write(filepath.Join(target, "junc_file.txt"))

	junc := filepath.Join(root, "my_junction")
	if err := exec.Command("cmd", "/c", "mklink", "/J", junc, target).Run(); err != nil {
		t.Fatalf("mklink /J failed: %v", err)
	}
	t.Cleanup(func() { _ = os.Remove(junc) })

	rel := func(paths []string) []string {
		out := make([]string, len(paths))
		for i, p := range paths {
			r, err := filepath.Rel(root, p)
			if err != nil {
				t.Fatal(err)
			}
			out[i] = filepath.ToSlash(r)
		}
		sort.Strings(out)
		return out
	}
	assertEq := func(label string, got, want []string) {
		t.Helper()
		if len(got) != len(want) {
			t.Fatalf("%s: got %v, want %v", label, got, want)
		}
		for i := range got {
			if got[i] != want[i] {
				t.Fatalf("%s: got %v, want %v", label, got, want)
			}
		}
	}

	assertEq("default", rel(walkNames(Config{Paths: []string{root}, NoIgnore: true})),
		[]string{"normal.txt"})
	assertEq("hidden", rel(walkNames(Config{Paths: []string{root}, NoIgnore: true, Hidden: true})),
		[]string{".dotfile.txt", "normal.txt", "winhidden.txt", "winhidden_dir/inside.txt"})
	assertEq("follow", rel(walkNames(Config{Paths: []string{root}, NoIgnore: true, FollowSymlinks: true})),
		[]string{"my_junction/junc_file.txt", "normal.txt"})
	assertEq("hidden+follow", rel(walkNames(Config{Paths: []string{root}, NoIgnore: true, Hidden: true, FollowSymlinks: true})),
		[]string{".dotfile.txt", "my_junction/junc_file.txt", "normal.txt", "winhidden.txt", "winhidden_dir/inside.txt"})
}

func TestWindowsGetDeviceID(t *testing.T) {
	dir := t.TempDir()
	sub := filepath.Join(dir, "sub")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	dev1, ok1 := getDeviceID(dir, nil)
	dev2, ok2 := getDeviceID(sub, nil)
	if !ok1 || !ok2 || dev1 == 0 {
		t.Fatalf("expected valid volume serials, got (%x,%v) (%x,%v)", dev1, ok1, dev2, ok2)
	}
	if dev1 != dev2 {
		t.Fatalf("expected same volume serial for child dir: %x != %x", dev1, dev2)
	}
}
