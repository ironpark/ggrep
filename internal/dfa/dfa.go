package dfa

import (
	"regexp/syntax"
	"sort"
	"sync"
	"unsafe"

	"github.com/ironpark/ggrep/internal/simdsearch"
)

// Special sentinel state IDs are multiples of stride so they can be indexed safely
// in branchless 4x-unrolled transitions:
//   row 0 (sid = 0)        = stateUnknown (all entries -> 0)
//   row 1 (sid = stride)   = stateMatch   (all entries -> stride)
//   row 2 (sid = 2*stride) = stateDead    (all entries -> 2*stride)
//   row 3+ (sid >= 3*stride) = normal compiled DFA states (startState = 3*stride)
const (
	defaultMaxStates = 4096
)

// LazyDFA is an immutable, thread-safe compiled byte-level NFA ready for
// on-demand Lazy DFA execution via per-worker Cache instances.
type LazyDFA struct {
	nfa          *byteNFA
	stride       uint32
	strideShift  uint32
	stateUnknown uint32 // 0
	stateMatch   uint32 // stride
	stateDead    uint32 // 2 * stride
	startState   uint32 // 3 * stride
	classRep     [256]byte
	startClosure []uint32
	cachePool    sync.Pool
}

// Cache holds mutable Lazy DFA transition tables for a single worker goroutine (zero lock contention).
type Cache struct {
	dfa      *LazyDFA
	trans    []uint32 // flat table: trans[sid + uint32(cls)]
	endMatch []bool   // indexed by stateIdx = sid >> strideShift
	numState uint32   // next free state index (starts at 1; 0 is unused sentinel)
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
}

