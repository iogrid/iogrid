package door

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/line"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/programs"
	sharedserver "github.com/iogrid/iogrid/coordinator/shared/server"
)

// early is for a refusal before the program hears of the request: a customer who still sends hears it too.
type early struct {
	http.ResponseWriter
	r *http.Request
}

func (w early) WriteHeader(status int) {
	sharedserver.ReadOn(w.ResponseWriter, w.r, 2*maxBody)
	w.ResponseWriter.WriteHeader(status)
}

// refuse answers instead of the program. The header says so, whatever the program answers itself.
func refuse(w http.ResponseWriter, status int, code, message string) {
	w.Header().Set("Iogrid-Error", code)
	w.Header().Set("Cache-Control", "no-store")
	programs.Refuse(w, status, code, message, "")
}

func notFound(w http.ResponseWriter) {
	refuse(w, http.StatusNotFound, "not_found", "There is no such program here.")
}

func notReady(w http.ResponseWriter) {
	w.Header().Set("Retry-After", comeAgain)
	refuse(w, http.StatusServiceUnavailable, "not_ready", "The program is not ready now.")
}

func computerGone(w http.ResponseWriter) {
	refuse(w, http.StatusServiceUnavailable, "computer_gone", "The computer with your program cannot be reached now.")
}

func tooLarge(w http.ResponseWriter) {
	refuse(w, http.StatusRequestEntityTooLarge, "too_large", "A request has at most 8 MB, and 32 KB of headers.")
}

func tooMany(w http.ResponseWriter) {
	refuse(w, http.StatusTooManyRequests, "too_many", "A program takes 16 requests at the same time.")
}

// fault is for what is wrong at our own end.
func (d *Door) fault(w http.ResponseWriter, r *http.Request, what string, err error) {
	if r.Context().Err() == nil {
		d.log.Error(what, slog.String("error", err.Error()))
	}
	refuse(w, http.StatusServiceUnavailable, "unavailable", "ioGrid cannot do this now. Please try again.")
}

var errTooLarge = errors.New("door: the body is too large")

// upload is the body of a request on its way to the program.
type upload struct {
	body io.Reader
	conn *http.ResponseController

	mu    sync.Mutex
	left  int64
	ended bool  // it is all in
	err   error // why it broke off
	ours  bool  // we have stopped to read it
}

func (u *upload) Read(p []byte) (int, error) {
	n, err := u.body.Read(p)
	u.mu.Lock()
	defer u.mu.Unlock()
	u.left -= int64(n)
	switch {
	case u.left < 0:
		n, err = 0, errTooLarge
		u.err = err
	case errors.Is(err, io.EOF):
		u.ended = true
	case err != nil && !u.ours:
		u.err = err
	}
	return n, err
}

// Close stops to read. It ends a Read that waits for the customer, which closing his body would not do.
func (u *upload) Close() error {
	u.mu.Lock()
	defer u.mu.Unlock()
	if !u.ended && !u.ours {
		u.ours = true
		_ = u.conn.SetReadDeadline(time.Now())
	}
	return nil
}

func (u *upload) stopped() bool {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.ours
}

// refuse answers a request that has no answer of the program.
func (u *upload) refuse(ctx context.Context, w http.ResponseWriter, err error) {
	u.mu.Lock()
	broken := u.err
	u.mu.Unlock()
	switch {
	case errors.Is(broken, errTooLarge):
		tooLarge(w)
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		refuse(w, http.StatusGatewayTimeout, "too_slow", "The answer was not there within 60 seconds.")
	case broken != nil || ctx.Err() != nil:
		panic(http.ErrAbortHandler) // the customer has gone, nobody reads this
	case errors.Is(err, line.ErrGone):
		computerGone(w)
	case errors.Is(err, line.ErrNoRun):
		notReady(w)
	case errors.Is(err, line.ErrBusy):
		tooMany(w)
	default:
		refuse(w, http.StatusBadGateway, "program_failed", "The program has not answered as it should.")
	}
}
