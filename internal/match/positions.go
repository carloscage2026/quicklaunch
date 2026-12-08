package match

import (
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/mozillazg/go-pinyin"
)

// Positions returns the indices of the runes of n.Norm that q matches, in
// order, to highlight them: nil when q does not match n. For a name that
// is already composed, as most are, they are the indices of its runes too.
// It allocates, so it is meant for the rows that show, not for ranking.
func (q *Query) Positions(n *Name) []int {
	if q.Grade(n) == None {
		return nil
	}
	var out []int
	if gradeTerm(q.whole, false, n) != None && len(q.terms) > 1 {
		out = termPositions(q.whole, false, n)
	} else {
		for i, t := range q.terms {
			out = append(out, termPositions(t, q.ascii[i], n)...)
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
		for i := strings.Index(n.Norm, t); i >= 0; {
			if n.starts[i] {
				return runeSpan(n.Norm, i, len(t))
			}
			next := strings.Index(n.Norm[i+1:], t)
			if next < 0 {
				break
			}
			i += 1 + next
		}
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
		if r == first && (bi == 0 || (n.starts != nil && n.starts[bi])) {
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

// runeSpan returns the rune indices of the bytes s[start:start+n].
func runeSpan(s string, start, n int) []int {
	first := utf8.RuneCountInString(s[:start])
	count := utf8.RuneCountInString(s[start : start+n])
	out := make([]int, count)
	for i := range out {
		out[i] = first + i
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
	type char struct {
		index    int    // in the runes of n.Norm
		syllable string // its part of the full pinyin
		initials string
	}
	var chars []char
	ri := 0
	for _, r := range n.Norm {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			chars = append(chars, char{ri, string(r), string(r)})
		case unicode.Is(unicode.Han, r):
			if readings := pinyin.SinglePinyin(r, usual); len(readings) > 0 {
				chars = append(chars, char{ri, readings[0], firstLetters(pinyin.SinglePinyin(r, initials))})
			}
		}
		ri++
	}
	// By initials: each letter of t is a character's.
	for at := 0; at+len(t) <= len(chars); at++ {
		ok := true
		for j := 0; j < len(t) && ok; j++ {
			ok = strings.IndexByte(chars[at+j].initials, t[j]) >= 0
		}
		if ok {
			out := make([]int, len(t))
			for j := range out {
				out[j] = chars[at+j].index
			}
			return out
		}
	}
	// By the full pinyin: the characters whose syllables t's span covers.
	if i := strings.Index(n.Pinyin.Full, t); i >= 0 {
		var out []int
		pos := 0
		for _, c := range chars {
			end := pos + len(c.syllable)
			if end > i && pos < i+len(t) {
				out = append(out, c.index)
			}
			pos = end
		}
		return out
	}
	return nil
}
