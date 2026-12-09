package main

import (
	"strings"
	"testing"
)

func mustVersions(t *testing.T, ss ...string) []version {
	t.Helper()
	var out []version
	for _, s := range ss {
		v, err := parseVersion(s)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, v)
	}
	return out
}

func TestParseVersion(t *testing.T) {
	for _, s := range []string{"0.1.0", "v0.1.0", "1.20.3", "0.2.0-beta.1", "v0.2.0-beta.12"} {
		v, err := parseVersion(s)
		if err != nil {
			t.Errorf("parseVersion(%q): %v", s, err)
			continue
		}
		if got := "v" + v.String(); got != "v"+strings.TrimPrefix(s, "v") {
			t.Errorf("parseVersion(%q) = %s", s, got)
		}
	}
	for _, s := range []string{"", "1", "0.2", "01.2.3", "1.2.3-rc.1", "1.2.3-beta", "1.2.3-beta.0", "1.2.3-beta.01", "1.2.3+build", " 1.2.3", "99999999999999999999.0.0"} {
		if _, err := parseVersion(s); err == nil {
			t.Errorf("parseVersion(%q) took it", s)
		}
	}
}

func TestCompare(t *testing.T) {
	ordered := mustVersions(t, "0.1.0-beta.1", "0.1.0-beta.2", "0.1.0-beta.10", "0.1.0", "0.1.1-beta.1", "0.1.1", "0.2.0", "1.0.0-beta.1", "1.0.0")
	for i, a := range ordered {
		for j, b := range ordered {
			want := 0
			if i < j {
				want = -1
			} else if i > j {
				want = 1
			}
			if got := a.compare(b); got != want {
				t.Errorf("%s compared with %s = %d, want %d", a, b, got, want)
			}
		}
	}
}

func TestCheckNext(t *testing.T) {
	tagged := mustVersions(t, "0.1.0-beta.1", "0.1.0-beta.2", "0.1.0", "0.2.0-beta.1")
	for _, tc := range []struct {
		next string
		err  string // "" for none
	}{
		{"0.2.0-beta.2", ""},
		{"0.2.0", ""},
		{"0.2.1", ""},
		{"1.0.0-beta.1", ""},
		{"0.2.0-beta.1", "tagged already"},
		{"0.1.0", "tagged already"},
		{"0.2.0-beta.3", "the next beta of 0.2.0 is 0.2.0-beta.2"},
		{"0.3.0-beta.2", "the next beta of 0.3.0 is 0.3.0-beta.1"},
		{"0.1.0-beta.3", "0.1.0 is out"},
		{"0.0.9", "older than v0.2.0-beta.1"},
		{"0.1.1-beta.1", "older than v0.2.0-beta.1"},
	} {
		err := checkNext(mustVersions(t, tc.next)[0], tagged)
		switch {
		case tc.err == "" && err != nil:
			t.Errorf("%s: %v", tc.next, err)
		case tc.err != "" && (err == nil || !strings.Contains(err.Error(), tc.err)):
			t.Errorf("%s: %v, want %q", tc.next, err, tc.err)
		}
	}
	if err := checkNext(mustVersions(t, "0.1.0-beta.1")[0], nil); err != nil {
		t.Errorf("the first beta: %v", err)
	}
	if err := checkNext(mustVersions(t, "0.1.0-beta.2")[0], nil); err == nil {
		t.Error("a first beta numbered 2 was taken")
	}
}

func TestPrevious(t *testing.T) {
	tagged := mustVersions(t, "0.1.0-beta.1", "0.1.0", "0.2.0-beta.1", "0.2.0-beta.2")
	for _, tc := range []struct{ next, want string }{
		{"0.2.0-beta.3", "0.2.0-beta.2"}, // a beta: since the last tag
		{"0.2.0", "0.1.0"},               // a release: since the last release, the betas' commits too
	} {
		got, ok := previous(mustVersions(t, tc.next)[0], tagged)
		if !ok || got.String() != tc.want {
			t.Errorf("previous(%s) = %s, %v, want %s", tc.next, got, ok, tc.want)
		}
	}
	if _, ok := previous(mustVersions(t, "0.1.0")[0], mustVersions(t, "0.1.0-beta.1")); ok {
		t.Error("the first release has a release before it")
	}
	if _, ok := previous(mustVersions(t, "0.1.0-beta.1")[0], nil); ok {
		t.Error("the first beta has a version before it")
	}
}
