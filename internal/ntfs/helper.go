package ntfs

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// HelperFlag is the first argument of the elevated helper: the app, started
// with it, does what the helper does and nothing else, and never the window
// or the tray.
const HelperFlag = "--ntfs-helper"

const (
	// pipePrefix starts the name of the helper's pipe, which the app makes
	// up for each helper it starts, so no two are the same.
	pipePrefix = "quicklaunch-ntfs-"
	pipeRandom = 12 // bytes of the name that are random

)

// helperArgs is what the app tells the helper it starts: the pipe to serve
// on, the secret the app will show, and the process to stay with.
type helperArgs struct {
	pipe   string
	secret []byte
	parent uint32
}

// newHelperArgs makes the arguments of a helper for the process parent, with
// a pipe and a secret nothing else has.
func newHelperArgs(parent uint32) (helperArgs, error) {
	random := make([]byte, pipeRandom+secretLen)
	if _, err := rand.Read(random); err != nil {
		return helperArgs{}, err
	}
	return helperArgs{
		pipe:   pipePrefix + hex.EncodeToString(random[:pipeRandom]),
		secret: random[pipeRandom:],
		parent: parent,
	}, nil
}

// commandLine returns the arguments as the helper is started with them, with
// the flag first. Nothing in them needs quoting.
func (a helperArgs) commandLine() string {
	return strings.Join([]string{HelperFlag, a.pipe, hex.EncodeToString(a.secret), strconv.FormatUint(uint64(a.parent), 10)}, " ")
}

var errHelperArgs = errors.New("ntfs: the helper's arguments are not the app's")

// parseHelperArgs reads the arguments after the flag. It is strict: the
// helper runs with rights the user gave for one purpose, and does nothing
// for a command line that is not exactly what the app makes.
func parseHelperArgs(args []string) (helperArgs, error) {
	if len(args) != 3 {
		return helperArgs{}, fmt.Errorf("%w: %d arguments", errHelperArgs, len(args))
	}
	pipe, secret, parent := args[0], args[1], args[2]
	random, ok := strings.CutPrefix(pipe, pipePrefix)
	if !ok || len(random) != 2*pipeRandom || !isHex(random) {
		return helperArgs{}, fmt.Errorf("%w: the pipe", errHelperArgs)
	}
	if len(secret) != 2*secretLen || !isHex(secret) {
		return helperArgs{}, fmt.Errorf("%w: the secret", errHelperArgs)
	}
	raw, err := hex.DecodeString(secret)
	if err != nil {
		return helperArgs{}, fmt.Errorf("%w: the secret", errHelperArgs)
	}
	pid, err := strconv.ParseUint(parent, 10, 32)
	if err != nil || pid == 0 {
		return helperArgs{}, fmt.Errorf("%w: the process", errHelperArgs)
	}
	return helperArgs{pipe: pipe, secret: raw, parent: uint32(pid)}, nil
}

// isHex reports whether s is lower case hexadecimal, as hex.EncodeToString
// writes it.
func isHex(s string) bool {
	for _, c := range []byte(s) {
		if !('0' <= c && c <= '9' || 'a' <= c && c <= 'f') {
			return false
		}
	}
	return true
}
