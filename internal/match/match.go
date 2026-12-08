// Package match grades how well a name matches what the user typed: the
// whole name, its start, the start of a word in it, any part of it, the
// pinyin of its Chinese characters, or its letters in order.
//
// Grading allocates nothing, so the file index can grade a million names a
// query: names are prepared once with NewName, queries with NewQuery.
package match

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
	"golang.org/x/text/width"
)

// Level is how well a name matches, lower being better. None is no match.
type Level uint8

// The levels, best first.
const (
	None Level = iota
	// Exact is the whole name: "safari" of Safari.
	Exact
	// Prefix is the start of the name: "saf" of Safari.
	Prefix
	// WordStart is the start of a word in it, after a space, "-", "_",
	// "." or a change to upper case: "code" of "Visual Studio Code",
	// "view" of "TableView".
	WordStart
	// Substring is any part of the name: "far" of Safari.
	Substring
	// PinyinPrefix is the start of the name's pinyin, in full or by its
	// syllables' first letters: "weix" and "wx" of 微信.
	PinyinPrefix
	// PinyinSubstring is any part of the name's pinyin: "xin" or "x" of
	// 微信.
	PinyinSubstring
	// Subsequence is the name's letters in order: "vsc" of "Visual Studio
	// Code".
	Subsequence
)

// String names a level, for tests and logs.
func (l Level) String() string {
	return [...]string{"none", "exact", "prefix", "word start", "substring", "pinyin prefix", "pinyin substring", "subsequence"}[l]
}

// Normalize prepares text for comparison: full-width forms become their
// usual ones (Ａ to A, ： to :), it is composed (NFC), so an é typed as e
// and an accent is one character, and it is in lower case.
func Normalize(s string) string {
	if isPlainASCII(s) {
		return strings.ToLower(s) // the usual case, without the tables
	}
	return strings.ToLower(norm.NFC.String(width.Fold.String(s)))
}

// isPlainASCII reports whether s is ASCII alone, which Normalize only puts
// in lower case.
func isPlainASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= utf8.RuneSelf {
			return false
		}
	}
	return true
}

// Name is a name prepared for matching. Its zero value matches nothing.
type Name struct {
	// Norm is the name normalized.
	Norm string
	// starts marks the bytes of Norm that start a word, beyond the first:
	// nil when there are none.
	starts []bool
	// Pinyin is the pinyin of a name with Chinese characters, nil for
	// others.
	Pinyin *Pinyin
}

// Pinyin is how a name with Chinese characters reads.
type Pinyin struct {
	// Full is the name with each Han character replaced by its usual
	// reading, as "qqyinle" of "QQ音乐". Characters other than letters and
	// digits are left out.
	Full string
	// Initials holds, for each character of Full's source, the letters
	// its readings start with: "zct" for 重 (zhong, chong, tong), "q" for
	// Q. A query matches the initials when each of its letters is among
	// the letters of a character in turn, so "cq" finds 重庆 and "qqyy"
	// finds QQ音乐 (乐 reads le or yue).
	Initials []string
}

// NewName prepares name for matching.
func NewName(name string) Name {
	n := Name{Norm: foldSpaces(Normalize(name))}
	n.starts = wordStarts(name, n.Norm)
	n.Pinyin = ToPinyin(n.Norm)
	return n
}

// foldSpaces turns each run of white space into one space and drops those
// at both ends, as queries have them.
func foldSpaces(s string) string {
	if !needsFold(s) {
		return s
	}
	return strings.Join(strings.Fields(s), " ")
}

// needsFold reports whether s has white space other than single spaces
// between words.
func needsFold(s string) bool {
	prevSpace := true // so a space at the start needs folding
	for _, r := range s {
		space := unicode.IsSpace(r)
		if space && (prevSpace || r != ' ') {
			return true // a run of spaces, one at the start, or a tab
		}
		prevSpace = space
	}
	return prevSpace && s != "" // a space at the end
}

// isSeparator reports whether r separates words in a name.
func isSeparator(r rune) bool {
	switch r {
	case ' ', '-', '_', '.', '(', ')', '[', ']', '·', '/', '+', ',', '&':
		return true
	}
	return unicode.IsSpace(r)
}

