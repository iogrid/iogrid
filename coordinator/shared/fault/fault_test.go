package fault

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/puddle/v2"
	"google.golang.org/protobuf/types/known/emptypb"
)

// records makes a buffer the log for one test.
func records(t *testing.T) *bytes.Buffer {
	t.Helper()
	var b bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&b, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })
	return &b
}

type line struct{ Level, Msg, Fault, Route, Error string }

func lines(t *testing.T, b *bytes.Buffer) (all []line) {
	t.Helper()
	for d := json.NewDecoder(b); ; {
		var l line
		if err := d.Decode(&l); errors.Is(err, io.EOF) {
			return all
		} else if err != nil {
			t.Fatal(err)
		}
		all = append(all, l)
	}
}

// plain is a type of ours that says a thing of its own.
type plain struct {
	inner error
	says  bool
}

func (p plain) Error() string   { return "in plain words" }
func (p plain) Unwrap() error   { return p.inner }
func (p plain) ForCaller() bool { return p.says }

func dialError(t *testing.T) error {
	t.Helper()
	_, err := net.Dial("tcp", "127.0.0.1:1")
	if err == nil {
		t.Fatal("something listens on port 1")
	}
	return err
}

// brokenLogin is what pgx says of a server that is not there: its address, user and database.
func brokenLogin(t *testing.T) error {
	t.Helper()
	_, err := pgx.Connect(context.Background(), "postgres://the_user:x@127.0.0.1:1/the_database?sslmode=disable")
	if err == nil || !strings.Contains(err.Error(), "the_user") {
		t.Fatalf("an error with the user: %v", err)
	}
	return err
}

func TestOf(t *testing.T) {
	_, number := strconv.Atoi("x")
	_, id := uuid.Parse("x")
	ours := errors.New("a handle has 3 to 30 characters")
	pg := func(code string) error { return &pgconn.PgError{Code: code, Message: "the_table"} }
	for name, c := range map[string]struct {
		err    error
		status int // of the answer, when the status for the caller is 400
	}{
		"ours":                     {ours, 400},
		"ours around ours":         {fmt.Errorf("the body: %w", ours), 400},
		"two of ours":              {errors.Join(ours, ours), 400},
		"a number":                 {fmt.Errorf("limit: %w", number), 400},
		"an id":                    {fmt.Errorf("id: %w", id), 400},
		"plain words":              {plain{dialError(t), true}, 400},
		"no plain words":           {plain{nil, false}, 500},
		"away":                     {Away("the prices are away"), 503},
		"away in ours":             {fmt.Errorf("no price: %w", Away("away")), 503},
		"away beside ours":         {errors.Join(ours, Away("away")), 503},
		"no connection":            {fmt.Errorf("get: %w", dialError(t)), 503},
		"no database":              {fmt.Errorf("store: %w", brokenLogin(t)), 503},
		"a library without types":  {fmt.Errorf("publish: %w", errors.New("nats: no responders available for request")), 500},
		"no row, without types":    {sql.ErrNoRows, 500},
		"a closed pool":            {puddle.ErrClosedPool, 503},
		"a call that was given up": {fmt.Errorf("store: %w", context.Canceled), 503},
		"out of time":              {fmt.Errorf("store: %w", context.DeadlineExceeded), 503},
		"the database stops":       {fmt.Errorf("store: %w", pg("57P01")), 503},
		"the database has no room": {pg("53300"), 503},
		"two that met":             {pg("40001"), 503},
		"it only reads":            {pg("25006"), 503},
		"a missing table":          {fmt.Errorf("store: %w", pg("42P01")), 500},
		"a rule of a table":        {pg("23505"), 500},
		"no row":                   {pgx.ErrNoRows, 500},
		"a file":                   {&os.PathError{Op: "open", Path: "/etc/x", Err: os.ErrNotExist}, 500},
		"a service away":           {connect.NewError(connect.CodeUnavailable, dialError(t)), 503},
	} {
		t.Run(name, func(t *testing.T) {
			log := records(t)
			var a Answer
			r := chi.NewRouter()
			r.Get("/v1/things/{id}", func(_ http.ResponseWriter, r *http.Request) { a = Of(r, 400, "invalid_argument", c.err) })
			r.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/v1/things/of-ada", nil))
			got := lines(t, log)
			if c.status == 400 {
				if a != (Answer{400, "invalid_argument", c.err.Error()}) || len(got) > 0 {
					t.Errorf("%+v, in the log %+v; want the words of the error, and no line", a, got)
				}
				return
			}
			code := map[int]string{500: "internal", 503: "unavailable"}[c.status]
			found := regexp.MustCompile(`^this did not work just now, and it is not your fault: please try again in a moment \(fault ([0-9a-f]{8})\)$`).FindStringSubmatch(a.Message)
			if a.Status != c.status || a.Code != code || found == nil {
				t.Fatalf("%+v, want %d %s and the sentence with a number", a, c.status, code)
			}
			if len(got) != 1 || got[0].Level != "ERROR" || got[0].Fault != found[1] || got[0].Route != "/v1/things/{id}" || got[0].Error != c.err.Error() {
				t.Errorf("in the log: %+v", got)
			}
		})
	}
}

