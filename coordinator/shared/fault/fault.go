// Package fault decides what a caller hears of an error. An error is written for us: it may
// name a host, an address, a login, a table, or what a server of ours has said. So this is
// the one door that an error goes through on its way out, for the answers in JSON (Of, New)
// and for those of Connect (Interceptor).
//
// An error about what the caller has sent goes out as it is, if nobody but our own code has
// had a word in it. Every other one is a fault: the caller hears a sentence that is always the
// same, with a number, and the log has one line with that number and all the rest.
package fault

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"reflect"
	"regexp"
	"slices"
	"strings"

	"connectrpc.com/connect"
	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/puddle/v2"
)

// What a caller can do about a fault.
const (
	TryAgain   = "please try again in a moment"
	StartAgain = "please start the sign-in again"
)

const notYourFault = "this did not work just now, and it is not your fault: "

// The codes of a fault. The first says that it may pass by itself.
const (
	Unavailable = "unavailable" // 503
	Internal    = "internal"    // 500
)

// Answer is what the caller hears.
type Answer struct {
	Status  int
	Code    string
	Message string
}

// Of is the answer to r when err came of it. status and code are for an error about what the
// caller has sent; one that is not, or a status of 500 or more, makes it a fault.
func Of(r *http.Request, status int, code string, err error) Answer {
	if status < http.StatusInternalServerError && ours(err) {
		return Answer{status, code, words(err)}
	}
	return New(r, err, TryAgain)
}

// words are those of err. What encoding/json says of a body speaks of its own reading, and may name
// the types of our program: the caller hears what is wrong with what he has sent.
func words(err error) string {
	if wrong, ok := errors.AsType[*json.UnmarshalTypeError](err); ok {
		if wrong.Field == "" {
			return "the body has the wrong type"
		}
		return fmt.Sprintf("the field %q has the wrong type", wrong.Field)
	}
	if broken, ok := errors.AsType[*json.SyntaxError](err); ok {
		return fmt.Sprintf("the body is not valid JSON: it breaks at byte %d", broken.Offset)
	}
	// encoding/json has no type for this one.
	if field, ok := strings.CutPrefix(err.Error(), "json: unknown field "); ok {
		return "the field " + field + " is not known here"
	}
	switch {
	case errors.Is(err, io.ErrUnexpectedEOF):
		return "the body ends too early"
	case errors.Is(err, io.EOF):
		return "the body is empty"
	}
	return err.Error()
}

// New is the answer to r for a fault, with what the caller can do about it.
func New(r *http.Request, err error, advice string) Answer {
	// Not the path, which may hold an address.
	return answer(r.Context(), chi.RouteContext(r.Context()).RoutePattern(), err, advice)
}

// Text answers r in plain text, for callers that read only the status. status is for an error
// about what the caller has sent, as in Of.
func Text(w http.ResponseWriter, r *http.Request, status int, err error) {
	a := Of(r, status, "", err)
	http.Error(w, a.Message, a.Status)
}

// told finds the number of a fault that another service of ours has given its answer.
var told = regexp.MustCompile("^" + regexp.QuoteMeta(notYourFault) + `[a-z -]+ \(fault [0-9a-f]{8}\)$`)

func answer(ctx context.Context, route string, err error, advice string) Answer {
	a := Answer{http.StatusInternalServerError, Internal, ""}
	if away(err) {
		a.Status, a.Code = http.StatusServiceUnavailable, Unavailable
	}
	if from, ok := errors.AsType[*connect.Error](err); ok && told.MatchString(from.Message()) {
		a.Message = from.Message() // the line stands in the log of that service
		return a
	}
	var b [4]byte
	_, _ = rand.Read(b[:]) // it never fails
	number := hex.EncodeToString(b[:])
	a.Message = notYourFault + advice + " (fault " + number + ")"

	level := slog.LevelError
	if errors.Is(ctx.Err(), context.Canceled) {
		level = slog.LevelInfo // the caller did not wait for the answer
	}
	slog.Default().Log(ctx, level, "a call failed, its caller has the number",
		slog.String("fault", number), slog.String("route", route), slog.String("error", err.Error()))
	return a
}

// Away is an error that says: something that we ask gave no answer. The call that has it in
// its chain may work in a moment.
type Away string

func (a Away) Error() string { return string(a) }

// Interceptor does the same for the methods of a Connect service. It belongs first in the
// list, so that it sees what the others say.
func Interceptor() connect.Interceptor { return interceptor{} }

