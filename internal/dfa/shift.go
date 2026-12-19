package dfa

import (
	"slices"
	"unsafe"

	"github.com/ironpark/ggrep/internal/simdsearch"
)

// Shift-DFA accelerator for the hot states of a lazy DFA.
//
// The table scan is bound by load latency: each byte's transition is a load whose
// address depends on the previous one. On ordinary text a DFA spends almost all its
// time in a handful of states, so after profiling a sample the accelerator packs the
// shiftHot most visited states into one uint64 row per input byte, in the manner of
// Per Vognsen's shift-based DFA: slot j's next slot sits in bits 4j+2..4j+5, so with
// the current slot kept as s = 4*slot,
//
//	s = (rows[b] >> s) & 0x3C
//
// The row load depends only on the input byte, so the dependency chain per byte is a
// shift and an AND. Transitions to any other state (cold states, match, dead) go to
// the absorbing escape slot; the scan then hands that stream to the table DFA's
// slowStep until it is back in a hot state. Three line-aligned streams run in lock
// step to hide the remaining latency.
//
// The accelerator is used only when the sampled coverage of the hot states is high,
// and is dropped again if escapes turn out to be frequent, so DFAs whose time is
// spread over many states (Unicode classes over Cyrillic text, for example) keep the
// table scan.
const (
	shiftHot  = 14           // hot slots 0..13; slot 14 is the escape
	shiftEsc  = shiftHot * 4 // s value of the escape slot
	shiftCold = 0xFF         // slotOf value of a state without a slot
)

var (
	// shiftMinRemaining is the least input for which building an accelerator pays.
	shiftMinRemaining = 1 << 20
	// shiftProfileBytes is how much input is sampled to pick the hot states.
	shiftProfileBytes = 64 << 10
	// shiftMinCoveragePermille is the share of sampled bytes the hot states must cover.
	shiftMinCoveragePermille = 990
	// shiftStreamWindow is the input per stream in one three-stream window.
	shiftStreamWindow = 128 << 10
	// shiftMinBytesPerEscape: below this, the accelerator is dropped as a loss.
	shiftMinBytesPerEscape = 64
)

type shiftAccel struct {
	rows    [256]uint64
	slotSid [shiftHot + 1]uint64
	slotOf  []uint8 // stateIdx -> slot, or shiftCold

	bytes, escapes int // escape-rate accounting
}

func (a *shiftAccel) hot(sid uint64) bool {
	return sid >= startState && a.slotOf[sid>>sidShift] != shiftCold
}

// buildAccel profiles sample from the start state and installs an accelerator in c,
// or marks c so that it does not try again. It returns whether one was installed.
func (d *LazyDFA) buildAccel(c *Cache, sample []byte) bool {
	c.accelOff = true // until proven worthwhile
	flushes := c.flushes
	counts := make([]uint32, maxStates)
	cls := &d.nfa.classes.table
	var seen [256]bool // classes present in the sample
	sid := startState
	for _, b := range sample {
		counts[sid>>sidShift]++
		seen[cls[b]] = true
		next := c.trans[c.idx(uint32(sid>>sidShift), cls[b])]
		if next == stateUnknown {
			var fl bool
			if next, fl = c.computeTransition(sid, cls[b]); fl {
				return false
			}
		}
		if next < startState {
			next = startState // a match or dead line ends; the next starts over
		}
		sid = next
	}

	order := make([]uint32, 0, c.numState)
	for idx := range c.numState {
		if counts[idx] > 0 {
			order = append(order, idx)
		}
	}
	slices.SortFunc(order, func(x, y uint32) int { return int(counts[y]) - int(counts[x]) })
	if len(order) > shiftHot {
		order = order[:shiftHot]
	}
	covered := 0
	for _, idx := range order {
		covered += int(counts[idx])
	}
	if covered*1000 < shiftMinCoveragePermille*len(sample) {
		return false
	}

	a := &shiftAccel{slotOf: make([]uint8, maxStates)}
	for i := range a.slotOf {
		a.slotOf[i] = shiftCold
	}
	for j, idx := range order {
		a.slotOf[idx] = uint8(j)
		a.slotSid[j] = uint64(idx) << sidShift
	}
	// Next slot of every hot state on every class seen in the sample; this may create
	// states. Unseen classes are rare in this input, so they simply escape.
	numClasses := d.nfa.classes.numClasses
	nextSlot := make([]uint64, len(order)*numClasses)
	for j := range order {
		for k := range numClasses {
			if !seen[k] {
				nextSlot[j*numClasses+k] = shiftHot
				continue
			}
			from := a.slotSid[j]
			next := c.trans[c.idx(uint32(from>>sidShift), uint8(k))]
			if next == stateUnknown {
				var fl bool
				if next, fl = c.computeTransition(from, uint8(k)); fl {
					return false
				}
			}
			slot := uint64(shiftHot)
			if a.hot(next) {
				slot = uint64(a.slotOf[next>>sidShift])
			}
			nextSlot[j*numClasses+k] = slot
		}
	}
	if c.flushes != flushes {
		return false
	}
	for b := range 256 {
		k := int(cls[b])
		r := uint64(shiftHot) << (4*shiftHot + 2) // the escape slot absorbs
		for j := range shiftHot {
			slot := uint64(shiftHot)
			if j < len(order) {
				slot = nextSlot[j*numClasses+k]
			}
			r |= slot << (4*j + 2)
		}
		a.rows[b] = r
	}
	c.accel = a
	c.accelOff = false
	return true
}

