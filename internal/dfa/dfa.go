package dfa

import (
	"regexp/syntax"
	"slices"
	"sync"
	"unsafe"

	"github.com/ironpark/ggrep/internal/simdsearch"
)

// State IDs are byte offsets into a transition-table column: sid = stateIdx * 8.
// The transition table is class-major: trans[cls*colCap + stateIdx]. For each input
// byte the column address base + colOff[byte] does not depend on the current state,
// so it is computed off the critical path, and the state-to-state dependency chain
// is a single register-offset load per byte (LDR next, [column, sid]).
//
// The first three states are absorbing sentinels, so the 4x-unrolled loop can run
// branch-free and check for them once per 4 bytes:
//
//	sid 0  = stateUnknown (transition not computed yet; zeroed memory)
//	sid 8  = stateMatch
//	sid 16 = stateDead
//	sid 24 = startState; real states follow
const (
	defaultMaxStates = 4096
	initialColCap    = 64
	sidShift         = 3

	stateUnknown uint64 = 0
	stateMatch   uint64 = 1 << sidShift
	stateDead    uint64 = 2 << sidShift
	startState   uint64 = 3 << sidShift
)

// LazyDFA is an immutable, thread-safe compiled byte-level NFA ready for
// on-demand Lazy DFA execution via per-worker Cache instances.
type LazyDFA struct {
	nfa          *byteNFA
	classRep     [256]byte
	startClosure []uint32
	cachePool    sync.Pool
}

// Cache holds mutable Lazy DFA transition tables for a single worker goroutine (zero lock contention).
type Cache struct {
	dfa      *LazyDFA
	trans    []uint64     // class-major: trans[cls*colCap + stateIdx] = next sid
	colCap   uint32       // states per column; grows by doubling up to defaultMaxStates
	colOff   [256]uintptr // byte -> byte offset of its class column (cls*colCap*8)
	endMatch []bool       // indexed by stateIdx
	numState uint32       // next free state index
	flushes  int

	// Arena for storing NFA state sets per DFA state
	setArena []uint32
	setOffs  []uint32 // offset in setArena for stateIdx
	setLens  []uint32 // length in setArena for stateIdx
	stateMap map[uint64][]uint32

	// Reusable scratch buffers for zero-alloc subset construction
	seen    []uint32
	gen     uint32
	stack   []uint32
	nextSet []uint32

	// Shift-DFA accelerator for the hot states (shift.go); nil when unused.
	accel    *shiftAccel
	accelOff bool // profiling or the escape rate ruled the accelerator out
}

// Compile compiles a parsed syntax.Regexp into a byte-level LazyDFA.
// Returns ErrUnsupported if the pattern cannot be represented cleanly by the Lazy DFA.
func Compile(re *syntax.Regexp, lineTerm byte) (*LazyDFA, error) {
	nfa, err := compileByteNFA(re, lineTerm)
	if err != nil {
		return nil, err
	}

	var rep [256]byte
	var haveRep [256]bool
	for b := range 256 {
		c := nfa.classes.table[b]
		if !haveRep[c] {
			haveRep[c] = true
			rep[c] = byte(b)
		}
	}

	d := &LazyDFA{
		nfa:      nfa,
		classRep: rep,
	}
	d.startClosure = d.computeStartClosure()
	d.cachePool.New = func() any {
		return d.NewCache()
	}
	return d, nil
}

// CompileFull compiles an unanchored, anchor-free syntax.Regexp for full-buffer matching
// without resetting DFA state at newlines (supporting \s, (?s), and multi-line patterns).
func CompileFull(re *syntax.Regexp) (*LazyDFA, error) {
	nfa, err := compileByteNFAFull(re)
	if err != nil {
		return nil, err
	}
	var rep [256]byte
	var haveRep [256]bool
	for b := range 256 {
		c := nfa.classes.table[b]
		if !haveRep[c] {
			haveRep[c] = true
			rep[c] = byte(b)
		}
	}
	d := &LazyDFA{
		nfa:      nfa,
		classRep: rep,
	}
	d.startClosure = d.computeStartClosure()
	d.cachePool.New = func() any {
		return d.NewCache()
	}
	return d, nil
}

