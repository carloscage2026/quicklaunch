package main

import (
	"cmp"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// version is a version of Quicklaunch: a release X.Y.Z, or a beta
// X.Y.Z-beta.N that comes before it.
type version struct {
	major, minor, patch int
	beta                int // N of a beta, 0 for a release
}

var versionPattern = regexp.MustCompile(`^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(?:-beta\.([1-9][0-9]*))?$`)

// parseVersion reads X.Y.Z or X.Y.Z-beta.N, with or without a leading v.
func parseVersion(s string) (version, error) {
	m := versionPattern.FindStringSubmatch(strings.TrimPrefix(s, "v"))
	if m == nil {
		return version{}, fmt.Errorf("%q is not a version: write X.Y.Z for a release, X.Y.Z-beta.N for a beta", s)
	}
	var n [4]int
	for i, part := range m[1:] {
		if part == "" {
			continue // a release has no beta number
		}
		v, err := strconv.Atoi(part)
		if err != nil {
			return version{}, fmt.Errorf("%q is not a version: %w", s, err)
		}
		n[i] = v
	}
	return version{n[0], n[1], n[2], n[3]}, nil
}

func (v version) String() string {
	s := fmt.Sprintf("%d.%d.%d", v.major, v.minor, v.patch)
	if v.beta > 0 {
		s += fmt.Sprintf("-beta.%d", v.beta)
	}
	return s
}

// isBeta reports whether v is a beta.
func (v version) isBeta() bool { return v.beta > 0 }

// release returns the release v is a beta of, or v.
func (v version) release() version {
	v.beta = 0
	return v
}

// compare orders versions as semantic versioning does: a release comes
// after its betas.
func (v version) compare(o version) int {
	if c := cmp.Or(cmp.Compare(v.major, o.major), cmp.Compare(v.minor, o.minor), cmp.Compare(v.patch, o.patch)); c != 0 {
		return c
	}
	switch {
	case v.beta == o.beta:
		return 0
	case v.beta == 0:
		return 1
	case o.beta == 0:
		return -1
	}
	return cmp.Compare(v.beta, o.beta)
}

// checkNext reports why v cannot be the next version after the tagged
// ones: a version is used once, versions only go up, and the betas of a
// release come before it, numbered from 1 without gaps.
func checkNext(v version, tagged []version) error {
	latest, nextBeta := version{}, 1
	for _, t := range tagged {
		switch {
		case t == v:
			return fmt.Errorf("v%s is tagged already: a version is never used twice", v)
		case v.isBeta() && t == v.release():
			return fmt.Errorf("%s is out, so it has no more betas: the next ones are of a later version", t)
		case t.isBeta() && t.release() == v.release():
			nextBeta = max(nextBeta, t.beta+1)
		}
		if t.compare(latest) > 0 {
			latest = t
		}
	}
	if len(tagged) > 0 && v.compare(latest) < 0 {
		return fmt.Errorf("%s is older than v%s, the latest version", v, latest)
	}
	if v.isBeta() && v.beta != nextBeta {
		return fmt.Errorf("the next beta of %s is %s-beta.%d", v.release(), v.release(), nextBeta)
	}
	return nil
}

// previous returns the version whose commits v leaves out, false for none:
// for a beta the latest version, for a release the latest release, so a
// release lists what its betas brought too.
func previous(v version, tagged []version) (version, bool) {
	var prev version
	found := false
	for _, t := range tagged {
		if v.isBeta() || !t.isBeta() {
			if !found || t.compare(prev) > 0 {
				prev, found = t, true
			}
		}
	}
	return prev, found
}
