package server

import (
	"net/http"
	"slices"
	"time"
)

// bodyWithin is enough for the 4 MB that the largest message may have, at 1.7 Mbit/s. The
// calls of the daemon end by themselves after 15 s.
const bodyWithin = 20 * time.Second

// BodyWithin gives the body of a request that long to arrive, from its head on. What is done
// after its last byte may take longer. Files have IdleLimit, which takes over on its routes,
// and streams of the caller have EndlessBody.
func BodyWithin(limit time.Duration) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Body != nil && r.Body != http.NoBody {
				// The error is ignored: a test's recorder has no deadlines.
				_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(limit))
			}
			next.ServeHTTP(w, r)
		})
	}
}

// EndlessBody takes the limit of BodyWithin off the calls to these paths: their caller sends
// for as long as he is connected. It belongs behind the check of who he is.
func EndlessBody(next http.Handler, paths ...string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if slices.Contains(paths, r.URL.Path) {
			_ = http.NewResponseController(w).SetReadDeadline(time.Time{})
		}
		next.ServeHTTP(w, r)
	})
}
