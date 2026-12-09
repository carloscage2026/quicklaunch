package match

import (
	"slices"
	"strings"
	"unicode/utf8"
)

// Positions returns the indices of the runes of n.Norm that q matches, in
// order, to highlight them: nil when q does not match n. For a name that
// is already composed and has no runs of spaces, as most are, they are the
// indices of its runes too. It allocates, so it is meant for the rows that
// show, not for ranking.
func (q *Query) Positions(n *Name) []int {
	if q.Grade(n) == None {
		return nil
	}
	var out []int
	if len(q.terms) > 1 && gradeTerm(q.whole, false, n) != None {
		out = termPositions(q.whole, false, n)
	} else {
		for i, t := range q.terms {
			out = append(out, termPositions(t, q.pinyin[i], n)...)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

func termPositions(t string, pinyinTerm bool, n *Name) []int {
	switch gradeTerm(t, pinyinTerm, n) {
	case Exact, Prefix:
		return runeSpan(n.Norm, 0, len(t))
	case WordStart:
		return runeSpan(n.Norm, wordStartAt(n, t, strings.Index(n.Norm, t)), len(t))
	case Substring:
		return runeSpan(n.Norm, strings.Index(n.Norm, t), len(t))
	case PinyinPrefix, PinyinSubstring:
		return pinyinPositions(n, t)
	case Subsequence:
		if p := acronymPositions(n, t); p != nil {
			return p
		}
		if p := subsequencePositions(n.Norm, t); p != nil {
			return p
		}
		return pinyinPositions(n, t)
	}
	return nil
}

// runeSpan returns the rune indices of the bytes s[start:start+n].
func runeSpan(s string, start, n int) []int {
	first := utf8.RuneCountInString(s[:start])
	out := make([]int, utf8.RuneCountInString(s[start:start+n]))
	for i := range out {
		out[i] = first + i
	}
	return out
}

// acronymPositions returns where t's runes start the name's words in
// order, as "vsc" does Visual Studio Code's, nil when they do not.
func acronymPositions(n *Name, t string) []int {
	var out []int
	rest := t
	ri := 0
	for bi, r := range n.Norm {
		if rest == "" {
			break
		}
		first, size := utf8.DecodeRuneInString(rest)
		if r == first && (bi == 0 || n.startsWord(bi)) {
			out = append(out, ri)
			rest = rest[size:]
		}
		ri++
	}
	if rest != "" {
		return nil
	}
	return out
}

func subsequencePositions(s, t string) []int {
	var out []int
	ri := 0
	rest := []rune(t)
	for _, r := range s {
		if len(rest) == 0 {
			break
		}
		if r == rest[0] {
			out = append(out, ri)
			rest = rest[1:]
		}
		ri++
	}
	if len(rest) > 0 {
		return nil
	}
	return out
}

// pinyinPositions returns the runes whose initials, or whose syllables of
// the full pinyin, t covers.
func pinyinPositions(n *Name, t string) []int {
	syl := syllables(n.Norm)
	// By initials: each letter of t is a character's.
	for at := 0; at+len(t) <= len(syl); at++ {
		ok := true
		for j := 0; j < len(t) && ok; j++ {
			ok = matchesInitial(syl[at+j].initials, t[j])
		}
		if ok {
			out := make([]int, len(t))
			for j := range out {
				out[j] = syl[at+j].rune
			}
			return out
		}
	}
	// By the full pinyin: the characters whose syllables t's span covers.
	if n.Pinyin == nil {
		return nil
	}
	i := strings.Index(n.Pinyin.Full, t)
	if i < 0 {
		return nil
	}
	var out []int
	pos := 0
	for _, s := range syl {
		end := pos + len(s.full)
		if end > i && pos < i+len(t) {
			out = append(out, s.rune)
		}
		pos = end
	}
	return out
}