// coldRun advances st with the table DFA, at least min bytes and then until it is in
// a hot state again, it matches, or its input ends.
func (d *LazyDFA) coldRun(c *Cache, buf []byte, st *stream, min int) (status scanStatus, ls, le int, flushed bool) {
	a := c.accel
	for k := 0; st.i < st.end; k++ {
		if k >= min && a.hot(st.sid) {
			return scanRunning, 0, 0, false
		}
		status, ls, le, flushed = d.slowStep(c, buf, st)
		if flushed || status == scanMatched {
			return status, ls, le, flushed
		}
	}
	return scanExhausted, 0, 0, false
}

// scanShift scans three line-aligned streams with the accelerator and returns the
// first match in stream order. scanRetry means the cache was flushed, which voids the
// accelerator; the caller rescans the window without it.
func (d *LazyDFA) scanShift(c *Cache, buf []byte, sts *[3]stream, flushes *int) (scanStatus, int, int) {
	a := c.accel
	rows := &a.rows
	bp := unsafe.Pointer(unsafe.SliceData(buf))

	type result struct {
		status scanStatus
		ls, le int
	}
	var res [3]result // status scanRunning = not finished
	stopped := false

	// run moves stream j out of the cold path; it reports false once stream j stopped.
	run := func(j, min int) (ok, retry bool) {
		a.escapes++
		status, ls, le, fl := d.coldRun(c, buf, &sts[j], min)
		switch {
		case fl:
			return false, true
		case status == scanMatched:
			res[j] = result{scanMatched, ls, le}
			return false, false
		case status == scanExhausted:
			s, ls, le := d.finish(c, buf, &sts[j])
			res[j] = result{s, ls, le}
			return false, false
		}
		return true, false
	}

	for j := range 3 {
		if !a.hot(sts[j].sid) {
			ok, retry := run(j, 0)
			if retry {
				return scanRetry, 0, 0
			}
			if !ok {
				stopped = true
				break
			}
		}
	}

	for !stopped {
		s0 := uint64(a.slotOf[sts[0].sid>>sidShift]) * 4
		s1 := uint64(a.slotOf[sts[1].sid>>sidShift]) * 4
		s2 := uint64(a.slotOf[sts[2].sid>>sidShift]) * 4
		i0, i1, i2 := sts[0].i, sts[1].i, sts[2].i
		e0, e1, e2 := sts[0].end, sts[1].end, sts[2].end
		esc0, esc1, esc2 := false, false, false
		for i0+4 <= e0 && i1+4 <= e1 && i2+4 <= e2 {
			x0 := (rows[*(*byte)(unsafe.Add(bp, i0))] >> s0) & 0x3C
			x1 := (rows[*(*byte)(unsafe.Add(bp, i1))] >> s1) & 0x3C
			x2 := (rows[*(*byte)(unsafe.Add(bp, i2))] >> s2) & 0x3C
			x0 = (rows[*(*byte)(unsafe.Add(bp, i0+1))] >> x0) & 0x3C
			x1 = (rows[*(*byte)(unsafe.Add(bp, i1+1))] >> x1) & 0x3C
			x2 = (rows[*(*byte)(unsafe.Add(bp, i2+1))] >> x2) & 0x3C
			x0 = (rows[*(*byte)(unsafe.Add(bp, i0+2))] >> x0) & 0x3C
			x1 = (rows[*(*byte)(unsafe.Add(bp, i1+2))] >> x1) & 0x3C
			x2 = (rows[*(*byte)(unsafe.Add(bp, i2+2))] >> x2) & 0x3C
			x0 = (rows[*(*byte)(unsafe.Add(bp, i0+3))] >> x0) & 0x3C
			x1 = (rows[*(*byte)(unsafe.Add(bp, i1+3))] >> x1) & 0x3C
			x2 = (rows[*(*byte)(unsafe.Add(bp, i2+3))] >> x2) & 0x3C
			if x0 == shiftEsc || x1 == shiftEsc || x2 == shiftEsc {
				// Keep the clean streams' progress; the cold path redoes the others.
				esc0, esc1, esc2 = x0 == shiftEsc, x1 == shiftEsc, x2 == shiftEsc
				if !esc0 {
					s0, i0 = x0, i0+4
				}
				if !esc1 {
					s1, i1 = x1, i1+4
				}
				if !esc2 {
					s2, i2 = x2, i2+4
				}
				break
			}
			s0, i0 = x0, i0+4
			s1, i1 = x1, i1+4
			s2, i2 = x2, i2+4
		}
		sts[0].i, sts[0].sid = i0, a.slotSid[s0/4]
		sts[1].i, sts[1].sid = i1, a.slotSid[s1/4]
		sts[2].i, sts[2].sid = i2, a.slotSid[s2/4]

		// A stream leaves the loop on an escape or with under 4 bytes left; either way
		// the cold path takes it at least 4 bytes (or to its end).
		for j, esc := range [3]bool{esc0, esc1, esc2} {
			if esc || sts[j].i+4 > sts[j].end {
				ok, retry := run(j, 4)
				if retry {
					return scanRetry, 0, 0
				}
				if !ok {
					stopped = true
				}
			}
		}
	}

	// A stream has stopped. Finish the rest in order; the first match wins.
	before := *flushes
	for j := range 3 {
		if res[j].status != scanRunning {
			if res[j].status == scanMatched {
				return scanMatched, res[j].ls, res[j].le
			}
			continue
		}
		if *flushes != before || c.accel != a {
			// A flush in an earlier stream's table scan voided this stream's state.
			sts[j].rewind(buf, d.nfa.lineTerm)
		}
		if status, ls, le := d.scanOne(c, buf, &sts[j], flushes); status != scanExhausted {
			return status, ls, le
		}
	}
	return scanExhausted, 0, 0
}

// shiftWindow splits [pos, pos+3*shiftStreamWindow) into three line-aligned streams.
// ok is false if the lines are too long to split.
func shiftWindow(buf []byte, pos int, lt byte) (sts [3]stream, end int, ok bool) {
	n := len(buf)
	end = pos + 3*shiftStreamWindow
	if end >= n {
		end = n
	} else if nl := simdsearch.IndexByte(buf[end:], lt); nl >= 0 {
		end += nl + 1
	} else {
		end = n
	}
	cut := func(at int) int {
		if nl := simdsearch.IndexByte(buf[at:end], lt); nl >= 0 {
			return at + nl + 1
		}
		return end
	}
	q1 := cut(pos + (end-pos)/3)
	q2 := cut(max(q1, pos+2*(end-pos)/3))
	if q1 >= q2 || q2 >= end {
		return sts, end, false
	}
	sts[0] = stream{i: pos, end: q1, anchor: pos, sid: startState}
	sts[1] = stream{i: q1, end: q2, anchor: q1, sid: startState}
	sts[2] = stream{i: q2, end: end, anchor: q2, sid: startState}
	return sts, end, true
}
