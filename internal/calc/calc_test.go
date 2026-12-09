package calc

import (
	"context"
	"errors"
	"math"
	"strings"
	"testing"

	"github.com/carloscage2026/quicklaunch/internal/search"
)

func TestEval(t *testing.T) {
	for _, tc := range []struct {
		expr string
		want float64
	}{
		{"(1+2)*3^2", 27},
		{"1+2*3", 7},
		{"10-4-3", 3},
		{"2^3^2", 512}, // ^ groups to the right
		{"-2^2", -4},   // as a mathematician writes it
		{"2^-1", 0.5},
		{"2**10", 1024},
		{"7%3", 1},
		{"-7%3", -1},
		{"10/4", 2.5},
		{" 1 + 2 ", 3},
		{".5+.5", 1},
		{"1e3+1", 1001},
		{"2.5E-1*4", 1},
		{"sqrt(16)", 4},
		{"abs(-3)+1", 4},
		{"round(2.5)", 3},
		{"round(-2.5)", -3},
		{"sin(0)+cos(0)+tan(0)", 1},
		{"ln(e)", 1},
		{"log(1000)", 3},
		{"pi*2", 2 * math.Pi},
		{"SQRT(4)*Pi", 2 * math.Pi},
		{"π/2", math.Pi / 2},
		{"（1＋2）×3", 9}, // as a Chinese input method types it
		{"６÷３−１", 1},
	} {
		got, computed, err := Eval(tc.expr)
		if err != nil || !computed || math.Abs(got-tc.want) > 1e-12 {
			t.Errorf("Eval(%q) = %v, %v, %v; want %v", tc.expr, got, computed, err, tc.want)
		}
	}
}

func TestEvalComputesNothing(t *testing.T) {
	// A number or a constant alone is what the user searches for, as a
	// year, rather than a sum to show first.
	for _, expr := range []string{"2025", "-5", "+5", "--3", "(5)", "pi", "e", "1e3"} {
		if _, computed, err := Eval(expr); err != nil || computed {
			t.Errorf("Eval(%q) computed %v, err %v; want a value computing nothing", expr, computed, err)
		}
	}
}

func TestEvalErrors(t *testing.T) {
	for _, tc := range []struct {
		expr string
		want error
	}{
		{"", ErrSyntax},
		{"report", ErrSyntax},
		{"2024-05-report", ErrSyntax},
		{"1.2.3", ErrSyntax},
		{"1+", ErrSyntax},
		{"(1+2", ErrSyntax},
		{"1+2)", ErrSyntax},
		{"2(3)", ErrSyntax},
		{"2pi", ErrSyntax},
		{"2e", ErrSyntax},
		{"sqrt 4", ErrSyntax},
		{"foo(1)", ErrSyntax},
		{"pi(1)", ErrSyntax},
		{"1,000+1", ErrSyntax},
		{"报告+1", ErrSyntax},
		{strings.Repeat("(", 1000) + "1" + strings.Repeat(")", 1000), ErrSyntax},
		{strings.Repeat("-", 1000) + "1", ErrSyntax},
		{"1/0", ErrDivByZero},
		{"5%0", ErrDivByZero},
		{"0^-1", ErrDivByZero},
		{"10^400", ErrOverflow},
		{"1e400+1", ErrOverflow},
		{"sqrt(-1)", ErrDomain},
		{"ln(0)", ErrDomain},
		{"log(-1)", ErrDomain},
		{"(-8)^(1/3)", ErrDomain},
	} {
		if v, _, err := Eval(tc.expr); !errors.Is(err, tc.want) {
			t.Errorf("Eval(%q) = %v, %v; want %v", tc.expr, v, err, tc.want)
		}
	}
}

// FuzzEval checks that no query makes Eval panic, and that a value it
// returns is a number.
func FuzzEval(f *testing.F) {
	for _, s := range []string{"(1+2)*3^2", "2^-1", "（1＋2）×3", "1e400", "sqrt(-1)", ".", "2e+", "pi(", "--", "1.2.3"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, expr string) {
		v, _, err := Eval(expr)
		if err == nil && (math.IsNaN(v) || math.IsInf(v, 0)) {
			t.Errorf("Eval(%q) = %v without an error", expr, v)
		}
		if err == nil {
			_ = Format(v)
		}
	})
}

func TestFormat(t *testing.T) {
	for _, tc := range []struct {
		v    float64
		want string
	}{
		{27, "27"},
		{-2.5, "-2.5"},
		{0.1 + 0.2, "0.3"},
		{1.1 * 1.1 * 100, "121"},
		{1.0 / 3, "0.333333333333"},
		{2.0 / 3, "0.666666666667"},
		{math.Copysign(0, -1), "0"},
		{123456.789, "123456.789"},
		{math.Pi, "3.14159265359"},
		{1099511627776, "1099511627776"}, // 2^40, whole, is written in full
		{1e15, "1e15"},
		{1 << 60, "1.15292150461e18"},
		{0.0001, "0.0001"},
		{1.5e-7, "1.5e-7"},
		{-1.5e-7, "-1.5e-7"},
	} {
		if got := Format(tc.v); got != tc.want {
			t.Errorf("Format(%v) = %q, want %q", tc.v, got, tc.want)
		}
	}
}

func TestProvider(t *testing.T) {
	var p Provider
	rs, err := p.Search(context.Background(), search.Query{Text: " (1+2)*3^2 "})
	want := search.Result{ID: "calc", Kind: search.KindCalc, Title: "27", Detail: "(1+2)*3^2", Rank: -2}
	if err != nil || len(rs) != 1 || rs[0] != want {
		t.Fatalf("Search = %+v, %v; want %+v", rs, err, want)
	}
	for _, q := range []string{"2025", "1/0", "safari", ""} {
		if rs, err := p.Search(context.Background(), search.Query{Text: q}); err != nil || len(rs) != 0 {
			t.Errorf("Search(%q) = %+v, %v; want nothing", q, rs, err)
		}
	}
}

// files finds a file whose name is the query, as the index would.
type files struct{}

func (files) Search(_ context.Context, q search.Query) ([]search.Result, error) {
	return []search.Result{{ID: "path:/x/" + q.Text, Kind: search.KindFile, Title: q.Text, Path: "/x/" + q.Text}}, nil
}

func TestRanksFirst(t *testing.T) {
	e := search.NewEngine(search.DefaultLimit, files{}, Provider{})
	rs, err := e.Search(context.Background(), "2024-05")
	if err != nil || len(rs) != 2 || rs[0].Kind != search.KindCalc || rs[0].Title != "2019" {
		t.Errorf("Search(2024-05) = %+v, %v; want the calculation, then the file", rs, err)
	}
}
