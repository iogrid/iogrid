package ai

import (
	"errors"
	"io"
	"net/http"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/auth"
)

const (
	// maxBodies is what all bodies together may take of the memory of this process.
	maxBodies = 160 << 20
	// maxShare is what those of one customer may take: the largest sound, which is there twice, and a question.
	maxShare = 60 << 20
	// maxSite is what those of all keys from the website may take together. Anybody can make such a key, also
	// without credit, so the rest stays for the customers whom the operator has given one.
	maxSite = 100 << 20
)

var errNoRoom = errors.New("ai: there is no memory for this body now")

// body counts the memory for what arrives. A length that a caller only says, or does not say, takes nothing.
type body struct {
	io.ReadCloser
	door  *Door
	who   auth.Identity
	times int64 // how often the body is in memory
	has   int64
}

// keep counts the body of r from here on. free gives the memory back and has to be called.
func (d *Door) keep(r *http.Request, who auth.Identity, times int64) (free func()) {
	b := &body{ReadCloser: r.Body, door: d, who: who, times: times}
	r.Body = b
	return func() { d.free(who, b.has) }
}

// Read implements io.Reader.
func (b *body) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if more := int64(n) * b.times; more > 0 {
		if !b.door.take(b.who, more) {
			return 0, errNoRoom
		}
		b.has += more
	}
	return n, err
}

func (d *Door) take(who auth.Identity, n int64) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.bytes+n > maxBodies || d.shares[who.WorkspaceID]+n > maxShare || !who.Given && d.site+n > maxSite {
		return false
	}
	d.bytes += n
	d.shares[who.WorkspaceID] += n
	if !who.Given {
		d.site += n
	}
	return true
}

func (d *Door) free(who auth.Identity, n int64) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.bytes -= n
	if d.shares[who.WorkspaceID] -= n; d.shares[who.WorkspaceID] == 0 {
		delete(d.shares, who.WorkspaceID)
	}
	if !who.Given {
		d.site -= n
	}
}
