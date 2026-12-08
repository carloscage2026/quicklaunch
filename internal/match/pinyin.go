package match

import (
	"strings"
	"unicode"

	"github.com/mozillazg/go-pinyin"
)

var (
	// usual reads a Han character its usual way, without tones.
	usual = pinyin.NewArgs()
	// initials gives the first letter of each of a character's readings.
	initials = func() pinyin.Args {
		a := pinyin.NewArgs()
		a.Style = pinyin.FirstLetter
		a.Heteronym = true
		return a
	}()
)

// ToPinyin returns how a normalized name reads, nil when it has no Han
// characters. The full pinyin takes each character's usual reading, so a
// name whose characters read otherwise there ("重" of 重庆 reads chong,
// usually zhong) is found in full by its usual reading only; its initials
// take every reading.
func ToPinyin(norm string) *Pinyin {
	hasHan := false
	for _, r := range norm {
		if unicode.Is(unicode.Han, r) {
			hasHan = true
			break
		}
	}
	if !hasHan {
		return nil
	}
	var full strings.Builder
	var inits []string
	for _, r := range norm {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			full.WriteRune(r)
			inits = append(inits, string(r))
		case unicode.Is(unicode.Han, r):
			readings := pinyin.SinglePinyin(r, usual)
			if len(readings) == 0 {
				continue // a character the dictionary does not read
			}
			full.WriteString(readings[0])
			inits = append(inits, firstLetters(pinyin.SinglePinyin(r, initials)))
		}
	}
	return &Pinyin{Full: full.String(), Initials: inits}
}

// firstLetters joins the distinct letters of readings, in order.
func firstLetters(readings []string) string {
	var b []byte
	for _, s := range readings {
		if s != "" && strings.IndexByte(string(b), s[0]) < 0 {
			b = append(b, s[0])
		}
	}
	return string(b)
}
