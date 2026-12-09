// Package index keeps the names of the files and folders under the roots
// the user searches, in memory, and finds those matching a query among a
// million in a few milliseconds. A scanner lists the roots on goroutines;
// what it found is packed into immutable segments, one a root, that
// searches read without locks while the next ones are built.
package index

import (
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
)

// Options say what the index covers.
type Options struct {
	// Roots are the absolute paths of the folders indexed, with what is
	// under them.
	Roots []string
	// Exclude are absolute paths of folders left out, with what is under
	// them.
	Exclude []string
	// ExcludeNames are names of folders left out wherever they are, such
	// as .git and node_modules, compared without case.
	ExcludeNames []string
	// Hidden indexes hidden files and folders too: names starting with a
	// dot, and on Windows those with the hidden or system attribute.
	Hidden bool
	// Closed are absolute paths of folders indexed by name but not looked
	// into, as the folders macOS asks the user about before the app reads
	// them: a scan must not show prompts.
	Closed []string
	// Workers is how many folders a scan lists at once, 4 when zero.
	Workers int
	// NTFS says the user allows the fast path for Windows drives to ask for
	// administrator rights, which shows a prompt. It does not change what a
	// root takes, so a root scanned without it is not scanned again.
	NTFS bool
}

// DefaultExcludeNames are the folders a search never needs to look into:
// version control, dependencies and caches of development tools.
var DefaultExcludeNames = []string{
	".git", ".svn", ".hg", "node_modules", "bower_components", "__pycache__",
	"site-packages", "dist-packages",
	".cache", ".venv", ".tox", ".mypy_cache", ".pytest_cache", ".gradle",
}

// DefaultExcludes returns the folders under the default roots of goos that
// are left out: the system's and applications' own data. home is the
// user's home folder, and env reads the environment (os.Getenv).
func DefaultExcludes(goos, home string, env func(string) string) []string {
	var out []string
	add := func(p string) {
		if p != "" && !slices.Contains(out, p) {
			out = append(out, p)
		}
	}
	// The paths of macOS and Linux have slashes, whatever system builds
	// them, as tests do on Windows.
	switch goos {
	case "darwin":
		add(path.Join(home, "Library"))
		add(path.Join(home, ".Trash"))
		add(path.Join(home, "go", "pkg", "mod"))
	case "windows":
		system := env("SystemRoot")
		if system == "" {
			system = `C:\Windows`
		}
		add(system)
		programData := env("ProgramData")
		if programData == "" {
			programData = `C:\ProgramData`
		}
		add(programData)
		if home != "" {
			add(home + `\AppData`)
		}
	default:
		add(path.Join(home, ".local", "share", "Trash"))
		add(path.Join(home, "go", "pkg", "mod"))
	}
	return out
}

// rootExcludeNames are folders at the top of a Windows drive that hold the
// system's state, left out on every drive.
var rootExcludeNames = []string{"$Recycle.Bin", "System Volume Information", "$WinREAgent", "Recovery"}

// filter decides what a scan of a root takes.
type filter struct {
	fold    bool // compare without case, as on macOS and Windows
	exclude []string
	closed  []string
	names   map[string]bool
	hidden  bool
	goos    string
}

func newFilter(opts Options, goos string) *filter {
	f := &filter{fold: goos == "darwin" || goos == "windows", hidden: opts.Hidden, goos: goos, names: map[string]bool{}}
	for _, p := range opts.Exclude {
		if p != "" {
			f.exclude = append(f.exclude, filepath.Clean(p))
		}
	}
	for _, p := range opts.Closed {
		if p != "" {
			f.closed = append(f.closed, filepath.Clean(p))
		}
	}
	for _, n := range opts.ExcludeNames {
		f.names[strings.ToLower(n)] = true
	}
	return f
}

// ignored reports whether a watch leaves out the folder at path, named
// name: one a scan does not look into. top says it is at the top of a
// root.
func (f *filter) ignored(path, name string, top bool) bool {
	return !f.hidden && strings.HasPrefix(name, ".") || f.skipDir(path, name, top) || f.isClosed(path)
}

// isClosed reports whether the folder at path is indexed by name alone.
func (f *filter) isClosed(path string) bool {
	return slices.ContainsFunc(f.closed, func(c string) bool { return samePath(path, c, f.fold) })
}

// skipDir reports whether the folder at path, named name, is left out.
// top says it is at the top of a root.
func (f *filter) skipDir(path, name string, top bool) bool {
	if f.names[strings.ToLower(name)] {
		return true
	}
	if top && f.goos == "windows" && len(filepath.Dir(path)) <= 3 {
		for _, n := range rootExcludeNames {
			if strings.EqualFold(name, n) {
				return true
			}
		}
	}
	for _, ex := range f.exclude {
		if samePath(path, ex, f.fold) {
			return true
		}
	}
	return false
}

// excludedRoot reports whether a root is itself left out, or under a
// folder that is.
func (f *filter) excludedRoot(root string) bool {
	for _, ex := range f.exclude {
		if within(root, ex, f.fold) {
			return true
		}
	}
	return false
}

// samePath reports whether two clean paths name the same file, without
// case when fold is set.
func samePath(a, b string, fold bool) bool {
	if fold {
		return strings.EqualFold(a, b)
	}
	return a == b
}

// within reports whether path is dir or under it.
func within(path, dir string, fold bool) bool {
	if samePath(path, dir, fold) {
		return true
	}
	sep := string(filepath.Separator)
	prefix := strings.TrimSuffix(dir, sep) + sep
	if len(path) < len(prefix) {
		return false
	}
	return samePath(path[:len(prefix)], prefix, fold)
}

// packages are the extensions of the folders macOS shows as files, as
// apps and libraries of photos: they are indexed as files, and not looked
// into.
var packages = map[string]bool{
	".app": true, ".bundle": true, ".framework": true, ".plugin": true, ".kext": true,
	".photoslibrary": true, ".musiclibrary": true, ".tvlibrary": true, ".photolibrary": true,
	".xcodeproj": true, ".xcworkspace": true, ".playground": true, ".rtfd": true,
	".pages": true, ".numbers": true, ".key": true, ".lrlibrary": true, ".fcpbundle": true,
	".logicx": true, ".band": true, ".imovielibrary": true, ".docarchive": true, ".xcarchive": true,
}

// isPackage reports whether a folder named name is one macOS shows as a
// file.
func isPackage(goos, name string) bool {
	return goos == "darwin" && packages[strings.ToLower(filepath.Ext(name))]
}

// workers returns how many folders a scan lists at once.
func (o Options) workers() int {
	if o.Workers > 0 {
		return o.Workers
	}
	return min(4, max(1, runtime.NumCPU()))
}
