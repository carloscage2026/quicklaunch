package app

import (
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

const (
	logFileName = "quicklaunch.log"
	logMaxBytes = 1 << 20 // 1 MB a file
	logKeep     = 3       // files kept, the current one included
)

// rotatingFile appends to a log file and, once the file would pass
// maxBytes, renames it to <path>.1 (moving older ones up to
// <path>.<keep-1> and dropping the oldest) and starts a new one. It is safe
// for concurrent use.
type rotatingFile struct {
	mu       sync.Mutex
	path     string
	maxBytes int64
	keep     int
	f        *os.File
	size     int64
}

// openRotatingFile opens path for appending, creating it and its directory
// when missing. keep is how many files are kept, the current one included;
// it is at least 1.
func openRotatingFile(path string, maxBytes int64, keep int) (*rotatingFile, error) {
	if maxBytes <= 0 {
		return nil, fmt.Errorf("log: maxBytes %d is not positive", maxBytes)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, fmt.Errorf("log: %w", err)
	}
	r := &rotatingFile{path: path, maxBytes: maxBytes, keep: max(keep, 1)}
	if err := r.open(); err != nil {
		return nil, err
	}
	return r, nil
}

func (r *rotatingFile) open() error {
	f, err := os.OpenFile(r.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return fmt.Errorf("log: %w", err)
	}
	info, err := f.Stat()
	if err != nil {
		f.Close()
		return fmt.Errorf("log: %w", err)
	}
	r.f, r.size = f, info.Size()
	return nil
}

// Write appends p, rotating first when p would take the file past its
// limit. A record larger than the limit goes whole into a file of its own.
func (r *rotatingFile) Write(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.f == nil {
		return 0, os.ErrClosed
	}
	if r.size > 0 && r.size+int64(len(p)) > r.maxBytes {
		if err := r.rotate(); err != nil {
			return 0, err
		}
	}
	n, err := r.f.Write(p)
	r.size += int64(n)
	return n, err
}

// rotate shifts the files one up and opens a new, empty current file.
func (r *rotatingFile) rotate() error {
	if err := r.f.Close(); err != nil {
		return fmt.Errorf("log: %w", err)
	}
	r.f = nil
	if r.keep == 1 {
		if err := os.Remove(r.path); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("log: %w", err)
		}
		return r.open()
	}
	oldest := fmt.Sprintf("%s.%d", r.path, r.keep-1)
	if err := os.Remove(oldest); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("log: %w", err)
	}
	for i := r.keep - 2; i >= 1; i-- {
		from := fmt.Sprintf("%s.%d", r.path, i)
		if err := os.Rename(from, fmt.Sprintf("%s.%d", r.path, i+1)); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("log: %w", err)
		}
	}
	if err := os.Rename(r.path, r.path+".1"); err != nil {
		return fmt.Errorf("log: %w", err)
	}
	return r.open()
}

// Close closes the current file. Writes after it fail with os.ErrClosed.
func (r *rotatingFile) Close() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.f == nil {
		return nil
	}
	err := r.f.Close()
	r.f = nil
	return err
}

// logLevel reads the level from QUICKLAUNCH_LOG ("debug", "info", "warn"
// or "error"), Info by default.
func logLevel(env string) slog.Level {
	switch strings.ToLower(strings.TrimSpace(env)) {
	case "debug":
		return slog.LevelDebug
	case "warn", "warning":
		return slog.LevelWarn
	case "error":
		return slog.LevelError
	}
	return slog.LevelInfo
}

// setupLogging makes slog's default logger write to quicklaunch.log in dir,
// and to standard error too in development builds. The returned closer
// closes the file.
func setupLogging(dir string, dev bool) (io.Closer, error) {
	file, err := openRotatingFile(filepath.Join(dir, logFileName), logMaxBytes, logKeep)
	if err != nil {
		return nil, err
	}
	var w io.Writer = file
	if dev {
		w = io.MultiWriter(file, os.Stderr)
	}
	h := slog.NewTextHandler(w, &slog.HandlerOptions{Level: logLevel(os.Getenv("QUICKLAUNCH_LOG"))})
	slog.SetDefault(slog.New(h))
	return file, nil
}
