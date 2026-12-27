package server

import (
	"errors"
	"io"
	"net/http"
	"os"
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
		next = plainLate(next)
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

// Late reports whether err says that a body did not arrive in time. The answer is then 408
// and not 400: a caller of ours sends the same again after a 408.
func Late(err error) bool { return errors.Is(err, os.ErrDeadlineExceeded) }

// readOnWithin is how long ReadOn waits for the rest of a body.
const readOnWithin = 5 * time.Second

// ReadOn reads and forgets what still comes of a body that is refused, at most so many bytes and for 5 s. It
// belongs before the answer. The server itself reads on for 256 KB only and then closes the connection: a caller
// who sends his whole body before he looks for an answer, as most do, finds a broken connection in place of the
// 413. Who asks first whether he may send (Expect: 100-continue) is not told to.
func ReadOn(w http.ResponseWriter, r *http.Request, most int64) {
	if r.Body == nil || r.Body == http.NoBody || r.Header.Get("Expect") != "" {
		return
	}
	rest := io.Reader(r.Body)
	if b, ok := rest.(idleBody); ok {
		rest = b.ReadCloser // or each piece would begin its time anew
	}
	// The error is ignored: a test's recorder has no deadlines.
	_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(readOnWithin))
	_, _ = io.CopyN(io.Discard, rest, most)
}

// plainLate gives a handler plain words for a body that is late, because a handler answers
// with the text of the error.
func plainLate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Body != nil && r.Body != http.NoBody {
			// A copy: the server looks at the body of its own request afterwards.
			r = r.WithContext(r.Context())
			r.Body = lateBody{r.Body}
		}
		next.ServeHTTP(w, r)
	})
}

type lateBody struct{ io.ReadCloser }

func (b lateBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if Late(err) {
		err = lateError{}
	}
	return n, err
}

type lateError struct{}

func (lateError) Error() string { return "the body of the request did not arrive in time" }
func (lateError) Unwrap() error { return os.ErrDeadlineExceeded }

// ForCaller is for package fault: the words are ours.
func (lateError) ForCaller() bool { return true }
