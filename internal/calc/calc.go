// Package calc evaluates the arithmetic typed in the panel, as "(1+2)*3^2":
// numbers, + - * / % ^, parentheses, the functions sqrt, abs, round, sin,
// cos, tan, ln and log, and the constants pi and e. It parses by recursive
// descent over float64 and has no variables, so a query only computes.
// Its Provider shows the value above the other results.
package calc

import (
	"context"
	"errors"
	"math"
	"strconv"
	"strings"
	"unicode"

	"golang.org/x/text/width"

	"github.com/carloscage2026/quicklaunch/internal/search"
)

// Errors of Eval.
var (
	ErrSyntax    = errors.New("calc: not an expression")
	ErrDivByZero = errors.New("calc: division by zero")
	ErrOverflow  = errors.New("calc: the number is too large")
	ErrDomain    = errors.New("calc: the function has no value there")
)

// maxDepth bounds how deep parentheses, signs and powers nest, so that a
// pasted wall of them costs little.
const maxDepth = 100

// functions take one argument: sin, cos and tan in radians, log in base
// 10 and ln in base e. round rounds half away from zero.
var functions = map[string]func(float64) float64{
	"sqrt": math.Sqrt, "abs": math.Abs, "round": math.Round,
	"sin": math.Sin, "cos": math.Cos, "tan": math.Tan,
	"ln": math.Log, "log": math.Log10,
}

var constants = map[string]float64{"pi": math.Pi, "e": math.E}

// symbols are the signs typed for operators, as the parser reads them, after
// width.Fold has made full-width forms, as （ and ＋, ASCII: input methods
// type those in Chinese.
var symbols = strings.NewReplacer("×", "*", "÷", "/", "−", "-", "π", "pi", "**", "^")

// Eval returns the value of expr, and whether it computes anything. A
// number or a constant alone, with or without signs and parentheses, as
// "2025", "-5" or "pi", computes nothing.
func Eval(expr string) (v float64, computed bool, err error) {
	p := &parser{s: symbols.Replace(width.Fold.String(expr))}
	if v, err = p.expr(); err != nil {
		return 0, false, err
	}
	if p.peek() != 0 {
		return 0, false, ErrSyntax // what follows an expression, as in "1+2)"
	}
	return v, p.ops > 0, nil
}

// parser reads an expression from the start of s, computing as it goes.
type parser struct {
	s     string // what is left to read
	depth int
	// ops counts the operators and the functions applied, but not signs:
	// an expression without any computes nothing.
	ops int
}

// peek returns the next sign, past spaces, 0 at the end.
func (p *parser) peek() byte {
	p.s = strings.TrimLeftFunc(p.s, unicode.IsSpace)
	if p.s == "" {
		return 0
	}
	return p.s[0]
}

// enter goes a level deeper, failing past maxDepth. The parse ends at the
// first error, so the levels need leaving only on success.
func (p *parser) enter() error {
	if p.depth++; p.depth > maxDepth {
		return ErrSyntax
	}
	return nil
}

// result counts an operation, and checks that its value is a number.
func (p *parser) result(v float64) (float64, error) {
	p.ops++
	switch {
	case math.IsInf(v, 0):
		return 0, ErrOverflow
	case math.IsNaN(v):
		return 0, ErrDomain
	}
	return v, nil
}

// expr = term {("+" | "-") term}
func (p *parser) expr() (float64, error) {
	v, err := p.term()
	for err == nil {
		op := p.peek()
		if op != '+' && op != '-' {
			break
		}
		p.s = p.s[1:]
		var w float64
		if w, err = p.term(); err != nil {
			break
		}
		if op == '-' {
			w = -w
		}
		v, err = p.result(v + w)
	}
	return v, err
}

// term = unary {("*" | "/" | "%") unary}, % being the remainder, with the
// sign of the dividend.
func (p *parser) term() (float64, error) {
	v, err := p.unary()
	for err == nil {
		op := p.peek()
		if op != '*' && op != '/' && op != '%' {
			break
		}
		p.s = p.s[1:]
		var w float64
		if w, err = p.unary(); err != nil {
			break
		}
		switch {
		case op == '*':
			v, err = p.result(v * w)
		case w == 0:
			err = ErrDivByZero
		case op == '/':
			v, err = p.result(v / w)
		default:
			v, err = p.result(math.Mod(v, w))
		}
	}
	return v, err
}

// unary = ("+" | "-") unary | power. A sign applies to a power, as a
// mathematician writes: -2^2 is -4.
func (p *parser) unary() (float64, error) {
	op := p.peek()
	if op != '+' && op != '-' {
		return p.power()
	}
	p.s = p.s[1:]
	if err := p.enter(); err != nil {
		return 0, err
	}
	v, err := p.unary()
	p.depth--
	if op == '-' {
		v = -v
	}
	return v, err
}

