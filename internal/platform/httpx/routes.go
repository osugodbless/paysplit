package httpx

import (
	"fmt"
	"net/http"
	"strings"
)

// APIPrefix is the path prefix every API route must have.
const APIPrefix = "/v1/"

// Routes is where modules register their routes. *http.ServeMux satisfies
// it; the app passes a *PrefixedMux so unversioned routes are caught.
type Routes interface {
	Handle(pattern string, handler http.Handler)
	HandleFunc(pattern string, handler func(http.ResponseWriter, *http.Request))
}

// PrefixedMux registers routes on a ServeMux and records every pattern whose
// path is not under the prefix. Err reports them, so the app can refuse to
// start instead of serving an unversioned route.
type PrefixedMux struct {
	mux    *http.ServeMux
	prefix string
	bad    []string
}

// NewPrefixedMux returns a PrefixedMux over mux requiring prefix, such as
// APIPrefix.
func NewPrefixedMux(mux *http.ServeMux, prefix string) *PrefixedMux {
	return &PrefixedMux{mux: mux, prefix: prefix}
}

// Handle registers handler for pattern on the underlying mux.
func (p *PrefixedMux) Handle(pattern string, handler http.Handler) {
	p.check(pattern)
	p.mux.Handle(pattern, handler)
}

// HandleFunc registers handler for pattern on the underlying mux.
func (p *PrefixedMux) HandleFunc(pattern string, handler func(http.ResponseWriter, *http.Request)) {
	p.check(pattern)
	p.mux.HandleFunc(pattern, handler)
}

// Err lists every pattern registered outside the prefix, or returns nil.
func (p *PrefixedMux) Err() error {
	if len(p.bad) == 0 {
		return nil
	}
	return fmt.Errorf("routes outside %s: %s", p.prefix, strings.Join(p.bad, ", "))
}

// check records pattern if its path is not under the prefix. A pattern is
// "[METHOD ][HOST]/PATH"; the path starts at the first "/" after the method.
func (p *PrefixedMux) check(pattern string) {
	rest := pattern
	if i := strings.IndexByte(rest, ' '); i >= 0 {
		rest = strings.TrimLeft(rest[i+1:], " \t")
	}
	path := ""
	if i := strings.IndexByte(rest, '/'); i >= 0 {
		path = rest[i:]
	}
	if !strings.HasPrefix(path, p.prefix) {
		p.bad = append(p.bad, pattern)
	}
}