// NumClasses returns the number of compressed byte equivalence classes.
func (d *LazyDFA) NumClasses() int {
	return d.nfa.classes.numClasses
}

// NumNFAStates returns the number of compiled byte-level NFA states.
func (d *LazyDFA) NumNFAStates() int {
	return len(d.nfa.insts)
}

func (d *LazyDFA) computeStartClosure() []uint32 {
	seen := make([]bool, len(d.nfa.insts))
	stack := []uint32{d.nfa.start}
	var out []uint32
	for len(stack) > 0 {
		id := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if seen[id] {
			continue
		}
		seen[id] = true
		inst := d.nfa.insts[id]
		switch inst.op {
		case opSplit:
			stack = append(stack, inst.out, inst.out1)
		default:
			out = append(out, id)
		}
	}
	slices.Sort(out)
	return out
}

// NewCache allocates a fresh per-worker Lazy DFA state cache.
func (d *LazyDFA) NewCache() *Cache {
	c := &Cache{
		dfa:      d,
		colCap:   initialColCap,
		trans:    make([]uint64, d.nfa.classes.numClasses*initialColCap),
		endMatch: make([]bool, 0, initialColCap),
		setArena: make([]uint32, 0, 2048),
		setOffs:  make([]uint32, 0, initialColCap),
		setLens:  make([]uint32, 0, initialColCap),
		stateMap: make(map[uint64][]uint32, initialColCap),
		seen:     make([]uint32, len(d.nfa.insts)),
		stack:    make([]uint32, 0, 64),
		nextSet:  make([]uint32, 0, 64),
	}
	c.updateColOff()
	c.initStart()
	return c
}

// GetCache borrows a warm Cache from the pool. Must be returned with PutCache.
func (d *LazyDFA) GetCache() *Cache {
	return d.cachePool.Get().(*Cache)
}

// PutCache returns a Cache to the pool for reuse across files.
func (d *LazyDFA) PutCache(c *Cache) {
	d.cachePool.Put(c)
}

func (c *Cache) updateColOff() {
	cls := &c.dfa.nfa.classes.table
	for b := range 256 {
		c.colOff[b] = uintptr(cls[b]) * uintptr(c.colCap) * 8
	}
}

// idx returns the trans index of (stateIdx, cls).
func (c *Cache) idx(stateIdx uint32, cls uint8) int {
	return int(cls)*int(c.colCap) + int(stateIdx)
}

// grow doubles the column capacity, copying each class column. Sids are offsets
// within a column, so stored transitions stay valid.
func (c *Cache) grow() {
	oldCap := int(c.colCap)
	newCap := oldCap * 2
	numClasses := c.dfa.nfa.classes.numClasses
	nt := make([]uint64, numClasses*newCap)
	for cls := range numClasses {
		copy(nt[cls*newCap:cls*newCap+oldCap], c.trans[cls*oldCap:(cls+1)*oldCap])
	}
	c.trans = nt
	c.colCap = uint32(newCap)
	c.updateColOff()
}

func (c *Cache) initStart() {
	clear(c.trans)
	c.endMatch = c.endMatch[:0]
	c.setArena = c.setArena[:0]
	c.setOffs = c.setOffs[:0]
	c.setLens = c.setLens[:0]
	clear(c.stateMap)

	// Absorbing sentinel rows (unknown stays 0 from clear).
	for cls := range c.dfa.nfa.classes.numClasses {
		c.trans[c.idx(1, uint8(cls))] = stateMatch
		c.trans[c.idx(2, uint8(cls))] = stateDead
	}
	c.endMatch = append(c.endMatch, false, false, false)
	c.setOffs = append(c.setOffs, 0, 0, 0)
	c.setLens = append(c.setLens, 0, 0, 0)
	c.numState = 3

	// Intern startState as stateIdx = 3.
	c.internSet(c.dfa.startClosure)
}

func (c *Cache) reset() {
	c.flushes++
	c.accel = nil // its slots name states that no longer exist
	c.initStart()
}

func hashU32Slice(s []uint32) uint64 {
	var h uint64 = 14695981039346656037
	for _, v := range s {
		h ^= uint64(v)
		h *= 1099511628211
	}
	return h
}