// The words of encoding/json name the struct of our program and the type in it.
func TestAWrongTypeNamesOnlyTheField(t *testing.T) {
	var order struct {
		Place struct {
			Computers int `json:"computers"`
		} `json:"place"`
	}
	for body, want := range map[string]string{
		`{"place":{"computers":"two"}}`: `the field "place.computers" has the wrong type`,
		`[]`:                            `the body has the wrong type`,
	} {
		err := json.Unmarshal([]byte(body), &order)
		for _, err := range []error{err, fmt.Errorf("the body: %w", err)} {
			if a := Of(httptest.NewRequest("POST", "/", nil), 400, "invalid_argument", err); a != (Answer{400, "invalid_argument", want}) {
				t.Errorf("%s: %+v, want %q", body, a, want)
			}
		}
	}
}

// A body that cannot be read is the caller's: he hears where it breaks, and not how our library reads it.
func TestABrokenBodyGetsASentenceOfOurs(t *testing.T) {
	log := records(t)
	for body, want := range map[string]string{
		`{broken`:             "the body is not valid JSON: it breaks at byte 2",
		`yes`:                 "the body is not valid JSON: it breaks at byte 1",
		`{"code":"a"`:         "the body ends too early",
		``:                    "the body is empty",
		`{"code":"a","b":1}`:  `the field "b" is not known here`,
		`{"code":["a", "b"]}`: `the field "code" has the wrong type`,
	} {
		dec := json.NewDecoder(strings.NewReader(body))
		dec.DisallowUnknownFields()
		err := dec.Decode(&struct {
			Code string `json:"code"`
		}{})
		if a := Of(httptest.NewRequest("POST", "/", nil), 400, "bad_request", err); a != (Answer{400, "bad_request", want}) {
			t.Errorf("%s: %+v, want %q", body, a, want)
		}
	}
	half := json.Unmarshal([]byte("{"), &struct{}{})
	for err, want := range map[error]string{
		fmt.Errorf("the body: %w", half):                "the body is not valid JSON: it breaks at byte 1",
		fmt.Errorf("the body: %w", io.ErrUnexpectedEOF): "the body ends too early",
	} {
		if a := Of(httptest.NewRequest("POST", "/", nil), 400, "bad_request", err); a.Status != 400 || a.Message != want {
			t.Errorf("%v: %+v, want %q", err, a, want)
		}
	}
	if log.Len() > 0 {
		t.Errorf("in the log: %s", log)
	}
}

// A status that says it is our fault never has the words of an error, whoever has written them.
func TestAStatusOfOursHasNoWords(t *testing.T) {
	records(t)
	w := httptest.NewRecorder()
	Text(w, httptest.NewRequest("GET", "/", nil), 502, errors.New("in our own words"))
	if w.Code != 500 || !strings.HasPrefix(w.Body.String(), notYourFault) {
		t.Errorf("%d %s", w.Code, w.Body)
	}
	w = httptest.NewRecorder()
	Text(w, httptest.NewRequest("GET", "/", nil), 500, fmt.Errorf("store: %w", io.ErrUnexpectedEOF))
	if w.Code != 503 { // the connection to the database has broken off
		t.Errorf("%d %s", w.Code, w.Body)
	}
	w = httptest.NewRecorder()
	Text(w, httptest.NewRequest("GET", "/", nil), 400, errors.New("in our own words"))
	if w.Code != 400 || w.Body.String() != "in our own words\n" {
		t.Errorf("%d %s", w.Code, w.Body)
	}
}

func TestTwoFaultsHaveTwoNumbers(t *testing.T) {
	log := records(t)
	r := httptest.NewRequest("GET", "/", nil)
	one, two := New(r, io.EOF, StartAgain), New(r, io.EOF, StartAgain)
	if one.Message == two.Message || !strings.Contains(one.Message, ": please start the sign-in again (fault ") {
		t.Errorf("%q and %q", one.Message, two.Message)
	}
	ctx, hangUp := context.WithCancel(context.Background())
	hangUp()
	New(r.WithContext(ctx), io.EOF, TryAgain)
	if got := lines(t, log); len(got) != 3 || got[0].Level != "ERROR" || got[2].Level != "INFO" {
		t.Errorf("only who has gone is no error: %+v", got)
	}
}

