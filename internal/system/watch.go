package system

import (
	"context"
	"errors"
	"io"
	"slices"
	"time"

	"github.com/egoist/mygo"
)

// HintWatcher watches folders through mygo.WatchFiles with HintsOnly: the
// system tells which folders changed, cheaply, as macOS's FSEvents and
// Windows' change notifications watch a whole tree with one handle. It is
// the index's Watcher.
type HintWatcher struct{}

// Watch calls hint with the folders, relative to dir and slash separated,
// in or under which something changed, until ctx is done, when it returns
// nil. It returns an error when the watch cannot start, or ends on its own
// as dir goes away.
func (HintWatcher) Watch(ctx context.Context, dir string, recursive bool, ignore func(rel string) bool, hint func(dirs []string)) error {
	w, err := mygo.WatchFiles(ctx, dir, mygo.FileWatchOptions{
		Recursive: recursive,
		HintsOnly: true,
		Ignore:    func(p string, isDir bool) bool { return isDir && ignore(p) },
		// Changes wait for a second of quiet, at most five: what is in
		// the index matters seconds later, not at once.
		Debounce: time.Second,
		MaxDelay: 5 * time.Second,
	})
	if err != nil {
		return err
	}
	defer w.Close()
	for {
		events, err := w.Next(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			if errors.Is(err, io.EOF) {
				return errors.New("system: the watched folder went away")
			}
			return err
		}
		var dirs []string
		for _, e := range events {
			if e.Op == mygo.FileRemove && e.Path == "." {
				return errors.New("system: the watched folder went away")
			}
			if !slices.Contains(dirs, e.Path) {
				dirs = append(dirs, e.Path)
			}
		}
		if len(dirs) > 0 {
			hint(dirs)
		}
	}
}
