package ntfs

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
)

// gate decides when the elevated helper is started, so that the user is asked
// once, and not each time a drive is listed, or each time the helper stops
// answering: an answer of No stays for the launch, and a helper that failed is
// not started again, till the setting that allows the prompt is turned on
// again, which forgets both. A helper that ended after no one used it is
// started again when the next call needs it.
type gate[H any] struct {
	mu    sync.Mutex // held while the user is asked: the others wait for the answer
	state gateState
	h     H
	err   error // why there is no helper
}

type gateState uint8

const (
	gateNone     gateState = iota // not started: the next get that may ask, starts it
	gateRunning                   // started
	gateDeclined                  // the user said no
	gateLost                      // it failed, or did not start
)

// helperStatus says what became of a helper.
type helperStatus uint8

const (
	helperRunning helperStatus = iota
	// helperExited is a helper that ended as it was to, when no one used it for
	// a while: it is started again when the next call asks.
	helperExited
	// helperFailed is one that ended otherwise.
	helperFailed
)

// forget drops a No and a failure, which the setting being turned on again is
// to forget, and leaves a helper that is running. It does not wait for a
// prompt that is up: that is answered as it is.
func (g *gate[H]) forget() {
	if !g.mu.TryLock() {
		return
	}
	defer g.mu.Unlock()
	if g.state == gateDeclined || g.state == gateLost {
		g.state, g.err = gateNone, nil
	}
}

// get returns the helper. When none is running, and mayAsk is set, it starts one
// with launch, which asks the user and waits for the answer: it fails with
// ErrDeclined when the user says no, and with the context's error when it is
// stopped, which is no answer, and is asked again. A helper that is not running
// any more is dropped, and replaced only if it ended as it was to. With mayAsk
// off nothing is asked, and a helper that is running is left running.
func (g *gate[H]) get(ctx context.Context, mayAsk bool, launch func(context.Context) (H, error), status func(H) helperStatus, drop func(H)) (H, error) {
	var none H
	g.mu.Lock()
	defer g.mu.Unlock()
	if !mayAsk {
		return none, ErrNeedsElevation
	}
	switch g.state {
	case gateDeclined, gateLost:
		return none, g.err
	case gateRunning:
		switch status(g.h) {
		case helperRunning:
			return g.h, nil
		case helperExited:
			drop(g.h)
			g.state, g.h = gateNone, none // asked for again below
		default:
			drop(g.h)
			g.state, g.h, g.err = gateLost, none, fmt.Errorf("%w: the helper ended", ErrHelperLost)
			slog.Warn("the NTFS helper ended, drives are walked until the setting is turned off and on")
			return none, g.err
		}
	}
	h, err := launch(ctx)
	switch {
	case err == nil:
		g.state, g.h = gateRunning, h
		return h, nil
	case ctx.Err() != nil:
		return none, ctx.Err()
	case errors.Is(err, ErrDeclined):
		g.state, g.err = gateDeclined, err
		slog.Info("administrator rights for the NTFS helper were declined")
	default:
		g.state, g.err = gateLost, fmt.Errorf("%w: %w", ErrHelperLost, err)
		slog.Warn("the NTFS helper did not start", "err", err)
	}
	return none, g.err
}
