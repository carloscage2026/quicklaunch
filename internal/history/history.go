// Package history remembers what the user opened from the panel, in
// history.json in the app's data folder: how often, with a score that
// halves each week a result goes unused, when last, and which results they
// keep as favorites. Results opened often rank first among those that
// match as well; favorites and recent ones show while the query is empty.
package history

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"math"
	"os"
	"slices"
	"sync"
	"time"

	"github.com/carloscage2026/quicklaunch/internal/fsutil"
	"github.com/carloscage2026/quicklaunch/internal/match"
	"github.com/carloscage2026/quicklaunch/internal/search"
)

const (
	// HalfLife is how long a use takes to count half as much.
	HalfLife = 7 * 24 * time.Hour
	// maxEntries is how many results are remembered: those that count
	// least go first, favorites never.
	maxEntries = 1000
	// forgetBelow is the score under which a result not used for
	// forgetAfter is forgotten.
	forgetBelow = 0.05
	forgetAfter = 90 * 24 * time.Hour
	// version is the schema of history.json.
	version = 1
)

// entry is a result the user opened or kept.
type entry struct {
	// What shows of the result while the query is empty.
	ID     string      `json:"id"`
	Kind   search.Kind `json:"kind"`
	Title  string      `json:"title"`
	Detail string      `json:"detail,omitempty"`
	Path   string      `json:"path,omitempty"`
	AppID  string      `json:"appID,omitempty"`
	// Score is the decayed count of uses at ScoreAt.
	Score   float64   `json:"score,omitempty"`
	ScoreAt time.Time `json:"scoreAt,omitzero"`
	// LastUsed is when it was last opened, zero for a favorite never
	// opened.
	LastUsed time.Time `json:"lastUsed,omitzero"`
	// FavoriteAt is when it became a favorite, zero for none.
	FavoriteAt time.Time `json:"favoriteAt,omitzero"`
}

func (e *entry) result() search.Result {
	return search.Result{ID: e.ID, Kind: e.Kind, Title: e.Title, Detail: e.Detail, Path: e.Path, AppID: e.AppID,
		Favorite: !e.FavoriteAt.IsZero()}
}

// scoreAt returns the score decayed to now.
func (e *entry) scoreAt(now time.Time) float64 {
	if e.Score == 0 || e.ScoreAt.IsZero() {
		return 0
	}
	age := now.Sub(e.ScoreAt)
	if age <= 0 {
		return e.Score
	}
	return e.Score * math.Exp2(-float64(age)/float64(HalfLife))
}

type file struct {
	SchemaVersion int      `json:"schemaVersion"`
	Entries       []*entry `json:"entries"`
}

// Store keeps the history. Its methods are safe for concurrent use: the
// panel records uses on the main thread while searches read on their own
// goroutines. Changes are written by a goroutine of the store, a moment
// later: writing durably takes tens of milliseconds, which the main thread
// must not wait for. Close writes what is left.
type Store struct {
	path string
	now  func() time.Time
	// exists reports whether a file or a folder is still there, so the
	// history does not suggest what was deleted.
	exists func(path string) bool

	mu      sync.Mutex
	entries map[string]*entry
	subs    []func()
	dirty   bool // changed since the last write

	save   chan struct{} // wakes the writer
	stop   chan struct{} // closed by Close
	done   chan struct{} // closed once the writer wrote and ended
	closed sync.Once
}

// Open reads the history at path; a missing file is an empty history, and
// one that cannot be read is set aside as history.json.bad-<time>. now
// tells the time.
func Open(path string, now func() time.Time) (*Store, error) {
	s := &Store{path: path, now: now, entries: map[string]*entry{}, exists: exists,
		save: make(chan struct{}, 1), stop: make(chan struct{}), done: make(chan struct{})}
	if err := s.read(); err != nil {
		return nil, err
	}
	go s.writer()
	return s, nil
}

// read loads the file, if there is one.
func (s *Store) read() error {
	path, now := s.path, s.now
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("history: %w", err)
	}
	var f file
	if err := json.Unmarshal(data, &f); err != nil || f.SchemaVersion > version || f.SchemaVersion < 0 {
		if err == nil {
			err = fmt.Errorf("schemaVersion %d", f.SchemaVersion)
		}
		bad := fmt.Sprintf("%s.bad-%s", path, now().UTC().Format("20060102T150405Z"))
		if renameErr := os.Rename(path, bad); renameErr != nil {
			return fmt.Errorf("history: %w, and setting the file aside failed: %w", err, renameErr)
		}
		slog.Warn("history file unreadable, set aside", "err", err)
		return nil
	}
	for _, e := range f.Entries {
		if e != nil && e.ID != "" {
			s.entries[e.ID] = e
		}
	}
	return nil
}