type interceptor struct{}

func (interceptor) WrapUnary(next connect.UnaryFunc) connect.UnaryFunc {
	return func(ctx context.Context, req connect.AnyRequest) (connect.AnyResponse, error) {
		resp, err := next(ctx, req)
		if err != nil && !req.Spec().IsClient {
			return nil, forConnect(ctx, req.Spec().Procedure, err)
		}
		return resp, err
	}
}

func (interceptor) WrapStreamingClient(next connect.StreamingClientFunc) connect.StreamingClientFunc {
	return next
}

func (interceptor) WrapStreamingHandler(next connect.StreamingHandlerFunc) connect.StreamingHandlerFunc {
	return func(ctx context.Context, conn connect.StreamingHandlerConn) error {
		if err := next(ctx, conn); err != nil {
			return forConnect(ctx, conn.Spec().Procedure, err)
		}
		return nil
	}
}

func forConnect(ctx context.Context, procedure string, err error) error {
	if e, ok := errors.AsType[*connect.Error](err); ok && ours(e) {
		switch e.Code() {
		case connect.CodeInternal, connect.CodeUnknown, connect.CodeDataLoss:
		case connect.CodeUnavailable, connect.CodeDeadlineExceeded:
			if !connect.IsWireError(e) { // our own words: something is not set up here
				return err
			}
		default:
			return err
		}
	}
	a, code := answer(ctx, procedure, err, TryAgain), connect.CodeInternal
	if a.Code == Unavailable {
		code = connect.CodeUnavailable
	}
	return connect.NewError(code, errors.New(a.Message))
}

// The packages whose errors speak only of what they were given: ours, and those that read
// what a caller has sent. An error of any other one is a fault, also of one that nobody has
// thought of here.
var readers = []string{
	"github.com/iogrid/iogrid", "errors", "fmt",
	"connectrpc.com/connect", "google.golang.org/protobuf", "github.com/google/uuid",
	"encoding", "strconv", "time", "mime", "net/mail", "net/netip", "crypto",
}

// What libraries make with errors.New has the type of an error of ours. gone are those that
// say: the other side, or the caller, is not there any more. The rest begin with the name of
// their library.
var (
	gone  = []error{context.Canceled, net.ErrClosed, puddle.ErrClosedPool}
	named = regexp.MustCompile(`^(nats|redis|sql|pgx?|(net/)?http2?|smtp|s3): `)
)

// ours reports whether nobody but our own code has had a word in err. A type of ours that
// has plain words for the error of a library says so with ForCaller.
func ours(err error) bool {
	if err == nil {
		return true
	}
	if _, ok := err.(Away); ok || slices.Contains(gone, err) || named.MatchString(err.Error()) {
		return false
	}
	if e, ok := err.(interface{ ForCaller() bool }); ok {
		return e.ForCaller()
	}
	t := reflect.TypeOf(err)
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if !slices.ContainsFunc(readers, func(p string) bool {
		return t.PkgPath() == p || strings.HasPrefix(t.PkgPath(), p+"/")
	}) {
		return false
	}
	switch e := err.(type) {
	case interface{ Unwrap() error }:
		return ours(e.Unwrap())
	case interface{ Unwrap() []error }:
		return !slices.ContainsFunc(e.Unwrap(), func(err error) bool { return !ours(err) })
	}
	return true
}

// away reports whether something that we ask gave no answer, or said that it cannot just now,
// so that the same call may work in a moment.
func away(err error) bool {
	if _, ok := errors.AsType[Away](err); ok {
		return true
	}
	if _, ok := errors.AsType[net.Error](err); ok { // also a limit of time
		return true
	}
	if _, ok := errors.AsType[*pgconn.ConnectError](err); ok {
		return true
	}
	if e, ok := errors.AsType[*pgconn.PgError](err); ok {
		switch e.Code[:min(2, len(e.Code))] {
		case "08", "40", "53", "55", "57": // connection, two that met, no room, a lock, it stops
			return true
		}
		return e.Code == "25006" // it only reads: another server has taken over
	}
	if e, ok := errors.AsType[*connect.Error](err); ok &&
		(e.Code() == connect.CodeUnavailable || e.Code() == connect.CodeDeadlineExceeded) {
		return true
	}
	// A body that ends too early is an io.EOF too, but that is about what the caller has sent.
	return pgconn.SafeToRetry(err) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) ||
		slices.ContainsFunc(gone, func(e error) bool { return errors.Is(err, e) })
}