// Compile compiles a parsed syntax.Regexp into a byte-level LazyDFA.
// Returns ErrUnsupported if the pattern cannot be represented cleanly by the Lazy DFA.
func Compile(re *syntax.Regexp, lineTerm byte) (*LazyDFA, error) {
	nfa, err := compileByteNFA(re, lineTerm)
	if err != nil {
		return nil, err
	}

	// Compute power-of-2 stride >= max(4, numClasses)
	stride := uint32(4)
	shift := uint32(2)
	for int(stride) < nfa.classes.numClasses {
		stride <<= 1
		shift++
	}

	var rep [256]byte
	var haveRep [256]bool
	for b := 0; b < 256; b++ {
		c := nfa.classes.table[b]
		if !haveRep[c] {
			haveRep[c] = true
			rep[c] = byte(b)
		}
	}

	d := &LazyDFA{
		nfa:          nfa,
		stride:       stride,
		strideShift:  shift,
		stateUnknown: 0,
		stateMatch:   stride,
		stateDead:    2 * stride,
		startState:   3 * stride, // stateIdx = 3
		classRep:     rep,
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
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

// NewCache allocates a fresh per-worker Lazy DFA state cache.
func (d *LazyDFA) NewCache() *Cache {
	c := &Cache{
		dfa:      d,
		trans:    make([]uint32, 0, 256*int(d.stride)),
		endMatch: make([]bool, 0, 256),
		setArena: make([]uint32, 0, 2048),
		setOffs:  make([]uint32, 0, 256),
		setLens:  make([]uint32, 0, 256),
		stateMap: make(map[uint64][]uint32, 256),
		seen:     make([]uint32, len(d.nfa.insts)),
		stack:    make([]uint32, 0, 64),
		nextSet:  make([]uint32, 0, 64),
	}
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

func (c *Cache) initStart() {
	c.trans = c.trans[:0]
	c.endMatch = c.endMatch[:0]
	c.setArena = c.setArena[:0]
	c.setOffs = c.setOffs[:0]
	c.setLens = c.setLens[:0]
	clear(c.stateMap)

	d := c.dfa
	stride := int(d.stride)

	// Allocate 3 absorbing sentinel rows (0=unknown, 1=match, 2=dead)
	// so branchless 4x-unrolled transitions stay trapped in their sentinel row!
	c.trans = append(c.trans, make([]uint32, 3*stride)...)
	for k := 0; k < stride; k++ {
		c.trans[k] = d.stateUnknown
		c.trans[stride+k] = d.stateMatch
		c.trans[2*stride+k] = d.stateDead
	}
	c.endMatch = append(c.endMatch, false, false, false)
	c.setOffs = append(c.setOffs, 0, 0, 0)
	c.setLens = append(c.setLens, 0, 0, 0)
	c.numState = 3

	// Intern startState as stateIdx = 3 (sid = 3*stride).
	c.internSet(d.startClosure)
}

func (c *Cache) reset() {
	c.flushes++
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

func (c *Cache) internSet(set []uint32) uint32 {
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
					return sIdx << c.dfa.strideShift
				}
			}
		}
	}

	if c.numState >= defaultMaxStates {
		return c.dfa.stateUnknown // signals caller to flush cache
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

	// Grow transition table by stride zeroed entries (stateUnknown = 0)
	oldLen := len(c.trans)
	stride := int(c.dfa.stride)
	if cap(c.trans) < oldLen+stride {
		newCap := cap(c.trans) * 2
		if newCap < oldLen+stride {
			newCap = oldLen + stride
		}
		nt := make([]uint32, oldLen+stride, newCap)
		copy(nt, c.trans)
		c.trans = nt
	} else {
		c.trans = c.trans[:oldLen+stride]
		clear(c.trans[oldLen:])
	}

	c.stateMap[h] = append(c.stateMap[h], sIdx)
	return sIdx << c.dfa.strideShift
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

// computeTransition lazily computes and caches trans[prevSid + cls].
// Returns (nextSid, cacheFlushed).
func (c *Cache) computeTransition(prevSid uint32, cls uint8) (uint32, bool) {
	d := c.dfa
	nfa := d.nfa
	prevIdx := prevSid >> d.strideShift

	// Line terminator class resets cleanly to startState (or matches immediately if endMatch).
	if cls == nfa.classes.nlClass {
		var next uint32
		if c.endMatch[prevIdx] {
			next = d.stateMatch
		} else {
			next = d.startState
		}
		c.trans[prevSid+uint32(cls)] = next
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
			c.trans[prevSid+uint32(cls)] = d.stateMatch
			return d.stateMatch, false
		case opSplit:
			c.stack = append(c.stack, inst.out, inst.out1)
		default:
			c.nextSet = append(c.nextSet, id)
		}
	}

	if len(c.nextSet) == 0 {
		c.trans[prevSid+uint32(cls)] = d.stateDead
		return d.stateDead, false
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
	if nextSid == d.stateUnknown {
		// Cache full: flush and re-intern just the start state; caller will restart current line.
		c.reset()
		return d.stateUnknown, true
	}

	c.trans[prevSid+uint32(cls)] = nextSid
	return nextSid, false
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

	cls := &d.nfa.classes.table
	lt := d.nfa.lineTerm
	startSid := d.startState
	stMatch := d.stateMatch
	stDead := d.stateDead
	stUnknown := d.stateUnknown

	trans := cache.trans
	transBase := unsafe.Pointer(unsafe.SliceData(trans))
	bufBase := unsafe.Pointer(unsafe.SliceData(buf))
	sid := startSid
	i := from
	lineAnchor := from
	flushesHere := 0

	for i < n {
		// 4x unrolled branchless absorbing-sentinel loop:
		// All 4 class lookups execute in parallel; 1 branch per 4 bytes!
		for i+4 <= n {
			prev := sid
			c0 := uint32(cls[*(*byte)(unsafe.Add(bufBase, i))])
			c1 := uint32(cls[*(*byte)(unsafe.Add(bufBase, i+1))])
			c2 := uint32(cls[*(*byte)(unsafe.Add(bufBase, i+2))])
			c3 := uint32(cls[*(*byte)(unsafe.Add(bufBase, i+3))])

			sid = *(*uint32)(unsafe.Add(transBase, uintptr(sid+c0)*4))
			sid = *(*uint32)(unsafe.Add(transBase, uintptr(sid+c1)*4))
			sid = *(*uint32)(unsafe.Add(transBase, uintptr(sid+c2)*4))
			sid = *(*uint32)(unsafe.Add(transBase, uintptr(sid+c3)*4))
			if sid < startSid {
				sid = prev
				break
			}
			i += 4
		}
		if i >= n {
			break
		}

		c := cls[buf[i]]
		next := trans[sid+uint32(c)]
		if next >= startSid {
			sid = next
			i++
			continue
		}

		switch next {
		case stMatch:
			// Match triggered at byte i!
			ls := findLineStart(buf, lineAnchor, i, lt)
			le := i
			if buf[i] != lt {
				le = findLineEnd(buf, i, lt)
			}
			return ls, le, true, false

		case stDead:
			// Anchored pattern failed on this line: SIMD-jump straight to next line at 110 GB/s!
			nl := simdsearch.IndexByte(buf[i:], lt)
			if nl < 0 {
				return 0, 0, false, false
			}
			i += nl + 1
			lineAnchor = i
			sid = startSid

		case stUnknown:
			comp, flushed := cache.computeTransition(sid, c)
			trans = cache.trans // refresh slice header and pointer in case trans grew
			transBase = unsafe.Pointer(unsafe.SliceData(trans))
			if flushed {
				flushesHere++
				if flushesHere > 4 {
					return 0, 0, false, true
				}
				// Rewind to start of current line and continue with fresh cache
				ls := findLineStart(buf, lineAnchor, i, lt)
				i = ls
				lineAnchor = ls
				sid = startSid
				continue
			}
			if comp == stMatch {
				ls := findLineStart(buf, lineAnchor, i, lt)
				le := i
				if buf[i] != lt {
					le = findLineEnd(buf, i, lt)
				}
				return ls, le, true, false
			}
			if comp == stDead {
				nl := simdsearch.IndexByte(buf[i:], lt)
				if nl < 0 {
					return 0, 0, false, false
				}
				i += nl + 1
				lineAnchor = i
				sid = startSid
				continue
			}
			sid = comp
			i++
		}
	}

	// Check end-of-file $ assertion
	if d.nfa.hasEndLine && sid >= startSid && cache.endMatch[sid>>d.strideShift] {
		ls := findLineStart(buf, lineAnchor, n, lt)
		if ls < n {
			return ls, n, true, false
		}
	}
	return 0, 0, false, false
}

// MatchLine tests whether a single line (without trailing lineTerm) matches.
func (d *LazyDFA) MatchLine(line []byte) (matched bool, fallback bool) {
	_, _, ok, fb := d.FindNextMatchingLine(line, 0)
	return ok, fb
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
