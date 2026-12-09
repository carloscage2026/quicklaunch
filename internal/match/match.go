// Package match grades how well a name matches what the user typed: the
// whole name, its start, the start of its pinyin, the start of a word in
// it, any part of it or of its pinyin, or its letters in order.
//
// Grading allocates nothing, so the file index can grade a million names a
// query: names are prepared once with NewName (or made from prepared parts
// with MakeName, as the index does), queries with NewQuery.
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
	// PinyinPrefix is the start of the name's pinyin, in full or by its
	// syllables' first letters: "weix" and "wx" of 微信. It ranks with the
	// start of a name rather than after any part of one: on a disk of
	// English names, a query of initials such as "bg" is part of hundreds
	// of them, which would bury 报告.txt.
	PinyinPrefix
	// WordStart is the start of a word in it, after a space, "-", "_",
	// "." or a change to upper case: "code" of "Visual Studio Code",
	// "view" of "TableView".
	WordStart
	// Substring is any part of the name: "far" of Safari.
	Substring
	// PinyinSubstring is any part of the name's pinyin: "xin" or "x" of
	// 微信.
	PinyinSubstring
	// Subsequence is the name's letters in order: "vsc" of "Visual Studio
	// Code".
	Subsequence
)

// Rank orders levels for results, lower first. The start of a name's
// pinyin ranks with the start of a name, and any part of its pinyin with
// any part of a name: "bg" means 报告.txt as much as bg.png, and what
// decides between them is where they are.
func (l Level) Rank() int {
	switch l {
	case Exact:
		return 0
	case Prefix, PinyinPrefix:
		return 1
	case WordStart:
		return 2
	case Substring, PinyinSubstring:
		return 3
	case Subsequence:
		return 4
	}
	return 5
}

// String names a level, for tests and logs.
func (l Level) String() string {
	return [...]string{"none", "exact", "prefix", "pinyin prefix", "word start", "substring", "pinyin substring", "subsequence"}[l]
}

// Normalize prepares text for comparison: full-width forms become their
// usual ones (Ａ to A, ： to :), it is composed (NFC), so an é typed as e
// and an accent is one character, it is in lower case, and each run of
// white space is one space, none at the ends.
func Normalize(s string) string {
	if isPlainASCII(s) {
		return foldSpaces(strings.ToLower(s)) // the usual case, without the tables
	}
	if needsWidthFold(s) {
		s = width.Fold.String(s)
	}
	if !norm.NFC.IsNormalString(s) {
		s = norm.NFC.String(s)
	}
	return foldSpaces(strings.ToLower(s))
}