func (c *Cache) internSet(set []uint32) uint64 {
	h := hashU32Slice(set)
	if cands, ok := c.stateMap[h]; ok {
		for _, sIdx := range cands {
			off := c.setOffs[sIdx]
			ln := c.setLens[sIdx]
			if int(ln) == len(set) {
				existing := c.setArena[off : off+ln]
				eq := true
				for i, v := range set {
					if existing[i] != v {
						eq = false
						break
					}
				}
				if eq {
					return uint64(sIdx) << sidShift
				}
			}
		}
	}

	if c.numState >= maxStates {
		return stateUnknown // signals caller to flush cache
	}
	if c.numState >= c.colCap {
		c.grow()
	}

	sIdx := c.numState
	c.numState++

	off := uint32(len(c.setArena))
	c.setArena = append(c.setArena, set...)
	c.setOffs = append(c.setOffs, off)
	c.setLens = append(c.setLens, uint32(len(set)))

	// Check if this NFA state set can reach opMatch via opEndLine ($)
	em := false
	if c.dfa.nfa.hasEndLine {
		em = c.canReachEndMatch(set)
	}
	c.endMatch = append(c.endMatch, em)

	c.stateMap[h] = append(c.stateMap[h], sIdx)
	return uint64(sIdx) << sidShift
}

func (c *Cache) canReachEndMatch(set []uint32) bool {
	c.gen++
	if c.gen == 0 {
		clear(c.seen)
		c.gen = 1
	}
	gen := c.gen
	insts := c.dfa.nfa.insts
	c.stack = c.stack[:0]
	for _, id := range set {
		if insts[id].op == opEndLine {
			c.stack = append(c.stack, insts[id].out)
		}
	}
	for len(c.stack) > 0 {
		id := c.stack[len(c.stack)-1]
		c.stack = c.stack[:len(c.stack)-1]
		if c.seen[id] == gen {
			continue
		}
		c.seen[id] = gen
		inst := insts[id]
		switch inst.op {
		case opMatch:
			return true
		case opSplit:
			c.stack = append(c.stack, inst.out, inst.out1)
		case opEndLine:
			c.stack = append(c.stack, inst.out)
		}
	}
	return false
}

// computeTransition lazily computes and caches the transition of prevSid on cls.
// Returns (nextSid, cacheFlushed).
func (c *Cache) computeTransition(prevSid uint64, cls uint8) (uint64, bool) {
	d := c.dfa
	nfa := d.nfa
	prevIdx := uint32(prevSid >> sidShift)

	// Line terminator class resets cleanly to startState (or matches immediately if endMatch).
	if !nfa.noLineReset && cls == nfa.classes.nlClass {
		next := startState
		if c.endMatch[prevIdx] {
			next = stateMatch
		}
		c.trans[c.idx(prevIdx, cls)] = next
		return next, false
	}

	repByte := d.classRep[cls]
	off := c.setOffs[prevIdx]
	ln := c.setLens[prevIdx]
	prevSet := c.setArena[off : off+ln]

	c.gen++
	if c.gen == 0 {
		clear(c.seen)
		c.gen = 1
	}
	gen := c.gen
	insts := nfa.insts
	c.stack = c.stack[:0]
	c.nextSet = c.nextSet[:0]

	// Step all active NFA byte transitions matching repByte
	for _, id := range prevSet {
		inst := insts[id]
		if inst.op == opByteRange && repByte >= inst.lo && repByte <= inst.hi {
			c.stack = append(c.stack, inst.out)
		}
	}

	// For unanchored patterns, a new match can begin at any byte on the line!
	if !nfa.anchored {
		c.stack = append(c.stack, nfa.start)
	}

	for len(c.stack) > 0 {
		id := c.stack[len(c.stack)-1]
		c.stack = c.stack[:len(c.stack)-1]
		if c.seen[id] == gen {
			continue
		}
		c.seen[id] = gen
		inst := insts[id]
		switch inst.op {
		case opMatch:
			c.trans[c.idx(prevIdx, cls)] = stateMatch
			return stateMatch, false
		case opSplit:
			c.stack = append(c.stack, inst.out, inst.out1)
		default:
			c.nextSet = append(c.nextSet, id)
		}
	}

	if len(c.nextSet) == 0 {
		c.trans[c.idx(prevIdx, cls)] = stateDead
		return stateDead, false
	}

	// Insertion sort (faster than sort.Slice for typical small NFA state sets)
	ns := c.nextSet
	for i := 1; i < len(ns); i++ {
		v := ns[i]
		j := i - 1
		for j >= 0 && ns[j] > v {
			ns[j+1] = ns[j]
			j--
		}
		ns[j+1] = v
	}

	nextSid := c.internSet(ns)
	if nextSid == stateUnknown {
		// Cache full: flush and re-intern just the start state; caller will restart current line.
		c.reset()
		return stateUnknown, true
	}

	// internSet may have grown the table, so index after it.
	c.trans[c.idx(prevIdx, cls)] = nextSid
	return nextSid, false
}