// Of what a handler of Connect returns, the caller hears the same as of one in JSON, also at
// the end of a stream. An answer that a service of ours has given a number keeps it.
func TestInterceptor(t *testing.T) {
	log := records(t)
	var fails error
	mux := http.NewServeMux()
	first := connect.WithInterceptors(Interceptor())
	mux.Handle("/s/One", connect.NewUnaryHandler("/s/One", func(context.Context, *connect.Request[emptypb.Empty]) (*connect.Response[emptypb.Empty], error) {
		if fails == nil {
			return connect.NewResponse(&emptypb.Empty{}), nil
		}
		return nil, fails
	}, first))
	mux.Handle("/s/Many", connect.NewServerStreamHandler("/s/Many", func(_ context.Context, _ *connect.Request[emptypb.Empty], s *connect.ServerStream[emptypb.Empty]) error {
		if err := s.Send(&emptypb.Empty{}); err != nil {
			return err
		}
		return fails
	}, first))
	srv := httptest.NewServer(mux)
	defer srv.Close()
	one := connect.NewClient[emptypb.Empty, emptypb.Empty](srv.Client(), srv.URL+"/s/One", connect.WithInterceptors(Interceptor()))
	many := connect.NewClient[emptypb.Empty, emptypb.Empty](srv.Client(), srv.URL+"/s/Many")
	calls := map[string]func() error{
		"/s/One": func() error {
			_, err := one.CallUnary(context.Background(), connect.NewRequest(&emptypb.Empty{}))
			return err
		},
		"/s/Many": func() error {
			stream, err := many.CallServerStream(context.Background(), connect.NewRequest(&emptypb.Empty{}))
			if err != nil {
				return err
			}
			defer func() { _ = stream.Close() }()
			for stream.Receive() {
			}
			return stream.Err()
		},
	}
	of := func(code connect.Code, err error) error { return connect.NewError(code, err) }
	raw := brokenLogin(t)
	told := of(connect.CodeUnavailable, errors.New(notYourFault+"please try again in a moment (fault 0123abcd)"))
	for name, c := range map[string]struct {
		err  error
		code connect.Code
		says string // else the sentence with a number
	}{
		"nothing":                 {err: nil},
		"ours":                    {of(connect.CodeInvalidArgument, errors.New("no name")), connect.CodeInvalidArgument, "no name"},
		"not set up here":         {of(connect.CodeUnavailable, errors.New("no proxy here")), connect.CodeUnavailable, "no proxy here"},
		"a driver, as ours":       {of(connect.CodeInvalidArgument, raw), connect.CodeUnavailable, ""},
		"a driver, not found":     {of(connect.CodeNotFound, fmt.Errorf("get: %w", raw)), connect.CodeUnavailable, ""},
		"a driver":                {raw, connect.CodeUnavailable, ""},
		"a table":                 {of(connect.CodeAlreadyExists, &pgconn.PgError{Code: "23505"}), connect.CodeInternal, ""},
		"without a code":          {errors.New("something"), connect.CodeInternal, ""},
		"internal":                {of(connect.CodeInternal, errors.New("the store is not configured")), connect.CodeInternal, ""},
		"what a service has told": {told, connect.CodeUnavailable, "0123abcd"},
	} {
		for procedure, call := range calls {
			t.Run(name+procedure, func(t *testing.T) {
				log.Reset()
				fails = c.err
				err := call()
				got := lines(t, log)
				if c.err == nil {
					if err != nil || len(got) > 0 {
						t.Errorf("%v, in the log %+v", err, got)
					}
					return
				}
				var e *connect.Error
				if !errors.As(err, &e) || e.Code() != c.code {
					t.Fatalf("%v, want %s", err, c.code)
				}
				if c.says != "" {
					if !strings.Contains(e.Message(), c.says) || len(got) > 0 {
						t.Errorf("%q, in the log %+v; want %q and no line", e.Message(), got, c.says)
					}
					return
				}
				if len(got) != 1 || !strings.HasSuffix(e.Message(), "(fault "+got[0].Fault+")") || got[0].Route != procedure || got[0].Error != c.err.Error() {
					t.Errorf("%q, in the log %+v", e.Message(), got)
				}
			})
		}
	}

	// A service that passes on what it was told by another one: raw text gets a number here.
	log.Reset()
	fails = of(connect.CodeInvalidArgument, errors.New("no name"))
	passed := forConnect(context.Background(), "/t/Pass", calls["/s/One"]())
	if connect.CodeOf(passed) != connect.CodeInvalidArgument || log.Len() > 0 {
		t.Errorf("%v, in the log %s", passed, log)
	}
	older := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusServiceUnavailable)
		_ = json.NewEncoder(w).Encode(map[string]string{"code": "unavailable", "message": raw.Error()})
	}))
	defer older.Close()
	_, err := connect.NewClient[emptypb.Empty, emptypb.Empty](older.Client(), older.URL+"/s/One", connect.WithProtoJSON()).
		CallUnary(context.Background(), connect.NewRequest(&emptypb.Empty{}))
	if err == nil || !strings.Contains(err.Error(), "the_user") {
		t.Fatalf("this proves nothing: %v", err)
	}
	if passed = forConnect(context.Background(), "/t/Pass", err); connect.CodeOf(passed) != connect.CodeUnavailable || !strings.Contains(passed.Error(), notYourFault) {
		t.Errorf("%v", passed)
	}
}
