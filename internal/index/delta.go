package index

import (
	"bytes"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"
)

const (
	deltaMagic      = "GGRPDLT\x00"
	deltaVersion    = uint32(1)
	deltaHeaderSize = 84
)

var errDeltaInvalid = errors.New("ggrep: invalid or stale delta segment")

type deltaEntry struct {
	RelPath string
	Meta    fileMeta
	Flags   uint32
}

type deltaDir struct {
	RelPath string
	Meta    fileMeta
	Deleted bool
}

// deltaSegment is a compact, immutable, CRC32C-verified on-disk sidecar (.idx.delta)
// tied to a specific base .idx (BaseScopeHash, BaseBuiltAtUnixNs). It records
// tombstoned base FileIDs, updated/new/deleted directory metadata, and trigram postings
// for modified and newly added files, avoiding full index rebuilds when a small fraction
// of a repository changes.
type deltaSegment struct {
	baseScopeHash  [32]byte
	baseBuiltAtNs  int64
	builtAtNs      int64
	tombstones     map[uint32]struct{}
	entries        []deltaEntry
	pathToID       map[string]uint32
	dirs           []deltaDir
	dirByPath      map[string]deltaDir
	trigrams       map[uint32][]uint32
	unindexedIDs   []uint32
	binaryIDs      []uint32
	specialFoldIDs []uint32
}

func newDeltaSegment(baseScopeHash [32]byte, baseBuiltAtNs, builtAtNs int64, tombstones map[uint32]struct{}, entries []deltaEntry, dirs []deltaDir, trigrams map[uint32][]uint32) *deltaSegment {
	seg := &deltaSegment{
		baseScopeHash: baseScopeHash,
		baseBuiltAtNs: baseBuiltAtNs,
		builtAtNs:     builtAtNs,
		tombstones:    tombstones,
		entries:       entries,
		pathToID:      make(map[string]uint32, len(entries)),
		dirs:          dirs,
		dirByPath:     make(map[string]deltaDir, len(dirs)),
		trigrams:      trigrams,
	}
	if seg.tombstones == nil {
		seg.tombstones = make(map[uint32]struct{})
	}
	if seg.trigrams == nil {
		seg.trigrams = make(map[uint32][]uint32)
	}
	for _, d := range dirs {
		seg.dirByPath[d.RelPath] = d
	}
	for i, e := range entries {
		id := uint32(i)
		seg.pathToID[e.RelPath] = id
		if (e.Flags & FlagUnindexed) != 0 {
			seg.unindexedIDs = append(seg.unindexedIDs, id)
		}
		if (e.Flags & FlagBinary) != 0 {
			seg.binaryIDs = append(seg.binaryIDs, id)
		}
		if (e.Flags & FlagSpecialFold) != 0 {
			seg.specialFoldIDs = append(seg.specialFoldIDs, id)
		}
	}
	return seg
}

func (d *deltaSegment) totalChanges() int {
	if d == nil {
		return 0
	}
	return len(d.entries) + len(d.tombstones)
}

func (d *deltaSegment) isEmpty() bool {
	return d == nil || (len(d.entries) == 0 && len(d.tombstones) == 0 && len(d.dirs) == 0)
}