// Interleaved scanning. One DFA scan is bound by load latency: every byte's
// transition depends on the previous one. FindNextMatchingLine therefore splits the
// remaining input into windows of two line-aligned halves (A then B) and advances
// both in the same loop, so the two independent load chains overlap in the CPU.
// A match in A always wins over one in B, so matches are still found in order.
var (
	// pairWindow is the span covered by one A+B window.
	pairWindow = 256 << 10
	// pairMinRemaining is the least input worth splitting in two.
	pairMinRemaining = 16 << 10
)

// maxStates caps cached DFA states per Cache; a variable so tests can force flushes.
var maxStates uint32 = defaultMaxStates

// maxFlushes is how many cache flushes one call tolerates before asking the
// caller to fall back to a backtracking-free regexp.
const maxFlushes = 4

// stream is one DFA scan position over buf[i:end]; anchor is a known line start <= i.
type stream struct {
	i, end, anchor int
	sid            uint64
}

type scanStatus uint8

const (
	scanRunning scanStatus = iota
	scanMatched
	scanExhausted
	scanFallback
	scanRetry // the window must be rescanned (shift.go)
)

// rewind restarts st at the start of its current line, as after a cache flush.
func (st *stream) rewind(buf []byte, lt byte) {
	if st.i >= st.end {
		return
	}
	ls := findLineStart(buf, st.anchor, st.i, lt)
	st.i, st.anchor, st.sid = ls, ls, startState
}

// slowStep advances st by one byte, computing the transition if needed and handling
// match and dead states. flushed reports that the cache was reset, which invalidates
// the sid of every stream; st has not moved in that case.
func (d *LazyDFA) slowStep(cache *Cache, buf []byte, st *stream) (status scanStatus, ls, le int, flushed bool) {
	lt := d.nfa.lineTerm
	b := buf[st.i]
	cls := d.nfa.classes.table[b]
	next := cache.trans[cache.idx(uint32(st.sid>>sidShift), cls)]
	if next == stateUnknown {
		comp, fl := cache.computeTransition(st.sid, cls)
		if fl {
			return scanRunning, 0, 0, true
		}
		next = comp
	}
	switch {
	case next >= startState:
		st.sid = next
		st.i++
	case next == stateMatch:
		ls = findLineStart(buf, st.anchor, st.i, lt)
		le = st.i
		if b != lt {
			le = findLineEnd(buf, st.i, lt)
		}
		return scanMatched, ls, le, false
	default: // stateDead: no match possible on this line; jump to the next one.
		if nl := simdsearch.IndexByte(buf[st.i:st.end], lt); nl >= 0 {
			st.i += nl + 1
		} else {
			st.i = st.end
		}
		st.anchor = st.i
		st.sid = startState
	}
	return scanRunning, 0, 0, false
}

// finish reports a `$` match on the unterminated last line of buf once st is exhausted.
func (d *LazyDFA) finish(cache *Cache, buf []byte, st *stream) (scanStatus, int, int) {
	if st.end == len(buf) && d.nfa.hasEndLine && st.sid >= startState && cache.endMatch[st.sid>>sidShift] {
		if ls := findLineStart(buf, st.anchor, st.end, d.nfa.lineTerm); ls < st.end {
			return scanMatched, ls, st.end
		}
	}
	return scanExhausted, 0, 0
}

