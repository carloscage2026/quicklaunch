package ntfstest

import (
	"context"
	"sync"

	"github.com/carloscage2026/quicklaunch/internal/ntfs"
)

// Provider is an ntfs.Provider over volumes in memory, by the root they
// are the root of. A root it does not know is of a volume that cannot be
// read.
type Provider struct {
	mu         sync.Mutex
	vols       map[string]*Volume
	fail       map[string]error
	opened     map[string]int
	elevate    map[string]bool
	restricted map[string]bool
}

// NewProvider returns a Provider of no volumes.
func NewProvider() *Provider {
	return &Provider{vols: map[string]*Volume{}, fail: map[string]error{}, opened: map[string]int{}, elevate: map[string]bool{}, restricted: map[string]bool{}}
}

// Add makes v the volume of root.
func (p *Provider) Add(root string, v *Volume) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.vols[root] = v
}

// Restrict makes the sources of root read more than the user may see, as a
// helper with administrator rights does.
func (p *Provider) Restrict(root string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.restricted[root] = true
}

// Fail makes opening root fail with err, until it is called with nil.
func (p *Provider) Fail(root string, err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if err == nil {
		delete(p.fail, root)
		return
	}
	p.fail[root] = err
}

// Open opens the volume of root.
func (p *Provider) Open(ctx context.Context, root string, mayElevate bool) (ntfs.Source, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.opened[root]++
	p.elevate[root] = mayElevate
	if err := p.fail[root]; err != nil {
		return nil, err
	}
	v := p.vols[root]
	if v == nil {
		return nil, ntfs.ErrNotNTFS
	}
	src, err := v.Source()
	if err == nil && p.restricted[root] {
		return restricted{src}, nil
	}
	return src, err
}

// restricted is a Source that says it reads more than the user may see.
type restricted struct{ ntfs.Source }

func (restricted) Restricted() bool { return true }

// Opened returns how many times root was opened, and whether the last
// was told that it may ask for administrator rights.
func (p *Provider) Opened(root string) (n int, mayElevate bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.opened[root], p.elevate[root]
}
