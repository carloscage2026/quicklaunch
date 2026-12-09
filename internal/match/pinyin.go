package match

import (
	"strings"
	"sync"
	"unicode"

	"github.com/mozillazg/go-pinyin"
)

var (
	// usual reads a Han character its usual way, without tones.
	usual = pinyin.NewArgs()
	// firstLetters gives the first letter of each of a character's
	// readings.
	firstLetters = func() pinyin.Args {
		a := pinyin.NewArgs()
		a.Style = pinyin.FirstLetter
		a.Heteronym = true
		return a
	}()
)

// reading is how a Han character reads: its usual syllable, and the first
// letters of all its readings as Pinyin.Initials keeps them. full is ""
// for a character the dictionary does not read.
type reading struct {
	full     string
	initials uint32
}

// readings keeps what the dictionary said of each character, which a
// million names repeat: go-pinyin runs regular expressions on each call.
var readings = struct {
	sync.RWMutex
	m map[rune]reading
}{m: map[rune]reading{}}

// readingOf returns how Han character r reads. It is safe for concurrent
// use.
func readingOf(r rune) reading {
	readings.RLock()
	rd, ok := readings.m[r]
	readings.RUnlock()
	if ok {
		return rd
	}
	if syl := pinyin.SinglePinyin(r, usual); len(syl) > 0 {
		rd.full = syl[0]
		for _, l := range pinyin.SinglePinyin(r, firstLetters) {
			if l != "" {
				rd.initials |= initialOf(l[0])
			}
		}
	}
	readings.Lock()
	readings.m[r] = rd
	readings.Unlock()
	return rd
}

// isHan reports whether r is a Chinese character.
func isHan(r rune) bool { return r >= 0x2e80 && unicode.Is(unicode.Han, r) }

// HasHan reports whether s has Chinese characters, which ToPinyin reads.
func HasHan(s string) bool {
	for _, r := range s {
		if isHan(r) {
			return true
		}
	}
	return false
}

// syllable is how one character of a name reads.
type syllable struct {
	rune     int // the character's index among the runes of the name
	full     string
	initials uint32
}

// syllables reads the characters of a normalized name that pinyin covers:
// ASCII letters and digits as themselves, Han characters by their usual
// reading and every reading's first letter.
func syllables(norm string) []syllable {
	var out []syllable
	ri := 0
	for _, r := range norm {
		switch {
		case r < 0x80 && (r >= 'a' && r <= 'z' || r >= '0' && r <= '9'):
			out = append(out, syllable{ri, asciiStrings[r], initialOf(byte(r))})
		case isHan(r):
			if rd := readingOf(r); rd.full != "" {
				out = append(out, syllable{ri, rd.full, rd.initials})
			}
		}
		ri++
	}
	return out
}

// asciiStrings holds the one-byte strings of ASCII, so a syllable of a
// letter or a digit allocates nothing.
var asciiStrings = func() (s [128]string) {
	for i := range s {
		s[i] = string(rune(i))
	}
	return
}()

// ToPinyin returns how a normalized name reads, nil when it has no Han
// characters. The full pinyin takes each character's usual reading, so a
// name whose characters read otherwise there ("重" of 重庆 reads chong,
// usually zhong) is found in full by its usual reading only; its initials
// take every reading.
func ToPinyin(norm string) *Pinyin {
	if !HasHan(norm) {
		return nil
	}
	var full strings.Builder
	var inits []uint32
	for _, r := range norm {
		switch {
		case r < 0x80 && (r >= 'a' && r <= 'z' || r >= '0' && r <= '9'):
			full.WriteByte(byte(r))
			inits = append(inits, initialOf(byte(r)))
		case isHan(r):
			if rd := readingOf(r); rd.full != "" {
				full.WriteString(rd.full)
				inits = append(inits, rd.initials)
			}
		}
	}
	return &Pinyin{Full: full.String(), Initials: inits}
}