// writer writes the history as it changes, until Close.
func (s *Store) writer() {
	defer close(s.done)
	for {
		select {
		case <-s.save:
			s.Flush()
		case <-s.stop:
			s.Flush()
			return
		}
	}
}

// Flush writes the history now if it changed, and returns once it is on
// the disk. A write that fails is logged, and tried again with the next
// change.
func (s *Store) Flush() {
	s.mu.Lock()
	if !s.dirty {
		s.mu.Unlock()
		return
	}
	data, err := s.encodeLocked()
	s.dirty = false
	s.mu.Unlock()
	if err == nil {
		err = fsutil.WriteFile(s.path, data, 0o600)
	}
	if err != nil {
		slog.Warn("saving the history failed", "err", err)
		s.mu.Lock()
		s.dirty = true
		s.mu.Unlock()
	}
}

// Close writes what changed and stops the writer.
func (s *Store) Close() {
	s.closed.Do(func() { close(s.stop) })
	<-s.done
}

func exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil || !errors.Is(err, fs.ErrNotExist) // unreadable is still there
}

// OnChange calls fn after the history changed, on the goroutine that
// changed it.
func (s *Store) OnChange(fn func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.subs = append(s.subs, fn)
}

// change runs fn on the entries, has the writer save them, and tells the
// listeners.
func (s *Store) change(fn func(now time.Time)) {
	s.mu.Lock()
	fn(s.now())
	s.pruneLocked()
	s.dirty = true
	subs := slices.Clone(s.subs)
	s.mu.Unlock()
	select {
	case s.save <- struct{}{}:
	default: // a save is due already, which takes this change too
	}
	for _, f := range subs {
		f()
	}
}

// Used records that the user opened r: an app, a file or a folder. Web
// searches and commands are what the user types again, not results to
// suggest.
func (s *Store) Used(r search.Result) {
	if r.ID == "" || !remembered(r.Kind) {
		return
	}
	s.change(func(now time.Time) {
		e := s.entries[r.ID]
		if e == nil {
			e = &entry{}
			s.entries[r.ID] = e
		}
		score := e.scoreAt(now)
		*e = entry{ID: r.ID, Kind: r.Kind, Title: r.Title, Detail: r.Detail, Path: r.Path, AppID: r.AppID,
			Score: score + 1, ScoreAt: now, LastUsed: now, FavoriteAt: e.FavoriteAt}
	})
}

// remembered reports whether the history keeps results of kind k.
func remembered(k search.Kind) bool {
	return k == search.KindApp || k == search.KindFolder || k == search.KindFile
}

// ToggleFavorite makes r a favorite, or no longer one, and reports which:
// an app, a file or a folder; any other result is none.
func (s *Store) ToggleFavorite(r search.Result) bool {
	if !remembered(r.Kind) {
		return false
	}
	var on bool
	s.change(func(now time.Time) {
		e := s.entries[r.ID]
		if e == nil {
			e = &entry{ID: r.ID, Kind: r.Kind, Title: r.Title, Detail: r.Detail, Path: r.Path, AppID: r.AppID}
			s.entries[r.ID] = e
		}
		if e.FavoriteAt.IsZero() {
			e.FavoriteAt, on = now, true
		} else {
			e.FavoriteAt = time.Time{}
		}
	})
	return on
}

// RemoveFavorite makes the result of id no longer a favorite.
func (s *Store) RemoveFavorite(id string) {
	s.change(func(time.Time) {
		if e := s.entries[id]; e != nil {
			e.FavoriteAt = time.Time{}
		}
	})
}

// Clear forgets what the user opened, keeping the favorites.
func (s *Store) Clear() {
	s.change(func(time.Time) {
		for id, e := range s.entries {
			if e.FavoriteAt.IsZero() {
				delete(s.entries, id)
				continue
			}
			e.Score, e.ScoreAt, e.LastUsed = 0, time.Time{}, time.Time{}
		}
	})
}