// power = primary ["^" unary]: 2^3^2 is 2^9, and 2^-1 a half.
func (p *parser) power() (float64, error) {
	v, err := p.primary()
	if err != nil || p.peek() != '^' {
		return v, err
	}
	p.s = p.s[1:]
	if err := p.enter(); err != nil {
		return 0, err
	}
	w, err := p.unary()
	p.depth--
	switch {
	case err != nil:
		return 0, err
	case v == 0 && w < 0:
		return 0, ErrDivByZero
	}
	return p.result(math.Pow(v, w))
}

// primary = number | constant | function group | group
func (p *parser) primary() (float64, error) {
	switch c := p.peek(); {
	case c == '(':
		p.s = p.s[1:]
		return p.group()
	case c >= '0' && c <= '9' || c == '.':
		return p.number()
	case isLetter(c):
		return p.name()
	}
	return 0, ErrSyntax
}

// group = "(" expr ")", read past its "(".
func (p *parser) group() (float64, error) {
	if err := p.enter(); err != nil {
		return 0, err
	}
	v, err := p.expr()
	switch {
	case err != nil:
		return 0, err
	case p.peek() != ')':
		return 0, ErrSyntax
	}
	p.s = p.s[1:]
	p.depth--
	return v, nil
}

// number reads digits with a point, as 2.5 or .5, and an exponent, as in
// 1e3. An "e" without digits after it is not the number's, as in "2e".
func (p *parser) number() (float64, error) {
	n := digits(p.s)
	if n < len(p.s) && p.s[n] == '.' {
		n += 1 + digits(p.s[n+1:])
	}
	if n < len(p.s) && (p.s[n] == 'e' || p.s[n] == 'E') {
		m := n + 1
		if m < len(p.s) && (p.s[m] == '+' || p.s[m] == '-') {
			m++
		}
		if d := digits(p.s[m:]); d > 0 {
			n = m + d
		}
	}
	lit := p.s[:n]
	p.s = p.s[n:]
	v, err := strconv.ParseFloat(lit, 64)
	switch {
	case errors.Is(err, strconv.ErrRange) && math.IsInf(v, 0):
		return 0, ErrOverflow // a number too small is 0, without an error
	case err != nil:
		return 0, ErrSyntax // a point alone
	}
	return v, nil
}

// name reads a constant, or a function applied to a group.
func (p *parser) name() (float64, error) {
	n := 0
	for n < len(p.s) && isLetter(p.s[n]) {
		n++
	}
	name := strings.ToLower(p.s[:n])
	p.s = p.s[n:]
	if v, ok := constants[name]; ok {
		return v, nil
	}
	fn, ok := functions[name]
	if !ok || p.peek() != '(' {
		return 0, ErrSyntax
	}
	p.s = p.s[1:]
	x, err := p.group()
	if err != nil {
		return 0, err
	}
	v, err := p.result(fn(x))
	if err != nil {
		return 0, ErrDomain // ln(0) is -Inf: no value rather than too large
	}
	return v, nil
}

func digits(s string) int {
	n := 0
	for n < len(s) && s[n] >= '0' && s[n] <= '9' {
		n++
	}
	return n
}

func isLetter(c byte) bool { return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' }

// Format writes v as the panel shows it and copies it: a whole number in
// full up to 15 digits, others to 12 significant digits, which hides the
// error of binary fractions (0.1+0.2 shows 0.3), with an exponent for
// the very large and the very small, as 1.5e-7.
func Format(v float64) string {
	if v == 0 {
		return "0" // -0 too
	}
	if v == math.Trunc(v) && math.Abs(v) < 1e15 {
		return strconv.FormatFloat(v, 'f', -1, 64)
	}
	s := strconv.FormatFloat(v, 'g', 12, 64)
	mant, exp, ok := strings.Cut(s, "e")
	if !ok {
		return s
	}
	sign := ""
	if exp[0] == '-' {
		sign = "-"
	}
	return mant + "e" + sign + strings.TrimLeft(exp[1:], "0")
}

// Provider is the calculator's search.Provider: a query that computes, as
// "(1+2)*3^2", shows its value above every other result. A number alone,
// as a year, finds what has it in its name instead.
type Provider struct{}

// Search returns the value of what q computes, as a result whose Title is
// the value and Detail the expression.
func (Provider) Search(_ context.Context, q search.Query) ([]search.Result, error) {
	expr := strings.TrimSpace(q.Text)
	v, computed, err := Eval(expr)
	if err != nil || !computed {
		return nil, nil // no arithmetic, or no value, as 1/0's: the other providers answer
	}
	// Above any match, a bare keyword's (-1) too.
	return []search.Result{{ID: "calc", Kind: search.KindCalc, Title: Format(v), Detail: expr, Rank: -2}}, nil
}
