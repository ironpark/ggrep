package simdsearch

// AhoCorasick implements a fast dense-transition DFA Aho-Corasick multi-pattern matcher
// used as a fallback when there are more than 64 patterns (where Slim Teddy saturates).
type AhoCorasick struct {
	next            [][256]int32
	matchLen        []int32 // >0 if state is a match (length of matched pattern)
	caseInsensitive bool
}

// NewAhoCorasick compiles a leftmost-first Aho-Corasick automaton.
func NewAhoCorasick(patterns [][]byte, caseInsensitive bool) *AhoCorasick {
	ac := &AhoCorasick{
		next:            make([][256]int32, 1),
		matchLen:        make([]int32, 1),
		caseInsensitive: caseInsensitive,
	}

	// Build trie.
	for _, raw := range patterns {
		if len(raw) == 0 {
			continue
		}
		state := int32(0)
		for _, b := range raw {
			if caseInsensitive {
				b = toLowerASCII(b)
			}
			nxt := ac.next[state][b]
			if nxt == 0 {
				nxt = int32(len(ac.next))
				ac.next = append(ac.next, [256]int32{})
				ac.matchLen = append(ac.matchLen, 0)
				ac.next[state][b] = nxt
			}
			state = nxt
		}
		if ac.matchLen[state] == 0 || int32(len(raw)) < ac.matchLen[state] {
			ac.matchLen[state] = int32(len(raw))
		}
	}

	// Build failure links via BFS and complete DFA transitions.
	fail := make([]int32, len(ac.next))
	queue := make([]int32, 0, len(ac.next))
	for c := 0; c < 256; c++ {
		if nxt := ac.next[0][c]; nxt != 0 {
			queue = append(queue, nxt)
		}
	}

	for head := 0; head < len(queue); head++ {
		u := queue[head]
		f := fail[u]
		if ac.matchLen[u] == 0 && ac.matchLen[f] != 0 {
			ac.matchLen[u] = ac.matchLen[f]
		}
		for c := 0; c < 256; c++ {
			v := ac.next[u][c]
			if v != 0 {
				fail[v] = ac.next[f][c]
				queue = append(queue, v)
			} else {
				ac.next[u][c] = ac.next[f][c]
			}
		}
	}

	// Fold uppercase transitions to lowercase in the DFA table for zero-branch case-insensitive scan.
	if caseInsensitive {
		for s := range ac.next {
			for c := byte('A'); c <= 'Z'; c++ {
				ac.next[s][c] = ac.next[s][c|0x20]
			}
		}
	}

	return ac
}

// Find returns (startIndex, matchLen) of the first match in haystack, or (-1, 0).
func (ac *AhoCorasick) Find(haystack []byte) (int, int) {
	state := int32(0)
	next := ac.next
	matchLen := ac.matchLen
	for i, b := range haystack {
		state = next[state][b]
		if ml := matchLen[state]; ml > 0 {
			return i - int(ml) + 1, int(ml)
		}
	}
	return -1, 0
}