// Score returns how often the result of id was opened lately, a use
// counting half after HalfLife.
func (s *Store) Score(id string) float64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	if e := s.entries[id]; e != nil {
		return e.scoreAt(s.now())
	}
	return 0
}

// IsFavorite reports whether the result of id is a favorite.
func (s *Store) IsFavorite(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	e := s.entries[id]
	return e != nil && !e.FavoriteAt.IsZero()
}

// Favorites returns the favorites, in the order they were added.
func (s *Store) Favorites() []search.Result {
	s.mu.Lock()
	defer s.mu.Unlock()
	var fav []*entry
	for _, e := range s.entries {
		if !e.FavoriteAt.IsZero() {
			fav = append(fav, e)
		}
	}
	slices.SortFunc(fav, func(a, b *entry) int { return cmp.Or(a.FavoriteAt.Compare(b.FavoriteAt), cmp.Compare(a.ID, b.ID)) })
	out := make([]search.Result, len(fav))
	for i, e := range fav {
		out[i] = e.result()
	}
	return out
}

// Recent returns the n results opened last that are no favorites, newest
// first, leaving out files and folders that are gone.
func (s *Store) Recent(n int) []search.Result {
	s.mu.Lock()
	var recent []*entry
	for _, e := range s.entries {
		if e.FavoriteAt.IsZero() && !e.LastUsed.IsZero() {
			recent = append(recent, e)
		}
	}
	s.mu.Unlock()
	slices.SortFunc(recent, func(a, b *entry) int { return cmp.Or(b.LastUsed.Compare(a.LastUsed), cmp.Compare(a.ID, b.ID)) })
	var out []search.Result
	for _, e := range recent {
		if len(out) >= n {
			break
		}
		if e.Kind != search.KindApp && e.Path != "" && !s.exists(e.Path) {
			continue
		}
		out = append(out, e.result())
	}
	return out
}

// Count returns how many results were opened and are remembered.
func (s *Store) Count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, e := range s.entries {
		if !e.LastUsed.IsZero() {
			n++
		}
	}
	return n
}

// Search is a search.Provider of the results the user opened or kept that
// match the query: what was used often shows even when another provider
// keeps only its best matches.
func (s *Store) Search(ctx context.Context, q search.Query) ([]search.Result, error) {
	mq := match.NewQuery(q.Text)
	if mq.Empty() {
		return nil, nil
	}
	s.mu.Lock()
	entries := make([]entry, 0, len(s.entries))
	for _, e := range s.entries {
		entries = append(entries, *e)
	}
	s.mu.Unlock()
	var out []search.Result
	for i := range entries {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		e := &entries[i]
		n := match.NewName(e.Title)
		level := mq.Grade(&n)
		if level == match.None {
			continue
		}
		if e.Kind != search.KindApp && e.Path != "" && !s.exists(e.Path) {
			continue
		}
		r := e.result()
		r.Rank = level.Rank()
		out = append(out, r)
	}
	return out, nil
}

// pruneLocked forgets what counts least: results unused for long, and
// beyond maxEntries those with the lowest score. s.mu is held.
func (s *Store) pruneLocked() {
	now := s.now()
	for id, e := range s.entries {
		if e.FavoriteAt.IsZero() && (e.LastUsed.IsZero() || e.scoreAt(now) < forgetBelow && now.Sub(e.LastUsed) > forgetAfter) {
			delete(s.entries, id)
		}
	}
	if len(s.entries) <= maxEntries {
		return
	}
	var used []*entry
	for _, e := range s.entries {
		if e.FavoriteAt.IsZero() {
			used = append(used, e)
		}
	}
	slices.SortFunc(used, func(a, b *entry) int { return cmp.Compare(a.scoreAt(now), b.scoreAt(now)) })
	for _, e := range used[:max(0, len(s.entries)-maxEntries)] {
		delete(s.entries, e.ID)
	}
}

// encodeLocked returns the file of the history. s.mu is held.
func (s *Store) encodeLocked() ([]byte, error) {
	f := file{SchemaVersion: version}
	for _, e := range s.entries {
		f.Entries = append(f.Entries, e)
	}
	slices.SortFunc(f.Entries, func(a, b *entry) int { return cmp.Compare(a.ID, b.ID) })
	data, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("history: %w", err)
	}
	return append(data, '\n'), nil
}
