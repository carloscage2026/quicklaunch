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
// answering: an answer of No stays for the launch, and a helper that ended is
// not started again, till the setting that allows the prompt is turned off,
// which forgets both.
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
	gateLost                      // it ended, or did not start
)

// get returns the helper. When none is running, and mayAsk is set, it starts one
// with launch, which asks the user and waits for the answer: it fails with
// ErrDeclined when the user says no, and with the context's error when it is
// stopped, which is no answer, and is asked again. A helper that is not alive
// by now is dropped, and is not replaced. With mayAsk off, nothing is asked and
// what is remembered is forgotten, drop called for a helper that was running.
func (g *gate[H]) get(ctx context.Context, mayAsk bool, launch func(context.Context) (H, error), alive func(H) bool, drop func(H)) (H, error) {
	var none H
	g.mu.Lock()
	defer g.mu.Unlock()
	if !mayAsk {
		if g.state == gateRunning {
			drop(g.h)
		}
		g.state, g.h, g.err = gateNone, none, nil
		return none, ErrNeedsElevation
	}
	switch g.state {
	case gateDeclined, gateLost:
		return none, g.err
	case gateRunning:
		if alive(g.h) {
			return g.h, nil
		}
		drop(g.h)
		g.state, g.h, g.err = gateLost, none, fmt.Errorf("%w: the helper ended", ErrUnavailable)
		slog.Warn("the NTFS helper ended, drives are walked until the setting is turned off and on")
		return none, g.err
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
		g.state, g.err = gateLost, err
		slog.Warn("the NTFS helper did not start", "err", err)
	}
	return none, err
}
