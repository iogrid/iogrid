package server

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"connectrpc.com/connect"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	billingv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/billing/v1"
	"github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/billing/v1/billingv1connect"
	"github.com/iogrid/iogrid/coordinator/services/vpn-svc/internal/store"
)

// numberBook is billing-svc: a number is valid once it is in the book.
type numberBook struct {
	billingv1connect.ApiKeyServiceClient
	in     map[string]bool
	closed bool // it can be read, and nobody writes in it
}

func (b *numberBook) Validate(_ context.Context, number string) (Key, error) {
	if !b.in[number] {
		return Key{}, errInvalidKey
	}
	id := uuid.NewSHA1(uuid.Nil, []byte(number)).String()
	return Key{Workspace: id, Customer: id, Tier: "SUBSCRIPTION_TIER_UNSPECIFIED"}, nil
}

func (b *numberBook) RegisterConsumerAccount(ctx context.Context, r *connect.Request[billingv1.RegisterConsumerAccountRequest]) (*connect.Response[billingv1.RegisterConsumerAccountResponse], error) {
	if ctx.Err() != nil || b.closed {
		return nil, errors.New("nobody writes it in")
	}
	b.in[r.Msg.GetAccountNumber()] = true
	return connect.NewResponse(&billingv1.RegisterConsumerAccountResponse{}), nil
}

// limited are the numbers of a service that lets in most new ones at once from one network.
func limited(most int) (*ConsumerRegisteringValidator, *numberBook) {
	b := &numberBook{in: map[string]bool{}}
	return &ConsumerRegisteringValidator{inner: b, client: b, numbers: newNumbers{most: most}}, b
}

const edge = "10.42.0.7:4711"

// cameFrom is a request that came to the address peer, and forwarded is what the edge has written of where it is from.
func cameFrom(peer, forwarded string) *http.Request {
	r := httptest.NewRequest("POST", "/", nil)
	r.RemoteAddr = peer
	if forwarded != "" {
		r.Header.Set("X-Forwarded-For", forwarded)
	}
	return r
}

// A program cannot make as many numbers as it likes, and nobody who has one is kept out by it.
func TestNewNumbers_NoNetworkMakesThemWithoutEnd(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		v, _ := limited(NewFromOneNetwork)
		last := 0
		newOne := func(r *http.Request) error {
			last++
			_, err := v.Validate(from(r), fmt.Sprintf("%016d", last))
			return err
		}
		for _, c := range []struct {
			name        string
			comes       func(n int) *http.Request
			most, again int // at once, and after two minutes
			stillComes  *http.Request
		}{
			{"one address, whatever it writes in front", func(n int) *http.Request { return cameFrom(edge, fmt.Sprintf("198.51.100.%d, 203.0.113.7", n%250)) }, 200, 4, cameFrom(edge, "203.0.113.8")},
			{"one network of IPv6", func(n int) *http.Request { return cameFrom(edge, fmt.Sprintf("2001:db8:1:2::%x", n+1)) }, 200, 4, cameFrom(edge, "2001:db8:1:3::1")},
			{"nobody can tell", func(n int) *http.Request { return cameFrom(fmt.Sprintf("10.42.0.%d:4711", n%250), "") }, 5000, 100, cameFrom(edge, "203.0.113.9")},
		} {
			come := func(when string, want int) {
				t.Helper()
				for n := range want {
					if err := newOne(c.comes(n)); err != nil {
						t.Fatalf("%s, %s: number %d: %v", c.name, when, n+1, err)
					}
				}
				if err := newOne(c.comes(want)); !errors.Is(err, errTooManyNew) {
					t.Errorf("%s, %s: one more after %d: %v", c.name, when, want, err)
				}
			}
			known := fmt.Sprintf("%016d", last+1)
			come("at once", c.most)
			if err := newOne(c.stillComes); err != nil {
				t.Errorf("%s: another network is kept out: %v", c.name, err)
			}
			if _, err := v.Validate(from(c.comes(0)), known); err != nil {
				t.Errorf("%s: a number that is known is kept out: %v", c.name, err)
			}
			time.Sleep(2 * time.Minute)
			come("after two minutes", c.again)
			time.Sleep(fullAgain)
			come("when it is full again", c.most)
		}
	})
}

func TestNewNumbers_NoNetworkIsKeptForTwoHours(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		v, _ := limited(3)
		for n := range 3 {
			if _, err := v.Validate(from(cameFrom(edge, "203.0.113.7")), fmt.Sprintf("%016d", n)); err != nil {
				t.Fatal(err)
			}
		}
		time.Sleep(5 * time.Minute)
		if _, err := v.Validate(from(cameFrom(edge, "203.0.113.8")), aNumber); err != nil {
			t.Fatal(err)
		}
		kept := func() int {
			v.numbers.mu.Lock()
			defer v.numbers.mu.Unlock()
			return len(v.numbers.full)
		}
		if kept() != 2 {
			t.Fatalf("%d networks are counted, not 2", kept())
		}
		time.Sleep(2*time.Hour - 5*time.Minute)
		synctest.Wait()
		if kept() != 0 {
			t.Errorf("%d networks are kept after two hours", kept())
		}
	})
}

