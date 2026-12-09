package ntfs

import (
	"strings"
	"testing"
)

func TestHelperArgsRoundTrip(t *testing.T) {
	a, err := newHelperArgs(4242)
	if err != nil {
		t.Fatal(err)
	}
	line := a.commandLine()
	fields := strings.Fields(line)
	if len(fields) != 4 || fields[0] != HelperFlag {
		t.Fatalf("command line %q", line)
	}
	got, err := parseHelperArgs(fields[1:])
	if err != nil {
		t.Fatal(err)
	}
	if got.pipe != a.pipe || string(got.secret) != string(a.secret) || got.parent != 4242 {
		t.Errorf("parsed %+v, made %+v", got, a)
	}
	if len(a.secret) != secretLen || !strings.HasPrefix(a.pipe, pipePrefix) {
		t.Errorf("secret %d bytes, pipe %q", len(a.secret), a.pipe)
	}
	// Two helpers are never given the same pipe or secret.
	b, _ := newHelperArgs(4242)
	if a.pipe == b.pipe || string(a.secret) == string(b.secret) {
		t.Error("two helpers have the same pipe or secret")
	}
}

func TestParseHelperArgsIsStrict(t *testing.T) {
	good, _ := newHelperArgs(7)
	fields := strings.Fields(good.commandLine())[1:]
	hexOf := func(n int) string { return strings.Repeat("a", n) }
	tests := map[string][]string{
		"no arguments":           nil,
		"too few":                fields[:2],
		"too many":               append(append([]string(nil), fields...), "extra"),
		"a pipe of another":      {`\\.\pipe\evil`, fields[1], fields[2]},
		"a pipe with a path":     {pipePrefix + `..\..\x` + hexOf(10), fields[1], fields[2]},
		"a short pipe":           {pipePrefix + hexOf(2*pipeRandom-1), fields[1], fields[2]},
		"a long pipe":            {pipePrefix + hexOf(2*pipeRandom+1), fields[1], fields[2]},
		"a pipe in capitals":     {pipePrefix + strings.ToUpper(hexOf(2*pipeRandom)), fields[1], fields[2]},
		"a short secret":         {fields[0], hexOf(2*secretLen - 2), fields[2]},
		"a secret not hex":       {fields[0], strings.Repeat("g", 2*secretLen), fields[2]},
		"a process of 0":         {fields[0], fields[1], "0"},
		"a process of -1":        {fields[0], fields[1], "-1"},
		"a process too big":      {fields[0], fields[1], "4294967296"},
		"a process not a number": {fields[0], fields[1], "self"},
		"an empty process":       {fields[0], fields[1], ""},
	}
	for name, args := range tests {
		if _, err := parseHelperArgs(args); err == nil {
			t.Errorf("%s: %q was accepted", name, args)
		}
	}
	if _, err := parseHelperArgs(fields); err != nil {
		t.Errorf("good arguments refused: %v", err)
	}
}
