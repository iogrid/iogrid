package server

import (
	"io"
	"net/http"
	"time"
)

// IdleLimit ends a request whose client sends or takes nothing for that long. It is
// for routes that carry large files in a service with LongLivedStreams, in the place of
// BodyWithin.
func IdleLimit(limit time.Duration) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			c := idleConn{http.NewResponseController(w), limit}
			// A copy: the server looks at the body of its own request afterwards.
			r = r.WithContext(r.Context())
			if r.Body != nil && r.Body != http.NoBody {
				c.reading()
				r.Body = idleBody{r.Body, c}
			}
			// The connection may serve another request.
			defer func() { _ = c.rc.SetWriteDeadline(time.Time{}) }()
			next.ServeHTTP(idleWriter{w, c}, r)
		})
	}
}

type idleConn struct {
	rc    *http.ResponseController
	limit time.Duration
}

// The errors are ignored: a test's recorder has no deadlines.
func (c idleConn) reading() { _ = c.rc.SetReadDeadline(time.Now().Add(c.limit)) }
func (c idleConn) writing() { _ = c.rc.SetWriteDeadline(time.Now().Add(c.limit)) }

type idleBody struct {
	io.ReadCloser
	c idleConn
}

func (b idleBody) Read(p []byte) (int, error) {
	b.c.reading()
	n, err := b.ReadCloser.Read(p)
	if err == io.EOF {
		// It is all in, and what is done with it may take longer. After any other
		// error the limit stays: the server reads on before it sends the answer.
		_ = b.c.rc.SetReadDeadline(time.Time{})
	}
	return n, err
}

type idleWriter struct {
	http.ResponseWriter
	c idleConn
}

func (w idleWriter) Write(p []byte) (int, error) {
	w.c.writing()
	return w.ResponseWriter.Write(p)
}

func (w idleWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }
