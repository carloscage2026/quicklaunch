package index

import "unsafe"

// unsafeString returns b as a string without copying it. b must never be
// written afterwards: a snapshot's text is written only while it is built,
// before any string is cut from it.
func unsafeString(b []byte) string {
	if len(b) == 0 {
		return ""
	}
	return unsafe.String(&b[0], len(b))
}
