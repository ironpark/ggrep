package index

import (
	"cmp"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// DefaultMaxCacheBytes is the default global size cap (1 GiB) for LRU eviction
// across all ggrep index files stored in the same cache directory.
const DefaultMaxCacheBytes int64 = 1 << 30

const lruTouchInterval = 60 * time.Second

// cacheGroupKey maps any ggrep cache artifact filename to its logical base "<hash>.idx" key.
// Unrelated files in the directory return ("", false) and are never touched.
func cacheGroupKey(name string) (string, bool) {
	if strings.HasSuffix(name, ".idx.lock") {
		return strings.TrimSuffix(name, ".lock"), true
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
	if maxBytes < 0 {
		return 0, 0
	}
	if maxBytes == 0 {
		maxBytes = DefaultMaxCacheBytes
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