// scanOne runs st to its first match or to its end.
func (d *LazyDFA) scanOne(cache *Cache, buf []byte, st *stream, flushes *int) (scanStatus, int, int) {
	colOff := &cache.colOff
	bufBase := unsafe.Pointer(unsafe.SliceData(buf))
	for {
		base := unsafe.Pointer(unsafe.SliceData(cache.trans))
		i, sid, end := st.i, st.sid, st.end
		// 4x unrolled: column pointers depend only on input bytes, so the serial chain
		// is one load per byte. Sentinels absorb, so one check per 4 bytes suffices;
		// on a sentinel the 4 bytes are redone by slowStep.
		for i+4 <= end {
			p0 := unsafe.Add(base, colOff[*(*byte)(unsafe.Add(bufBase, i))])
			p1 := unsafe.Add(base, colOff[*(*byte)(unsafe.Add(bufBase, i+1))])
			p2 := unsafe.Add(base, colOff[*(*byte)(unsafe.Add(bufBase, i+2))])
			p3 := unsafe.Add(base, colOff[*(*byte)(unsafe.Add(bufBase, i+3))])
			s := *(*uint64)(unsafe.Add(p0, sid))
			s = *(*uint64)(unsafe.Add(p1, s))
			s = *(*uint64)(unsafe.Add(p2, s))
			s = *(*uint64)(unsafe.Add(p3, s))
			if s < startState {
				break
			}
			sid = s
			i += 4
		}
		st.i, st.sid = i, sid
		if st.i >= st.end {
			return d.finish(cache, buf, st)
		}
		status, ls, le, flushed := d.slowStep(cache, buf, st)
		if flushed {
			if *flushes++; *flushes > maxFlushes {
				return scanFallback, 0, 0
			}
			st.rewind(buf, d.nfa.lineTerm)
			continue
		}
		if status == scanMatched {
			return status, ls, le
		}
	}
}

// scanPair returns the first match in a, else the first match in b, advancing both
// in one loop while both have input left.
func (d *LazyDFA) scanPair(cache *Cache, buf []byte, a, b *stream, flushes *int) (scanStatus, int, int) {
	lt := d.nfa.lineTerm
	colOff := &cache.colOff
	bufBase := unsafe.Pointer(unsafe.SliceData(buf))

	onFlush := func() bool {
		if *flushes++; *flushes > maxFlushes {
			return false
		}
		a.rewind(buf, lt)
		b.rewind(buf, lt)
		return true
	}

	for {
		base := unsafe.Pointer(unsafe.SliceData(cache.trans))
		ia, sa, ib, sb := a.i, a.sid, b.i, b.sid
		for ia+4 <= a.end && ib+4 <= b.end {
			pa0 := unsafe.Add(base, colOff[*(*byte)(unsafe.Add(bufBase, ia))])
			pb0 := unsafe.Add(base, colOff[*(*byte)(unsafe.Add(bufBase, ib))])
			pa1 := unsafe.Add(base, colOff[*(*byte)(unsafe.Add(bufBase, ia+1))])
			pb1 := unsafe.Add(base, colOff[*(*byte)(unsafe.Add(bufBase, ib+1))])
			pa2 := unsafe.Add(base, colOff[*(*byte)(unsafe.Add(bufBase, ia+2))])
			pb2 := unsafe.Add(base, colOff[*(*byte)(unsafe.Add(bufBase, ib+2))])
			pa3 := unsafe.Add(base, colOff[*(*byte)(unsafe.Add(bufBase, ia+3))])
			pb3 := unsafe.Add(base, colOff[*(*byte)(unsafe.Add(bufBase, ib+3))])
			xa := *(*uint64)(unsafe.Add(pa0, sa))
			xb := *(*uint64)(unsafe.Add(pb0, sb))
			xa = *(*uint64)(unsafe.Add(pa1, xa))
			xb = *(*uint64)(unsafe.Add(pb1, xb))
			xa = *(*uint64)(unsafe.Add(pa2, xa))
			xb = *(*uint64)(unsafe.Add(pb2, xb))
			xa = *(*uint64)(unsafe.Add(pa3, xa))
			xb = *(*uint64)(unsafe.Add(pb3, xb))
			if xa < startState || xb < startState {
				// Keep whichever half is still clean; slowStep redoes the other.
				if xa >= startState {
					sa, ia = xa, ia+4
				}
				if xb >= startState {
					sb, ib = xb, ib+4
				}
				break
			}
			sa, ia = xa, ia+4
			sb, ib = xb, ib+4
		}
		a.i, a.sid, b.i, b.sid = ia, sa, ib, sb

		// Slow path for A: up to 4 bytes, which covers the sentinel that stopped the loop.
		for k := 0; k < 4 && a.i < a.end; k++ {
			status, ls, le, flushed := d.slowStep(cache, buf, a)
			if flushed {
				if !onFlush() {
					return scanFallback, 0, 0
				}
				break
			}
			if status == scanMatched {
				return status, ls, le // earlier than anything in B
			}
		}
		if a.i >= a.end {
			if status, ls, le := d.finish(cache, buf, a); status == scanMatched {
				return status, ls, le
			}
			return d.scanOne(cache, buf, b, flushes)
		}

		// Slow path for B.
		for k := 0; k < 4 && b.i < b.end; k++ {
			status, ls, le, flushed := d.slowStep(cache, buf, b)
			if flushed {
				if !onFlush() {
					return scanFallback, 0, 0
				}
				break
			}
			if status == scanMatched {
				// B has a match; A (earlier) may still have one.
				if sa, la, ea := d.scanOne(cache, buf, a, flushes); sa != scanExhausted {
					return sa, la, ea
				}
				return status, ls, le
			}
		}
		if b.i >= b.end {
			bs, bls, ble := d.finish(cache, buf, b)
			if sa, la, ea := d.scanOne(cache, buf, a, flushes); sa != scanExhausted {
				return sa, la, ea
			}
			return bs, bls, ble
		}
	}
}

