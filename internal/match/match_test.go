package match

import (
	"fmt"
	"slices"
	"testing"
)

func TestGrade(t *testing.T) {
	for _, tc := range []struct {
		name, query string
		want        Level
	}{
		{"Safari", "safari", Exact},
		{"Safari", "SAF", Prefix},
		{"Visual Studio Code", "code", WordStart},
		{"Visual Studio Code", "stu", WordStart},
		{"TableView", "view", WordStart},
		{"my-notes_v2.txt", "notes", WordStart},
		{"my-notes_v2.txt", "v2", WordStart},
		{"my-notes_v2.txt", "txt", WordStart},
		{"TableView", "able", Substring},
		{"Safari", "far", Substring},
		{"Visual Studio Code", "vsc", Subsequence},
		{"Safari", "xyz", None},
		{"Safari", "", None},
		{"Safari", "   ", None},

		// Several words: each must match, the worst decides, unless the
		// whole query matches better.
		{"Visual Studio Code", "visual studio", Prefix},
		{"Visual Studio Code", "studio code", WordStart},
		{"Visual Studio Code", "code visual", WordStart},
		{"Visual Studio Code", "code vsc", Subsequence},
		{"Visual Studio Code", "code xyz", None},
		{"Visual   Studio", "visual studio", Exact}, // runs of spaces fold

		// Pinyin, in full and by initials, every reading of a polyphone.
		{"微信", "wx", PinyinPrefix},
		{"微信", "weixin", PinyinPrefix},
		{"微信", "weix", PinyinPrefix},
		{"微信", "xin", PinyinSubstring},
		{"微信", "x", PinyinSubstring},
		{"微信", "wxin", Subsequence},
		{"微信", "微", Prefix},
		{"微信", "信", Substring},
		{"重庆", "cq", PinyinPrefix},
		{"重庆", "zq", PinyinPrefix},
		{"重庆", "zhongqing", PinyinPrefix},
		{"重庆", "chongqing", None}, // the full pinyin reads the usual way only
		{"QQ音乐", "qqyy", PinyinPrefix},
		{"QQ音乐", "qqyl", PinyinPrefix},
		{"QQ音乐", "qqyinle", PinyinPrefix},
		{"QQ音乐", "qq", Prefix},
		{"QQ音乐", "yy", PinyinSubstring},
		{"报告.txt", "bg", PinyinPrefix},
		{"报告.txt", "txt", WordStart},
		{"项目 计划", "xmjh", PinyinPrefix},
		{"项目 计划", "jh", PinyinSubstring},
		{"微信", "w-x", None}, // pinyin takes letters and digits alone

		// Normalization: composed accents, full-width forms, case.
		{"Café", "cafe\u0301", Exact},
		{"cafe\u0301 menu", "café", Prefix},
		{"ＱＱ Music", "qq", Prefix},
		{"QQ Music", "ＱＱ", Prefix},
		{"ÉCOLE", "école", Exact},
	} {
		t.Run(fmt.Sprintf("%s/%s", tc.name, tc.query), func(t *testing.T) {
			n := NewName(tc.name)
			q := NewQuery(tc.query)
			if got := q.Grade(&n); got != tc.want {
				t.Errorf("Grade(%q, %q) = %v, want %v", tc.query, tc.name, got, tc.want)
			}
		})
	}
}

// TestLevelsOrderResults checks that the levels rank names as a user
// expects for one query.
func TestLevelsOrderResults(t *testing.T) {
	names := []string{"Visual Studio Code", "Codex", "Xcode", "code", "Notes (code)", "ccoodde"}
	q := NewQuery("code")
	slices.SortStableFunc(names, func(a, b string) int {
		na, nb := NewName(a), NewName(b)
		return int(q.Grade(&na)) - int(q.Grade(&nb))
	})
	want := []string{"code", "Codex", "Visual Studio Code", "Notes (code)", "Xcode", "ccoodde"}
	if !slices.Equal(names, want) {
		t.Errorf("order %q, want %q", names, want)
	}
}

