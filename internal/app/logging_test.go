package app

import (
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestRotatingFileRotatesAndKeepsLimit(t *testing.T) {
	path := filepath.Join(t.TempDir(), "logs", "app.log")
	r, err := openRotatingFile(path, 10, 3)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()

	for _, line := range []string{"aaaaaaaa\n", "bbbbbbbb\n", "cccccccc\n", "dddddddd\n"} {
		if _, err := r.Write([]byte(line)); err != nil {
			t.Fatal(err)
		}
	}
	// Each 9-byte line fills a file, so each write after the first rotates:
	// the oldest ("aaaaaaaa") falls off with three files kept.
	if got := readFile(t, path); got != "dddddddd\n" {
		t.Errorf("current file = %q", got)
	}
	if got := readFile(t, path+".1"); got != "cccccccc\n" {
		t.Errorf(".1 = %q", got)
	}
	if got := readFile(t, path+".2"); got != "bbbbbbbb\n" {
		t.Errorf(".2 = %q", got)
	}
	if _, err := os.Stat(path + ".3"); !errors.Is(err, os.ErrNotExist) {
		t.Errorf(".3 exists or failed to stat: %v", err)
	}
}

func TestRotatingFileAppendsAcrossOpens(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app.log")
	for _, line := range []string{"one\n", "two\n"} {
		r, err := openRotatingFile(path, 1<<20, 3)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := r.Write([]byte(line)); err != nil {
			t.Fatal(err)
		}
		if err := r.Close(); err != nil {
			t.Fatal(err)
		}
	}
	if got := readFile(t, path); got != "one\ntwo\n" {
		t.Errorf("file = %q, want both runs' lines", got)
	}
}

func TestRotatingFileCountsExistingSize(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app.log")
	if err := os.WriteFile(path, []byte("12345678\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	r, err := openRotatingFile(path, 10, 2)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if _, err := r.Write([]byte("next\n")); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, path+".1"); got != "12345678\n" {
		t.Errorf(".1 = %q, want the file of the earlier run", got)
	}
	if got := readFile(t, path); got != "next\n" {
		t.Errorf("current file = %q", got)
	}
}

func TestRotatingFileOversizedRecordAndKeepOne(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app.log")
	r, err := openRotatingFile(path, 4, 1)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	for _, line := range []string{"first record\n", "second record\n"} {
		if _, err := r.Write([]byte(line)); err != nil {
			t.Fatal(err)
		}
	}
	if got := readFile(t, path); got != "second record\n" {
		t.Errorf("current file = %q, want the oversized record whole", got)
	}
	if _, err := os.Stat(path + ".1"); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("keep 1 left a .1 file: %v", err)
	}
}

func TestRotatingFileWriteAfterClose(t *testing.T) {
	r, err := openRotatingFile(filepath.Join(t.TempDir(), "app.log"), 100, 2)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Write([]byte("late\n")); !errors.Is(err, os.ErrClosed) {
		t.Errorf("write after close: %v, want os.ErrClosed", err)
	}
	if err := r.Close(); err != nil {
		t.Errorf("second close: %v", err)
	}
}

func TestOpenRotatingFileRejectsBadLimit(t *testing.T) {
	if _, err := openRotatingFile(filepath.Join(t.TempDir(), "app.log"), 0, 3); err == nil {
		t.Error("maxBytes 0 accepted")
	}
}

func TestLogLevel(t *testing.T) {
	for env, want := range map[string]slog.Level{
		"":        slog.LevelInfo,
		"debug":   slog.LevelDebug,
		" DEBUG ": slog.LevelDebug,
		"warn":    slog.LevelWarn,
		"warning": slog.LevelWarn,
		"error":   slog.LevelError,
		"verbose": slog.LevelInfo,
	} {
		if got := logLevel(env); got != want {
			t.Errorf("logLevel(%q) = %v, want %v", env, got, want)
		}
	}
}

func TestSetupLoggingWritesToFile(t *testing.T) {
	prev := slog.Default()
	t.Cleanup(func() { slog.SetDefault(prev) })

	dir := t.TempDir()
	closer, err := setupLogging(dir, false)
	if err != nil {
		t.Fatal(err)
	}
	slog.Info("started", "version", "0.1.0")
	if err := closer.Close(); err != nil {
		t.Fatal(err)
	}
	got := readFile(t, filepath.Join(dir, logFileName))
	if !strings.Contains(got, "msg=started") || !strings.Contains(got, "version=0.1.0") {
		t.Errorf("log file = %q", got)
	}
}