// FindNextMatchingLine scans buf starting at line-aligned offset `from` across newlines
// in a single tight Lazy DFA pass. Returns (lineStart, lineEnd, matched, fallbackNeeded).
// If fallbackNeeded is true (pathological state explosion), caller should fall back to regexp.
func (d *LazyDFA) FindNextMatchingLine(buf []byte, from int) (lineStart, lineEnd int, ok bool, fallback bool) {
	n := len(buf)
	if from >= n {
		return 0, 0, false, false
	}

	cache := d.GetCache()
	defer d.PutCache(cache)
	return d.findNextMatchingLine(cache, buf, from)
}

// findNextMatchingLine is FindNextMatchingLine with a caller-supplied cache.
func (d *LazyDFA) findNextMatchingLine(cache *Cache, buf []byte, from int) (lineStart, lineEnd int, ok bool, fallback bool) {
	n := len(buf)
	lt := d.nfa.lineTerm
	flushes := 0
	pos := from
	for pos < n {
		var status scanStatus
		var ls, le, end int
		if cache.accel == nil && !cache.accelOff && n-pos >= shiftMinRemaining {
			d.buildAccel(cache, buf[pos:pos+min(shiftProfileBytes, n-pos)])
		}
		if a := cache.accel; a != nil {
			if sts, wend, ok := shiftWindow(buf, pos, lt); ok {
				status, ls, le = d.scanShift(cache, buf, &sts, &flushes)
				a.bytes += wend - pos
				if a.bytes >= shiftMinRemaining && a.escapes*shiftMinBytesPerEscape > a.bytes {
					cache.accel, cache.accelOff = nil, true // escapes cost more than they save
				}
				switch status {
				case scanMatched:
					return ls, le, true, false
				case scanFallback:
					return 0, 0, false, true
				case scanRetry:
					cache.accelOff = true // a cache that flushes keeps the table scan
					if flushes++; flushes > maxFlushes {
						return 0, 0, false, true
					}
					continue // rescan the window with the table DFA
				}
				pos = wend
				continue
			}
		}
		if n-pos < pairMinRemaining {
			end = n
			st := stream{i: pos, end: end, anchor: pos, sid: startState}
			status, ls, le = d.scanOne(cache, buf, &st, &flushes)
		} else {
			// Window [pos, end) split at a line boundary into A=[pos, mid) and B=[mid, end).
			end = pos + pairWindow
			if end >= n {
				end = n
			} else if nl := simdsearch.IndexByte(buf[end:], lt); nl >= 0 {
				end += nl + 1
			} else {
				end = n
			}
			mid := pos + (end-pos)/2
			if nl := simdsearch.IndexByte(buf[mid:end], lt); nl >= 0 && mid+nl+1 < end {
				mid += nl + 1
				a := stream{i: pos, end: mid, anchor: pos, sid: startState}
				b := stream{i: mid, end: end, anchor: mid, sid: startState}
				status, ls, le = d.scanPair(cache, buf, &a, &b, &flushes)
			} else {
				st := stream{i: pos, end: end, anchor: pos, sid: startState}
				status, ls, le = d.scanOne(cache, buf, &st, &flushes)
			}
		}
		switch status {
		case scanMatched:
			return ls, le, true, false
		case scanFallback:
			return 0, 0, false, true
		}
		pos = end
	}
	return 0, 0, false, false
}