func loadDeltaSegment(deltaPath string, scopeHash [32]byte, baseBuiltAtNs int64) (*deltaSegment, error) {
	data, err := os.ReadFile(deltaPath)
	if err != nil {
		return nil, err
	}
	if len(data) < deltaHeaderSize {
		return nil, errDeltaInvalid
	}
	if string(data[:8]) != deltaMagic {
		return nil, errDeltaInvalid
	}
	ver := binary.LittleEndian.Uint32(data[8:12])
	if ver != deltaVersion {
		return nil, errDeltaInvalid
	}
	wantHdrCRC := binary.LittleEndian.Uint32(data[80:84])
	if crc32.Checksum(data[:80], crc32cTable) != wantHdrCRC {
		return nil, errDeltaInvalid
	}
	var gotScope [32]byte
	copy(gotScope[:], data[12:44])
	if gotScope != scopeHash {
		return nil, errDeltaInvalid
	}
	gotBaseBuilt := int64(binary.LittleEndian.Uint64(data[44:52]))
	if gotBaseBuilt != baseBuiltAtNs {
		return nil, errDeltaInvalid
	}
	builtAtNs := int64(binary.LittleEndian.Uint64(data[52:60]))
	tombCount := int(binary.LittleEndian.Uint32(data[60:64]))
	entryCount := int(binary.LittleEndian.Uint32(data[64:68]))
	triCount := int(binary.LittleEndian.Uint32(data[68:72]))
	dirCount := int(binary.LittleEndian.Uint32(data[72:76]))
	wantPayloadCRC := binary.LittleEndian.Uint32(data[76:80])

	payload := data[deltaHeaderSize:]
	if crc32.Checksum(payload, crc32cTable) != wantPayloadCRC {
		return nil, errDeltaInvalid
	}

	off := 0
	// 1. Tombstones
	if tombCount < 0 || off+tombCount*4 > len(payload) {
		return nil, errDeltaInvalid
	}
	tombstones := make(map[uint32]struct{}, tombCount)
	for range tombCount {
		id := binary.LittleEndian.Uint32(payload[off : off+4])
		off += 4
		tombstones[id] = struct{}{}
	}

	// 2. Entries
	entries := make([]deltaEntry, 0, entryCount)
	for range entryCount {
		if off+4 > len(payload) {
			return nil, errDeltaInvalid
		}
		pLen := int(binary.LittleEndian.Uint32(payload[off : off+4]))
		off += 4
		if pLen < 0 || off+pLen+44 > len(payload) {
			return nil, errDeltaInvalid
		}
		rel := string(payload[off : off+pLen])
		off += pLen
		meta := fileMeta{
			Size:    int64(binary.LittleEndian.Uint64(payload[off : off+8])),
			MtimeNs: int64(binary.LittleEndian.Uint64(payload[off+8 : off+16])),
			CtimeNs: int64(binary.LittleEndian.Uint64(payload[off+16 : off+24])),
			Dev:     binary.LittleEndian.Uint64(payload[off+24 : off+32]),
			Ino:     binary.LittleEndian.Uint64(payload[off+32 : off+40]),
		}
		flags := binary.LittleEndian.Uint32(payload[off+40 : off+44])
		off += 44
		entries = append(entries, deltaEntry{
			RelPath: rel,
			Meta:    meta,
			Flags:   flags,
		})
	}

	// 3. Trigram postings (delta-varint)
	trigrams := make(map[uint32][]uint32, triCount)
	for range triCount {
		if off+8 > len(payload) {
			return nil, errDeltaInvalid
		}
		tri := binary.LittleEndian.Uint32(payload[off : off+4])
		freq := int(binary.LittleEndian.Uint32(payload[off+4 : off+8]))
		off += 8
		if freq <= 0 || freq > entryCount {
			return nil, errDeltaInvalid
		}
		ids := make([]uint32, 0, freq)
		var prev uint32
		for j := range freq {
			v, n := binary.Uvarint(payload[off:])
			if n <= 0 {
				return nil, errDeltaInvalid
			}
			off += n
			var cur uint32
			if j == 0 {
				cur = uint32(v)
			} else {
				cur = prev + uint32(v)
			}
			if int(cur) >= entryCount {
				return nil, errDeltaInvalid
			}
			ids = append(ids, cur)
			prev = cur
		}
		trigrams[tri] = ids
	}

	// 4. Directory metadata overrides / tombstones
	dirs := make([]deltaDir, 0, dirCount)
	for range dirCount {
		if off+4 > len(payload) {
			return nil, errDeltaInvalid
		}
		pLen := int(binary.LittleEndian.Uint32(payload[off : off+4]))
		off += 4
		if pLen < 0 || off+pLen+33 > len(payload) {
			return nil, errDeltaInvalid
		}
		rel := string(payload[off : off+pLen])
		off += pLen
		meta := fileMeta{
			MtimeNs: int64(binary.LittleEndian.Uint64(payload[off : off+8])),
			CtimeNs: int64(binary.LittleEndian.Uint64(payload[off+8 : off+16])),
			Dev:     binary.LittleEndian.Uint64(payload[off+16 : off+24]),
			Ino:     binary.LittleEndian.Uint64(payload[off+24 : off+32]),
			IsDir:   true,
		}
		deleted := payload[off+32] != 0
		off += 33
		dirs = append(dirs, deltaDir{
			RelPath: rel,
			Meta:    meta,
			Deleted: deleted,
		})
	}

	if off != len(payload) {
		return nil, errDeltaInvalid
	}
	return newDeltaSegment(scopeHash, baseBuiltAtNs, builtAtNs, tombstones, entries, dirs, trigrams), nil
}

