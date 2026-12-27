package server

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"

	"github.com/go-chi/chi/v5"
)

// JSONSize is the most that a body may have on every route that Options.LargerBodies does
// not name. What our pages, the daemon, the app, the command and our services send there has
// a few short fields. The longest of them with an end of its own has 29 KB: an alarm whose
// kind, reference and text have the 2,400 characters that they may have together, each of them
// escaped with 12 bytes. A list that a person pastes has no such end: its route is named there.
const JSONSize = 64 << 10

// OwnSize stands in Options.LargerBodies for a route that counts for itself: a file, or a
// service of Connect with WithReadMaxBytes, which counts each message once it is unpacked.
// A stream has to be named: else its handler begins only after JSONSize or the end.
const OwnSize = -1

// BodySize answers 413 to a request whose body is larger than JSONSize, or than larger says
// for its route, before the handler runs. It names a route as chi does, with its method:
// "POST /v1/builds/{id}/logs". A handler has to ask BodyStatus only on such a larger route,
// for a body that did not say its length.
func BodySize(larger map[string]int64) func(http.Handler) http.Handler {
	routes := chi.NewRouter()
	for route := range larger {
		routes.Handle(route, http.NotFoundHandler())
	}
	limitOf := func(r *http.Request) int64 {
		path := r.URL.Path
		if r.URL.RawPath != "" { // as chi does
			path = r.URL.RawPath
		}
		if limit, ok := larger[r.Method+" "+routes.Find(chi.NewRouteContext(), r.Method, path)]; ok {
			return limit
		}
		return JSONSize
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Body == nil || r.Body == http.NoBody {
				next.ServeHTTP(w, r)
				return
			}
			switch limit := limitOf(r); {
			case limit == OwnSize:
			case compressed(r.Header):
				w.Header().Set("Accept-Encoding", "identity")
				refuse(w, http.StatusUnsupportedMediaType, "compressed_body", "a compressed body is not taken here")
				return
			case r.ContentLength > limit:
				ReadOn(w, r, 2*limit)
				refuse(w, http.StatusRequestEntityTooLarge, "too_large", tooLargeError(limit).Error())
				return
			case r.ContentLength >= 0: // the server hands on no more than that
			case limit <= JSONSize:
				b, _ := io.ReadAll(io.LimitReader(r.Body, limit+1))
				if int64(len(b)) > limit {
					ReadOn(w, r, 2*limit)
					refuse(w, http.StatusRequestEntityTooLarge, "too_large", tooLargeError(limit).Error())
					return
				}
				// What ended it, the handler hears when it reads on.
				r = withBody(r, io.MultiReader(bytes.NewReader(b), r.Body))
			default:
				// Too much to hold before it is known who sends it.
				r = withBody(r, countedBody{http.MaxBytesReader(w, r.Body, limit), limit})
			}
			next.ServeHTTP(w, r)
		})
	}
}

// BodyStatus is the status of the answer to a body that cannot be read: 408 when it was late,
// 413 when it was too large, else 400. The text of err is fit for the caller in the first two.
func BodyStatus(err error) int {
	var large tooLargeError
	switch {
	case Late(err):
		return http.StatusRequestTimeout
	case errors.As(err, &large):
		return http.StatusRequestEntityTooLarge
	}
	return http.StatusBadRequest
}

// compressed: a small body can be a large one when it is unpacked, as Connect does. None of
// our programs compresses a request.
func compressed(h http.Header) bool {
	for _, name := range []string{"Content-Encoding", "Connect-Content-Encoding", "Grpc-Encoding"} {
		if v := h.Get(name); v != "" && v != "identity" {
			return true
		}
	}
	return false
}

// refuse answers in a form that every caller of ours reads: some look for the code in
// "code", some in "error". No cache keeps it, because for some routes none may keep anything.
func refuse(w http.ResponseWriter, status int, code, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"code": code, "error": code, "message": message})
}

// withBody returns a copy: the server looks at the body of its own request afterwards.
func withBody(r *http.Request, body io.Reader) *http.Request {
	c := r.WithContext(r.Context())
	c.Body = struct {
		io.Reader
		io.Closer
	}{body, r.Body}
	return c
}

type countedBody struct {
	io.Reader
	limit int64
}

func (b countedBody) Read(p []byte) (int, error) {
	n, err := b.Reader.Read(p)
	if large := (*http.MaxBytesError)(nil); errors.As(err, &large) {
		err = tooLargeError(b.limit)
	}
	return n, err
}

type tooLargeError int64

func (e tooLargeError) Error() string {
	return fmt.Sprintf("the body of the request is larger than %d KB", int64(e)>>10)
}