// needsWidthFold reports whether s has full-width or half-width forms that
// width.Fold changes, so names without them skip its allocations.
func needsWidthFold(s string) bool {
	for _, r := range s {
		if r >= 0x1100 && width.LookupRune(r).Folded() != 0 {
			return true
		}
	}
	return false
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

// foldSpaces turns each run of white space into one space and drops those
// at both ends.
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

// Name is a name prepared for matching. Its zero value matches nothing.
// It holds only strings, so a name the index keeps costs no memory beyond
// the bytes it shares with other names.
type Name struct {
	// Norm is the name normalized.
	Norm string
	// Case is the original name when its case marks words that Norm no
	// longer shows, as "TableView": an ASCII name with a lower case letter
	// followed by an upper case one. It is "" otherwise.
	Case string
	// Pinyin is how a name with Chinese characters reads, nil for others.
	Pinyin *Pinyin
}

// Pinyin is how a name with Chinese characters reads.
type Pinyin struct {
	// Full is the name with each Han character replaced by its usual
	// reading, as "qqyinle" of "QQ音乐". Characters other than letters and
	// digits are left out.
	Full string
	// Initials holds, for each character Full reads, the letters its
	// readings start with, a bit per letter from a (bit 0) to z, and the
	// digit itself for a digit: zhong, chong and tong of 重 give z, c and
	// t. A query matches the initials when each of its letters is among
	// the letters of a character in turn, so "cq" finds 重庆 and "qqyy"
	// finds QQ音乐 (乐 reads le or yue).
	Initials []uint32
}

// digitBit marks a digit's initial in Pinyin.Initials, above z's bit.
const digitBit = 1 << 26

// initialOf returns the bit of a query byte in Pinyin.Initials: its letter,
// or the digit, 0 for anything else.
func initialOf(c byte) uint32 {
	switch {
	case c >= 'a' && c <= 'z':
		return 1 << (c - 'a')
	case c >= '0' && c <= '9':
		return digitBit | uint32(c-'0')<<27
	}
	return 0
}

// matchesInitial reports whether a query byte is among a character's
// initials.
func matchesInitial(set uint32, c byte) bool {
	bit := initialOf(c)
	if bit&digitBit != 0 {
		return set == bit
	}
	return bit != 0 && set&digitBit == 0 && set&bit != 0
}

// NewName prepares name for matching.
func NewName(name string) Name {
	n := Name{Norm: Normalize(name)}
	if HasCaseWords(name) && len(name) == len(n.Norm) {
		n.Case = name
	}
	n.Pinyin = ToPinyin(n.Norm)
	return n
}

// MakeName returns the Name of prepared parts, as the index keeps them:
// norm is Normalize's, cased the original when HasCaseWords says so ("" if
// not), and py ToPinyin's.
func MakeName(norm, cased string, py *Pinyin) Name {
	return Name{Norm: norm, Case: cased, Pinyin: py}
}

// HasCaseWords reports whether name is ASCII with a lower case letter
// followed by an upper case one, whose case marks a word ("TableView").
func HasCaseWords(name string) bool {
	if !isPlainASCII(name) {
		return false
	}
	for i := 1; i < len(name); i++ {
		if isLower(name[i-1]) && isUpper(name[i]) {
			return true
		}
	}
	return false
}

func isLower(c byte) bool { return c >= 'a' && c <= 'z' }
func isUpper(c byte) bool { return c >= 'A' && c <= 'Z' }

// isSeparator reports whether the byte before a word separates it.
func isSeparator(c byte) bool {
	switch c {
	case ' ', '-', '_', '.', '(', ')', '[', ']', '/', '+', ',', '&', '@', '#', '~':
		return true
	}
	return false
}

// startsWord reports whether the byte at i of n.Norm starts a word other
// than the first.
func (n *Name) startsWord(i int) bool {
	if i <= 0 || i >= len(n.Norm) {
		return false
	}
	if isSeparator(n.Norm[i-1]) && !isSeparator(n.Norm[i]) {
		return true
	}
	if r, _ := utf8.DecodeLastRuneInString(n.Norm[:i]); r == '·' || r == '・' || r == '　' {
		return true
	}
	return n.Case != "" && isLower(n.Case[i-1]) && isUpper(n.Case[i])
}

// Query is what the user typed, prepared for grading names.
type Query struct {
	// whole is the normalized query, and terms its words.
	whole string
	terms []string
	// pinyin is set for each term that is ASCII letters and digits alone,
	// which pinyin can match.
	pinyin []bool
}

// NewQuery prepares text for grading names. A query of several words
// matches a name that has each of them, anywhere and in any order.
func NewQuery(text string) Query {
	whole := Normalize(text)
	terms := strings.Fields(whole)
	q := Query{whole: whole, terms: terms}
	for _, t := range terms {
		q.pinyin = append(q.pinyin, isPinyinTerm(t))
	}
	return q
}

// Empty reports whether the query has nothing to match.
func (q *Query) Empty() bool { return len(q.terms) == 0 }

// Terms returns the query's words, normalized.
func (q *Query) Terms() []string { return q.terms }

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
		return gradeTerm(q.terms[0], q.pinyin[0], n)
	}
	worst := Exact
	for i, t := range q.terms {
		l := gradeTerm(t, q.pinyin[i], n)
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
		if wordStartAt(n, t, i) >= 0 {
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

// wordStartAt returns the first index, from first on, at which t occurs in
// n.Norm at the start of a word, -1 for none.
func wordStartAt(n *Name, t string, first int) int {
	for i := first; i >= 0; {
		if n.startsWord(i) {
			return i
		}
		next := strings.Index(n.Norm[i+1:], t)
		if next < 0 {
			return -1
		}
		i += 1 + next
	}
	return -1
}

// initialsAt reports whether each letter of t is among the initials of the
// characters from at on, in turn.
func initialsAt(initials []uint32, t string, at int) bool {
	if at+len(t) > len(initials) {
		return false
	}
	for j := 0; j < len(t); j++ {
		if !matchesInitial(initials[at+j], t[j]) {
			return false
		}
	}
	return true
}

func initialsAnywhere(initials []uint32, t string) bool {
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