func writeDeltaSegment(deltaPath string, seg *deltaSegment) error {
	if seg == nil || seg.isEmpty() {
		_ = os.Remove(deltaPath)
		return nil
	}

	var payload bytes.Buffer

	// 1. Sorted tombstones
	tombs := make([]uint32, 0, len(seg.tombstones))
	for id := range seg.tombstones {
		tombs = append(tombs, id)
	}
	slices.Sort(tombs)
	var u4 [4]byte
	var u8 [8]byte
	for _, id := range tombs {
		binary.LittleEndian.PutUint32(u4[:], id)
		payload.Write(u4[:])
	}

	// 2. Entries (already sorted by RelPath)
	for _, e := range seg.entries {
		binary.LittleEndian.PutUint32(u4[:], uint32(len(e.RelPath)))
		payload.Write(u4[:])
		payload.WriteString(e.RelPath)
		binary.LittleEndian.PutUint64(u8[:], uint64(e.Meta.Size))
		payload.Write(u8[:])
		binary.LittleEndian.PutUint64(u8[:], uint64(e.Meta.MtimeNs))
		payload.Write(u8[:])
		binary.LittleEndian.PutUint64(u8[:], uint64(e.Meta.CtimeNs))
		payload.Write(u8[:])
		binary.LittleEndian.PutUint64(u8[:], e.Meta.Dev)
		payload.Write(u8[:])
		binary.LittleEndian.PutUint64(u8[:], e.Meta.Ino)
		payload.Write(u8[:])
		binary.LittleEndian.PutUint32(u4[:], e.Flags)
		payload.Write(u4[:])
	}

	// 3. Sorted trigrams + delta-varint postings
	tris := make([]uint32, 0, len(seg.trigrams))
	for tri, ids := range seg.trigrams {
		if len(ids) > 0 {
			tris = append(tris, tri)
		}
	}
	slices.Sort(tris)
	var vbuf [binary.MaxVarintLen64]byte
	for _, tri := range tris {
		ids := seg.trigrams[tri]
		binary.LittleEndian.PutUint32(u4[:], tri)
		payload.Write(u4[:])
		binary.LittleEndian.PutUint32(u4[:], uint32(len(ids)))
		payload.Write(u4[:])
		var prev uint32
		for j, id := range ids {
			var d uint64
			if j == 0 {
				d = uint64(id)
			} else {
				d = uint64(id - prev)
			}
			n := binary.PutUvarint(vbuf[:], d)
			payload.Write(vbuf[:n])
			prev = id
		}
	}

	// 4. Sorted directory metadata overrides / tombstones
	for _, d := range seg.dirs {
		binary.LittleEndian.PutUint32(u4[:], uint32(len(d.RelPath)))
		payload.Write(u4[:])
		payload.WriteString(d.RelPath)
		binary.LittleEndian.PutUint64(u8[:], uint64(d.Meta.MtimeNs))
		payload.Write(u8[:])
		binary.LittleEndian.PutUint64(u8[:], uint64(d.Meta.CtimeNs))
		payload.Write(u8[:])
		binary.LittleEndian.PutUint64(u8[:], d.Meta.Dev)
		payload.Write(u8[:])
		binary.LittleEndian.PutUint64(u8[:], d.Meta.Ino)
		payload.Write(u8[:])
		if d.Deleted {
			payload.WriteByte(1)
		} else {
			payload.WriteByte(0)
		}
	}

	payloadBytes := payload.Bytes()
	var hdr [deltaHeaderSize]byte
	copy(hdr[0:8], deltaMagic)
	binary.LittleEndian.PutUint32(hdr[8:12], deltaVersion)
	copy(hdr[12:44], seg.baseScopeHash[:])
	binary.LittleEndian.PutUint64(hdr[44:52], uint64(seg.baseBuiltAtNs))
	binary.LittleEndian.PutUint64(hdr[52:60], uint64(seg.builtAtNs))
	binary.LittleEndian.PutUint32(hdr[60:64], uint32(len(tombs)))
	binary.LittleEndian.PutUint32(hdr[64:68], uint32(len(seg.entries)))
	binary.LittleEndian.PutUint32(hdr[68:72], uint32(len(tris)))
	binary.LittleEndian.PutUint32(hdr[72:76], uint32(len(seg.dirs)))
	binary.LittleEndian.PutUint32(hdr[76:80], crc32.Checksum(payloadBytes, crc32cTable))
	binary.LittleEndian.PutUint32(hdr[80:84], crc32.Checksum(hdr[:80], crc32cTable))

	dir := filepath.Dir(deltaPath)
	tmp, err := os.CreateTemp(dir, ".ggrep-delta-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := tmp.Write(hdr[:]); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(payloadBytes); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	_ = os.Chmod(tmpPath, 0o600)
	if err := os.Rename(tmpPath, deltaPath); err != nil {
		return err
	}
	cleanup = false
	return nil
}

// buildMergedDeltaSegment carries forward unchanged entries from oldDelta (without
// re-reading them from disk) and indexes only the newly added/modified paths in indexPaths.
func buildMergedDeltaSegment(
	absRoot string,
	baseScopeHash [32]byte,
	baseBuiltAtNs int64,
	maxTri int,
	maxFileSize int64,
	tombstones map[uint32]struct{},
	oldDelta *deltaSegment,
	dropDeltaIDs map[uint32]struct{},
	indexPaths []string,
	updatedDirs []string,
	deletedDirs []string,
	hasBaseDir func(rel string) bool,
) *deltaSegment {
	if maxTri <= 0 {
		maxTri = defaultMaxTrigramsPerFile
	}
	builtAt := time.Now().UnixNano()

	type entryWithTris struct {
		entry deltaEntry
		tris  []uint32
	}

	// Deduplicate indexPaths and track which paths are being re-indexed.
	reindexSet := make(map[string]struct{}, len(indexPaths))
	uniqueIndexPaths := make([]string, 0, len(indexPaths))
	for _, p := range indexPaths {
		if p == "" || p == "." {
			continue
		}
		if _, dup := reindexSet[p]; dup {
			continue
		}
		reindexSet[p] = struct{}{}
		uniqueIndexPaths = append(uniqueIndexPaths, p)
	}

	var combined []entryWithTris

	// 1. Carry forward surviving entries from oldDelta in memory (zero disk reads).
	if oldDelta != nil && len(oldDelta.entries) > 0 {
		oldTrisByID := make([][]uint32, len(oldDelta.entries))
		for tri, ids := range oldDelta.trigrams {
			for _, id := range ids {
				if int(id) < len(oldTrisByID) {
					oldTrisByID[id] = append(oldTrisByID[id], tri)
				}
			}
		}
		for i, e := range oldDelta.entries {
			id := uint32(i)
			if _, drop := dropDeltaIDs[id]; drop {
				continue
			}
			if _, re := reindexSet[e.RelPath]; re {
				continue
			}
			combined = append(combined, entryWithTris{
				entry: e,
				tris:  oldTrisByID[i],
			})
		}
	}

	// 2. Read & extract trigrams ONLY for newly modified/added files.
	if len(uniqueIndexPaths) > 0 {
		seen := newFlatTriSet(max(maxTri*2, 4096))
		localTris := make([]uint32, 0, 1024)
		var readBuf bytes.Buffer
		for _, rel := range uniqueIndexPaths {
			disk := filepath.Join(absRoot, filepath.FromSlash(rel))
			data, meta, flags, ok := readFileStable(disk, maxFileSize, builtAt, &readBuf)
			if !ok {
				// File deleted or disappeared concurrently; skip if non-existent, else mark unindexed.
				if _, lerr := os.Lstat(disk); os.IsNotExist(lerr) {
					continue
				}
				combined = append(combined, entryWithTris{
					entry: deltaEntry{RelPath: rel, Meta: meta, Flags: flags | FlagUnindexed | FlagRacyClean},
				})
				continue
			}
			var tris []uint32
			if (flags & (FlagBinary | FlagUnindexed)) == 0 && len(data) >= 3 {
				var specialFold, exceeded bool
				localTris, specialFold, exceeded = extractFileTrigrams(data, maxTri, seen, localTris)
				if specialFold {
					flags |= FlagSpecialFold
				}
				if exceeded {
					flags |= FlagUnindexed
				} else if len(localTris) > 0 {
					tris = append([]uint32(nil), localTris...)
				}
			}
			combined = append(combined, entryWithTris{
				entry: deltaEntry{RelPath: rel, Meta: meta, Flags: flags},
				tris:  tris,
			})
		}
	}

	sort.Slice(combined, func(i, j int) bool {
		return combined[i].entry.RelPath < combined[j].entry.RelPath
	})

	entries := make([]deltaEntry, len(combined))
	trigrams := make(map[uint32][]uint32)
	for i, item := range combined {
		entries[i] = item.entry
		fid := uint32(i)
		for _, tri := range item.tris {
			trigrams[tri] = append(trigrams[tri], fid)
		}
	}

	// 3. Merge directory metadata overrides & tombstones.
	dirMap := make(map[string]deltaDir)
	if oldDelta != nil {
		for _, d := range oldDelta.dirs {
			dirMap[d.RelPath] = d
		}
	}
	for _, dd := range deletedDirs {
		if dd == "" {
			dd = "."
		}
		prefix := dd + "/"
		if dd == "." {
			prefix = ""
		}
		for k := range dirMap {
			if k == dd || prefix == "" || strings.HasPrefix(k, prefix) {
				if hasBaseDir != nil && hasBaseDir(k) {
					dirMap[k] = deltaDir{RelPath: k, Deleted: true}
				} else {
					delete(dirMap, k)
				}
			}
		}
		if hasBaseDir != nil && hasBaseDir(dd) {
			dirMap[dd] = deltaDir{RelPath: dd, Deleted: true}
		}
	}
	for _, ud := range updatedDirs {
		if ud == "" {
			ud = "."
		}
		disk := absRoot
		if ud != "." {
			disk = filepath.Join(absRoot, filepath.FromSlash(ud))
		}
		if m, ok := lstatFast(disk); ok && m.IsDir {
			dirMap[ud] = deltaDir{RelPath: ud, Meta: m, Deleted: false}
		} else if hasBaseDir != nil && hasBaseDir(ud) {
			dirMap[ud] = deltaDir{RelPath: ud, Deleted: true}
		} else {
			delete(dirMap, ud)
		}
	}
	dirs := make([]deltaDir, 0, len(dirMap))
	for _, d := range dirMap {
		dirs = append(dirs, d)
	}
	sort.Slice(dirs, func(i, j int) bool {
		return dirs[i].RelPath < dirs[j].RelPath
	})

	tombsCopy := make(map[uint32]struct{}, len(tombstones))
	for id := range tombstones {
		tombsCopy[id] = struct{}{}
	}
	return newDeltaSegment(baseScopeHash, baseBuiltAtNs, builtAt, tombsCopy, entries, dirs, trigrams)
}

// evaluateDeltaQuery evaluates q against a deltaSegment's inverted trigram map.
// Returns (matchedDeltaIDs, pruned). When pruned is false, all delta entries are candidates.
func evaluateDeltaQuery(seg *deltaSegment, q *Query) ([]uint32, bool) {
	if seg == nil || len(seg.entries) == 0 {
		return nil, true
	}
	if q == nil || q.op == qAll {
		return nil, false
	}
	switch q.op {
	case qNone:
		return nil, true
	case qTri:
		ids := seg.trigrams[q.tri]
		if len(ids) == 0 {
			return nil, true
		}
		out := make([]uint32, len(ids))
		copy(out, ids)
		return out, true
	case qAnd:
		var cur []uint32
		hasCur := false
		for _, sub := range q.subs {
			subIDs, subPruned := evaluateDeltaQuery(seg, sub)
			if !subPruned {
				continue
			}
			if len(subIDs) == 0 {
				return nil, true
			}
			if !hasCur {
				cur = subIDs
				hasCur = true
			} else {
				cur = intersectSorted(cur, subIDs)
				if len(cur) == 0 {
					return nil, true
				}
			}
		}
		if !hasCur {
			return nil, false
		}
		return cur, true
	case qOr:
		var cur []uint32
		for _, sub := range q.subs {
			subIDs, subPruned := evaluateDeltaQuery(seg, sub)
			if !subPruned {
				return nil, false
			}
			if len(subIDs) > 0 {
				cur = unionSorted(cur, subIDs)
			}
		}
		return cur, true
	default:
		return nil, false
	}
}