// HasMatchFull reports whether buf contains any match of a CompileFull LazyDFA,
// scanning across newlines without resetting state.
func (d *LazyDFA) HasMatchFull(buf []byte) (matched bool, fallback bool) {
	if len(buf) == 0 {
		return false, false
	}
	cache := d.GetCache()
	defer d.PutCache(cache)

	colOff := &cache.colOff
	bufBase := unsafe.Pointer(unsafe.SliceData(buf))
	i, end := 0, len(buf)
	sid := startState

	for {
		base := unsafe.Pointer(unsafe.SliceData(cache.trans))
		for i+4 <= end {
			p0 := unsafe.Add(base, colOff[*(*byte)(unsafe.Add(bufBase, i))])
			p1 := unsafe.Add(base, colOff[*(*byte)(unsafe.Add(bufBase, i+1))])
			p2 := unsafe.Add(base, colOff[*(*byte)(unsafe.Add(bufBase, i+2))])
			p3 := unsafe.Add(base, colOff[*(*byte)(unsafe.Add(bufBase, i+3))])
			s := *(*uint64)(unsafe.Add(p0, sid))
			s = *(*uint64)(unsafe.Add(p1, s))
			s = *(*uint64)(unsafe.Add(p2, s))
			s = *(*uint64)(unsafe.Add(p3, s))
			if s < startState {
				break
			}
			sid = s
			i += 4
		}
		if i >= end {
			return false, false
		}
		for k := 0; k < 4 && i < end; k++ {
			cls := d.nfa.classes.table[buf[i]]
			next := cache.trans[cache.idx(uint32(sid>>sidShift), cls)]
			if next == stateUnknown {
				comp, fl := cache.computeTransition(sid, cls)
				if fl {
					return false, true
				}
				next = comp
			}
			switch {
			case next >= startState:
				sid = next
				i++
			case next == stateMatch:
				return true, false
			default: // stateDead
				return false, false
			}
		}
		if i >= end {
			return false, false
		}
	}
}

// MatchLine tests whether a single line (without trailing lineTerm) matches.
func (d *LazyDFA) MatchLine(line []byte) (matched bool, fallback bool) {
	_, _, ok, fb := d.FindNextMatchingLine(line, 0)
	return ok, fb
}

// MatchLineWithCache tests whether a single line matches using a caller-owned Cache
// (avoiding per-line sync.Pool overhead when verifying SIMD prefilter candidates).
func (d *LazyDFA) MatchLineWithCache(cache *Cache, line []byte) (matched bool, fallback bool) {
	_, _, ok, fb := d.findNextMatchingLine(cache, line, 0)
	return ok, fb
}

// FindNextMatchingLineWithCache scans buf from offset from using a caller-owned Cache.
func (d *LazyDFA) FindNextMatchingLineWithCache(cache *Cache, buf []byte, from int) (lineStart, lineEnd int, ok bool, fallback bool) {
	return d.findNextMatchingLine(cache, buf, from)
}

func findLineStart(buf []byte, minPos, hit int, lt byte) int {
	if hit <= minPos {
		return minPos
	}
	prev := simdsearch.LastIndexByte(buf[minPos:hit], lt)
	if prev < 0 {
		return minPos
	}
	return minPos + prev + 1
}

func findLineEnd(buf []byte, pos int, lt byte) int {
	if pos >= len(buf) {
		return len(buf)
	}
	next := simdsearch.IndexByte(buf[pos:], lt)
	if next < 0 {
		return len(buf)
	}
	return pos + next
}