// Whoever brings the code of a paid month is neither counted for his network nor kept out with it, and no code makes
// numbers without end either.
func TestNewNumbers_APaidMonthIsNotCountedForItsNetwork(t *testing.T) {
	const most = 12
	v, _ := limited(most)
	paid := paidMonths{}
	r := chi.NewRouter()
	if err := MountGuarded(r, store.NewMemory(), slog.New(slog.DiscardHandler), v, nil, Access{ServiceToken: svcToken, Customers: v, Months: paid}); err != nil {
		t.Fatal(err)
	}
	last := 0
	brings := func(address, secret string) (int, string) {
		last++
		req := httptest.NewRequest("POST", pathMonths, strings.NewReader(fmt.Sprintf(`{"api_key":"%016d","secret":"%s","kind":"android"}`, last, secret)))
		req.RemoteAddr = edge
		req.Header.Set("X-Forwarded-For", address)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w.Code, w.Body.String()
	}
	want := func(what, address, secret string, status int, word string) {
		t.Helper()
		if code, body := brings(address, secret); code != status || !strings.Contains(body, word) {
			t.Errorf("%s: %d %s, not %d %s", what, code, body, status, word)
		}
	}
	unpaid, used := strings.Repeat("ab", 32), strings.Repeat("cd", 32)
	paid[paidWith(aSecret)] = ""
	paid[paidWith(used)] = "the claim of somebody else"

	const full, other = "203.0.113.7", "203.0.113.8"
	for range most {
		want("a code that nobody has paid", full, unpaid, http.StatusNotFound, "not paid")
	}
	want("one more of them", full, unpaid, http.StatusServiceUnavailable, CodeTooManyNew)
	want("the first device of a paid month", full, aSecret, http.StatusOK, `"months":1`)
	want("the second one", full, aSecret, http.StatusOK, `"months":1`)
	want("a month that somebody else has used", full, used, http.StatusConflict, "used by somebody else")
	paid["away"] = paidWith(aSecret)
	want("a month that runs, while nobody can ask whether it is paid", full, aSecret, http.StatusOK, `"months":1`)
	delete(paid, "away")

	for range 2 {
		want("a fourth and a fifth device", other, aSecret, http.StatusOK, `"months":1`)
	}
	for range most {
		want("the other network has them all left", other, unpaid, http.StatusNotFound, "not paid")
	}
	for range 20 - 5 {
		want("more devices than a month has places", other, aSecret, http.StatusConflict, codeMonthFull)
	}
	want("numbers without end", other, aSecret, http.StatusServiceUnavailable, CodeTooManyNew)

	paid["away"] = paidWith(unpaid)
	want("nobody knows whether it is paid", full, unpaid, http.StatusServiceUnavailable, CodeTooManyNew)
}

// A try that made no number takes nothing away from whoever tries next, and a number that is made counts also when nobody
// waits for the answer any more.
func TestNewNumbers_OnlyWhatIsMadeCounts(t *testing.T) {
	v, book := limited(2)
	r := cameFrom(edge, "203.0.113.7")
	book.closed = true
	for range 5 {
		if _, err := v.Validate(from(r), aNumber); err == nil || errors.Is(err, errTooManyNew) {
			t.Fatalf("while nobody writes it in: %v", err)
		}
	}
	book.closed = false
	gone, hangUp := context.WithCancel(r.Context())
	hangUp()
	for n := range 2 {
		if _, err := v.Validate(from(r.WithContext(gone)), fmt.Sprintf("%016d", n)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := v.Validate(from(r), aNumber); !errors.Is(err, errTooManyNew) {
		t.Errorf("one more than two: %v", err)
	}
}

// slowBook is billing-svc on a day when it answers too late: nobody knows whether the number is written in.
type slowBook struct {
	billingv1connect.UnimplementedApiKeyServiceHandler
}

func (slowBook) RegisterConsumerAccount(ctx context.Context, _ *connect.Request[billingv1.RegisterConsumerAccountRequest]) (*connect.Response[billingv1.RegisterConsumerAccountResponse], error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

// Whoever makes billing-svc slow gets no numbers that are not counted.
func TestNewNumbers_ALateAnswerCounts(t *testing.T) {
	_, h := billingv1connect.NewApiKeyServiceHandler(slowBook{})
	srv := httptest.NewServer(h)
	defer srv.Close()
	v := NewConsumerRegisteringValidator(&numberBook{}, srv.URL, &http.Client{Timeout: 100 * time.Millisecond}, 2)
	r := cameFrom(edge, "203.0.113.7")
	for range 2 {
		if _, err := v.Validate(from(r), aNumber); err == nil || errors.Is(err, errTooManyNew) {
			t.Fatalf("an answer that is too late: %v", err)
		}
	}
	if _, err := v.Validate(from(r), aNumber); !errors.Is(err, errTooManyNew) {
		t.Errorf("one more than two: %v", err)
	}
}