func TestNormalize(t *testing.T) {
	for in, want := range map[string]string{
		"Safari":       "safari",
		"ＡＢＣ１２３":       "abc123",
		"e\u0301":      "é",
		"微信":           "微信",
		"Ｑｕｉｃｋ　Ｌａｕｎｃｈ": "quick launch",
		"Ünïcödé":      "ünïcödé",
	} {
		if got := Normalize(in); got != want {
			t.Errorf("Normalize(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestFoldSpaces(t *testing.T) {
	for in, want := range map[string]string{
		"a b":   "a b",
		"a  b":  "a b",
		" a":    "a",
		"a ":    "a",
		"a\tb":  "a b",
		"":      "",
		"  ":    "",
		"微信 文件": "微信 文件",
	} {
		if got := foldSpaces(in); got != want {
			t.Errorf("foldSpaces(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestToPinyin(t *testing.T) {
	if p := ToPinyin("safari"); p != nil {
		t.Errorf("ToPinyin(safari) = %+v, want nil", p)
	}
	p := ToPinyin(Normalize("QQ音乐 2"))
	if p == nil || p.Full != "qqyinle2" || !slices.Equal(p.Initials, []string{"q", "q", "y", "ly", "2"}) {
		t.Errorf("ToPinyin(QQ音乐 2) = %+v", p)
	}
	if p := ToPinyin("重"); p == nil || p.Full != "zhong" || !slices.Equal(p.Initials, []string{"zct"}) {
		t.Errorf("ToPinyin(重) = %+v", p)
	}
}

func TestQueryTerms(t *testing.T) {
	q := NewQuery("  Visual   STUDIO ")
	if !slices.Equal(q.Terms(), []string{"visual", "studio"}) || q.Empty() {
		t.Errorf("terms %q", q.Terms())
	}
	if !NewQuery(" \t").Empty() {
		t.Error("a blank query is not empty")
	}
}

func TestLevelString(t *testing.T) {
	if Exact.String() != "exact" || Subsequence.String() != "subsequence" || None.String() != "none" {
		t.Error("Level.String")
	}
}

// TestGradeAllocatesNothing keeps the index's hot path free of garbage.
func TestGradeAllocatesNothing(t *testing.T) {
	names := []Name{NewName("Visual Studio Code"), NewName("QQ音乐"), NewName("重庆火锅.md"), NewName("TableView.swift")}
	queries := []Query{NewQuery("vsc"), NewQuery("qqyy"), NewQuery("studio code"), NewQuery("cq"), NewQuery("view"), NewQuery("zzz")}
	allocs := testing.AllocsPerRun(100, func() {
		for i := range queries {
			for j := range names {
				queries[i].Grade(&names[j])
			}
		}
	})
	if allocs != 0 {
		t.Errorf("Grade allocated %v times a run, want 0", allocs)
	}
}

func BenchmarkGrade(b *testing.B) {
	var names []Name
	for i := range 10_000 {
		switch i % 4 {
		case 0:
			names = append(names, NewName(fmt.Sprintf("Project Report %d.docx", i)))
		case 1:
			names = append(names, NewName(fmt.Sprintf("TableViewController%d.swift", i)))
		case 2:
			names = append(names, NewName(fmt.Sprintf("项目计划书-%d.xlsx", i)))
		default:
			names = append(names, NewName(fmt.Sprintf("IMG_%04d.JPG", i)))
		}
	}
	for _, query := range []string{"report", "tvc", "xmjh", "img 12", "zzzz"} {
		b.Run(query, func(b *testing.B) {
			q := NewQuery(query)
			b.ReportAllocs()
			for b.Loop() {
				for i := range names {
					q.Grade(&names[i])
				}
			}
		})
	}
}

func TestPositions(t *testing.T) {
	for _, tc := range []struct {
		name, query string
		want        []int
	}{
		{"Safari", "saf", []int{0, 1, 2}},
		{"Safari", "safari", []int{0, 1, 2, 3, 4, 5}},
		{"Visual Studio Code", "code", []int{14, 15, 16, 17}},
		{"Notes (code)", "cod", []int{7, 8, 9}},
		{"TableView", "able", []int{1, 2, 3, 4}},
		{"Visual Studio Code", "vsc", []int{0, 7, 14}},
		{"Visual Studio Code", "studio vis", []int{0, 1, 2, 7, 8, 9, 10, 11, 12}},
		{"Visual Studio Code", "visual studio", []int{0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12}},
		{"微信", "wx", []int{0, 1}},
		{"微信", "xin", []int{1}},
		{"微信", "weix", []int{0, 1}},
		{"我的微信", "微信", []int{2, 3}},
		{"QQ音乐", "qqyy", []int{0, 1, 2, 3}},
		{"报告 2026.txt", "bg", []int{0, 1}},
		{"Safari", "xyz", nil},
	} {
		n := NewName(tc.name)
		q := NewQuery(tc.query)
		if got := q.Positions(&n); !slices.Equal(got, tc.want) {
			t.Errorf("Positions(%q, %q) = %v, want %v", tc.query, tc.name, got, tc.want)
		}
	}
}
