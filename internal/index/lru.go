package index

import (
	"cmp"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	// EnvCacheDir overrides the default repository-external cache directory.
	EnvCacheDir = "GGREP_CACHE_DIR"
	// EnvCacheMaxSize overrides the global LRU cache size cap (e.g. "512M", "2G", "unlimited").
	EnvCacheMaxSize = "GGREP_CACHE_MAX_SIZE"
)

// DefaultMaxCacheBytes is the default global size cap (1 GiB) for LRU eviction
// across all ggrep index files stored in the same cache directory.
const DefaultMaxCacheBytes int64 = 1 << 30

const lruTouchInterval = 60 * time.Second

// ParseCacheSize parses a human-readable cache size limit for GGREP_CACHE_MAX_SIZE.
//   - "" or "0" returns 0 (use DefaultMaxCacheBytes).
//   - "-1", "off", "none", "unlimited", "disable", "disabled" returns -1 (disable eviction).
//   - Plain integers are bytes; B, K/KB/KiB, M/MB/MiB, G/GB/GiB, T/TB/TiB use 1024-based units.
func ParseCacheSize(s string) (int64, error) {
	raw := strings.TrimSpace(s)
	low := strings.ToLower(raw)
	switch low {
	case "", "0":
		return 0, nil
	case "-1", "off", "none", "unlimited", "disable", "disabled":
		return -1, nil
	}

	numStr := low
	mult := int64(1)
	suffixes := []struct {
		sfx  string
		mult int64
	}{
		{"tib", 1 << 40}, {"gib", 1 << 30}, {"mib", 1 << 20}, {"kib", 1 << 10},
		{"tb", 1 << 40}, {"gb", 1 << 30}, {"mb", 1 << 20}, {"kb", 1 << 10},
		{"t", 1 << 40}, {"g", 1 << 30}, {"m", 1 << 20}, {"k", 1 << 10},
		{"b", 1},
	}
	for _, item := range suffixes {
		if strings.HasSuffix(low, item.sfx) {
			numStr = strings.TrimSpace(strings.TrimSuffix(low, item.sfx))
			mult = item.mult
			break
		}
	}
	n, err := strconv.ParseInt(numStr, 10, 64)
	if err != nil || n < 0 {
		return 0, fmt.Errorf("invalid %s value %q", EnvCacheMaxSize, raw)
	}
	if n == 0 {
		return 0, nil
	}
	if n > math.MaxInt64/mult {
		return 0, fmt.Errorf("%s value %q overflows int64", EnvCacheMaxSize, raw)
	}
	return n * mult, nil
}

func resolveMaxCacheBytes(maxBytes int64) int64 {
	if maxBytes != 0 {
		return maxBytes
	}
	if v := strings.TrimSpace(os.Getenv(EnvCacheMaxSize)); v != "" {
		if parsed, err := ParseCacheSize(v); err == nil && parsed != 0 {
			return parsed
		}
	}
	if cfg := LoadConfig(); cfg.Cache.MaxSize != 0 {
		return cfg.Cache.MaxSize
	}
	return DefaultMaxCacheBytes
}

// cacheGroupKey maps any ggrep cache artifact filename to its logical base "<hash>.idx" key.
// Unrelated files in the directory return ("", false) and are never touched.
func cacheGroupKey(name string) (string, bool) {
	if strings.HasSuffix(name, ".idx.bg.lock") {
		return strings.TrimSuffix(name, ".bg.lock"), true
	}
	if strings.HasSuffix(name, ".idx.lock") {
		return strings.TrimSuffix(name, ".lock"), true
	}
	if strings.HasSuffix(name, ".idx.delta") {
		return strings.TrimSuffix(name, ".delta"), true
	}
	if strings.HasSuffix(name, ".idx.head") {
		return strings.TrimSuffix(name, ".head"), true
	}
	if idx := strings.Index(name, ".idx.g"); idx > 0 && strings.HasSuffix(name, ".idx") {
		return name[:idx+4], true
	}
	if strings.HasSuffix(name, ".idx") {
		return name, true
	}
	return "", false
}