// wordStarts marks the bytes of norm that start a word other than the
// first: after a separator, or where orig turns from lower to upper case
// (TableView). Case changes are only seen when normalizing kept orig's
// bytes where they were, as for ASCII names.
func wordStarts(orig, norm string) []bool {
	var starts []bool
	mark := func(i int) {
		if starts == nil {
			starts = make([]bool, len(norm))
		}
		starts[i] = true
	}
	prevSep := false
	for i, r := range norm {
		if i > 0 && prevSep && !isSeparator(r) {
			mark(i)
		}
		prevSep = isSeparator(r)
	}
	if len(orig) == len(norm) && isPlainASCII(orig) {
		for i := 1; i < len(orig); i++ {
			if orig[i-1] >= 'a' && orig[i-1] <= 'z' && orig[i] >= 'A' && orig[i] <= 'Z' {
				mark(i)
			}
		}
	}
	return starts
}

// Query is what the user typed, prepared for grading names.
type Query struct {
	// whole is the normalized query with its spaces folded to one, and
	// terms its words.
	whole string
	terms []string
	// ascii is set for each term that is ASCII letters and digits alone,
	// which pinyin can match.
	ascii []bool
}

// NewQuery prepares text for grading names. A query of several words
// matches a name that has each of them, anywhere and in any order.
func NewQuery(text string) Query {
	terms := strings.Fields(Normalize(text))
	q := Query{whole: strings.Join(terms, " "), terms: terms}
	for _, t := range terms {
		q.ascii = append(q.ascii, isPinyinTerm(t))
	}
	return q
}

// Empty reports whether the query has nothing to match.
func (q Query) Empty() bool { return len(q.terms) == 0 }

// Terms returns the query's words, normalized.
func (q Query) Terms() []string { return q.terms }

func isPinyinTerm(t string) bool {
	for i := 0; i < len(t); i++ {
		if c := t[i]; !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9') {
			return false
		}
	}
	return t != ""
}

// Grade returns how well n matches q, None when it doesn't. A query of
// several words takes the level of its worst word, unless the whole query,
// spaces included, matches better.
func (q *Query) Grade(n *Name) Level {
	if len(q.terms) == 0 || n.Norm == "" {
		return None
	}
	if len(q.terms) == 1 {
		return gradeTerm(q.terms[0], q.ascii[0], n)
	}
	worst := Exact
	for i, t := range q.terms {
		l := gradeTerm(t, q.ascii[i], n)
		if l == None {
			return None
		}
		worst = max(worst, l)
	}
	if whole := gradeTerm(q.whole, false, n); whole != None && whole < worst {
		return whole
	}
	return worst
}

func gradeTerm(t string, pinyinTerm bool, n *Name) Level {
	switch {
	case n.Norm == t:
		return Exact
	case strings.HasPrefix(n.Norm, t):
		return Prefix
	}
	if i := strings.Index(n.Norm, t); i >= 0 {
		if atWordStart(n, t, i) {
			return WordStart
		}
		return Substring
	}
	if p := n.Pinyin; p != nil && pinyinTerm {
		if strings.HasPrefix(p.Full, t) || initialsAt(p.Initials, t, 0) {
			return PinyinPrefix
		}
		if strings.Contains(p.Full, t) || initialsAnywhere(p.Initials, t) {
			return PinyinSubstring
		}
	}
	if subsequence(n.Norm, t) || (n.Pinyin != nil && pinyinTerm && subsequence(n.Pinyin.Full, t)) {
		return Subsequence
	}
	return None
}

// atWordStart reports whether t occurs in n.Norm at the start of a word,
// looking from its first occurrence, at first.
func atWordStart(n *Name, t string, first int) bool {
	if n.starts == nil {
		return false
	}
	for i := first; i >= 0 && i < len(n.Norm); {
		if n.starts[i] {
			return true
		}
		next := strings.Index(n.Norm[i+1:], t)
		if next < 0 {
			return false
		}
		i += 1 + next
	}
	return false
}

// initialsAt reports whether each letter of t is among the initials of the
// characters from at on, in turn.
func initialsAt(initials []string, t string, at int) bool {
	if at+len(t) > len(initials) {
		return false
	}
	for j := 0; j < len(t); j++ {
		if strings.IndexByte(initials[at+j], t[j]) < 0 {
			return false
		}
	}
	return true
}

func initialsAnywhere(initials []string, t string) bool {
	for at := 1; at+len(t) <= len(initials); at++ {
		if initialsAt(initials, t, at) {
			return true
		}
	}
	return false
}

// subsequence reports whether the runes of t appear in s in order.
func subsequence(s, t string) bool {
	for _, r := range t {
		i := strings.IndexRune(s, r)
		if i < 0 {
			return false
		}
		s = s[i+utf8.RuneLen(r):]
	}
	return true
}