// touchIndexLRU bumps the sidecar .lock file's mtime when an index is opened,
// avoiding mutations to the mapped .idx file itself and throttling updates to once per minute.
func touchIndexLRU(indexPath string) {
	lockPath := indexPath + ".lock"
	fi, err := os.Stat(lockPath)
	if err != nil {
		return
	}
	now := time.Now()
	if now.Sub(fi.ModTime()) >= lruTouchInterval {
		_ = os.Chtimes(lockPath, now, now)
	}
}

type cacheGroup struct {
	key      string
	files    []string // data files (.idx, .idx.head, .idx.g*.idx)
	lockFile string   // optional .idx.lock filename
	bytes    int64
	lastUsed time.Time
}

// evictCacheLRU enforces a global byte cap on ggrep index files inside cacheDir,
// removing the least-recently-used index groups while never evicting keepIndexPath
// or any index currently locked by another writer.
func evictCacheLRU(cacheDir, keepIndexPath string, maxBytes int64) (evicted int, freedBytes int64) {
	maxBytes = resolveMaxCacheBytes(maxBytes)
	if maxBytes < 0 {
		return 0, 0
	}

	ents, err := os.ReadDir(cacheDir)
	if err != nil {
		return 0, 0
	}

	groups := make(map[string]*cacheGroup)
	var totalBytes int64

	for _, e := range ents {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		key, ok := cacheGroupKey(name)
		if !ok {
			continue
		}
		fi, ierr := e.Info()
		if ierr != nil {
			continue
		}
		g := groups[key]
		if g == nil {
			g = &cacheGroup{key: key}
			groups[key] = g
		}
		sz := fi.Size()
		g.bytes += sz
		totalBytes += sz
		if mt := fi.ModTime(); mt.After(g.lastUsed) {
			g.lastUsed = mt
		}
		if strings.HasSuffix(name, ".idx.lock") {
			g.lockFile = name
		} else {
			g.files = append(g.files, name)
		}
	}

	if totalBytes <= maxBytes {
		return 0, 0
	}

	keepKey := filepath.Base(keepIndexPath)
	candidates := make([]*cacheGroup, 0, len(groups))
	for key, g := range groups {
		if key == keepKey {
			continue
		}
		candidates = append(candidates, g)
	}
	slices.SortFunc(candidates, func(a, b *cacheGroup) int {
		if !a.lastUsed.Equal(b.lastUsed) {
			if a.lastUsed.Before(b.lastUsed) {
				return -1
			}
			return 1
		}
		return cmp.Compare(a.key, b.key)
	})

	for _, g := range candidates {
		if totalBytes <= maxBytes {
			break
		}
		lockPath := filepath.Join(cacheDir, g.key+".lock")
		lk, locked, lerr := acquireFileLock(lockPath, true)
		if lerr != nil || !locked {
			continue
		}
		bgLockPath := filepath.Join(cacheDir, g.key+".bg.lock")
		if _, statErr := os.Stat(bgLockPath); statErr == nil {
			bglk, bglocked, bglerr := acquireFileLock(bgLockPath, true)
			if bglerr != nil || !bglocked {
				lk.Unlock()
				continue
			}
			bglk.Unlock()
		}

		allRemoved := true
		var groupFreed int64
		// Remove .head pointer first so readers stop resolving old generations on Windows.
		for _, fname := range g.files {
			if !strings.HasSuffix(fname, ".idx.head") {
				continue
			}
			p := filepath.Join(cacheDir, fname)
			var sz int64
			if fi, serr := os.Stat(p); serr == nil {
				sz = fi.Size()
			}
			if err := os.Remove(p); err == nil || os.IsNotExist(err) {
				groupFreed += sz
			} else {
				allRemoved = false
			}
		}
		for _, fname := range g.files {
			if strings.HasSuffix(fname, ".idx.head") {
				continue
			}
			p := filepath.Join(cacheDir, fname)
			var sz int64
			if fi, serr := os.Stat(p); serr == nil {
				sz = fi.Size()
			}
			if err := os.Remove(p); err == nil || os.IsNotExist(err) {
				groupFreed += sz
			} else {
				allRemoved = false
			}
		}

		lk.Unlock()
		if allRemoved {
			_ = os.Remove(lockPath)
			evicted++
		}
		totalBytes -= groupFreed
		freedBytes += groupFreed
	}
	return evicted, freedBytes
}
