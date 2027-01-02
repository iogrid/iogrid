//go:build integration

package handlers

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/rsa"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/iogrid/iogrid/coordinator/services/identity-svc/internal/auth"
	"github.com/iogrid/iogrid/coordinator/services/identity-svc/internal/siws"
	"github.com/iogrid/iogrid/coordinator/services/identity-svc/internal/store"
	"github.com/iogrid/iogrid/coordinator/services/identity-svc/internal/tokens"
	"github.com/iogrid/iogrid/coordinator/shared/fault"
)

// cutter ends the connection to the database in place of the n-th message on it.
// The database never hears that message, so it takes back what was not committed.
type cutter struct{ until atomic.Int32 }

type cutConn struct {
	net.Conn
	c *cutter
}

func (c cutConn) Write(b []byte) (int, error) {
	if c.c.until.Add(-1) == 0 {
		_ = c.Close()
		return 0, net.ErrClosed
	}
	return c.Conn.Write(b)
}

// connect returns another pool on the database of pool. It has a connection, which
// the next call takes without a test.
func (c *cutter) connect(t *testing.T, pool *pgxpool.Pool) *pgxpool.Pool {
	t.Helper()
	cfg := pool.Config()
	cfg.ConnConfig.DialFunc = func(ctx context.Context, network, addr string) (net.Conn, error) {
		conn, err := new(net.Dialer).DialContext(ctx, network, addr)
		if err != nil {
			return nil, err
		}
		return cutConn{conn, c}, nil
	}
	cfg.ShouldPing = func(context.Context, pgxpool.ShouldPingParams) bool { return false }
	cut, err := pgxpool.NewWithConfig(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := cut.Ping(t.Context()); err != nil {
		t.Fatal(err)
	}
	return cut
}

// accounts makes what a person proves who they are with.
type accounts struct {
	*testing.T
	st *store.Store
}

func (a accounts) link(email string) string {
	a.Helper()
	raw, err := tokens.Random32()
	if err != nil {
		a.Fatal(err)
	}
	if err := a.st.CreateMagicLinkToken(a.Context(), nil, &store.MagicLinkToken{
		TokenHash: tokens.SHA256Hex(raw), Email: email, Intent: store.IntentSignIn, ExpiresAt: time.Now().Add(time.Hour),
	}); err != nil {
		a.Fatal(err)
	}
	return raw
}

func (a accounts) session(user uuid.UUID) (id uuid.UUID, refreshToken string) {
	a.Helper()
	raw, err := tokens.Random32()
	if err != nil {
		a.Fatal(err)
	}
	s := &store.Session{UserID: user, RefreshTokenHash: tokens.SHA256Hex(raw), ExpiresAt: time.Now().Add(time.Hour)}
	if err := a.st.CreateSession(a.Context(), nil, s); err != nil {
		a.Fatal(err)
	}
	return s.ID, raw
}

// The connection to the database ends at any point of a call. The caller is told
// that it is no fault of theirs, and the same call works a moment later: what they
// proved themselves with is not used up, and nothing is half done.
func TestACutConnectionUsesNothingUp(t *testing.T) {
	pool, cleanup := pgFixture(t)
	defer cleanup()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	signer := tokens.NewSignerFromKeys(key, "test", "https://test.example", []string{"x"}, time.Minute)

	for _, kind := range []struct {
		name string
		// prepare returns the call of a new person, and what must not be logged.
		prepare func(a accounts, c *authCalls, email string) (method, path, body, secret string)
		advice  string // what the caller is told to do
		again   int    // the answer to the same call after the cut
		after   int    // and to one more: it is once only
	}{
		{"a link", func(a accounts, _ *authCalls, email string) (string, string, string, string) {
			raw := a.link(email)
			return http.MethodPost, "/v1/auth/magic-link/complete", `{"token":"` + raw + `"}`, raw
		}, fault.TryAgain, 200, 401},
		{"a link that a browser opens", func(a accounts, _ *authCalls, email string) (string, string, string, string) {
			raw := a.link(email)
			return http.MethodGet, "/v1/auth/magic-link/complete?token=" + raw, "", raw
		}, fault.TryAgain, 200, 401},
		{"refresh", func(a accounts, _ *authCalls, email string) (string, string, string, string) {
			_, raw := a.session(seedUser(a.T, a.Context(), a.st, email))
			return http.MethodPost, "/v1/auth/refresh", `{"refresh_token":"` + raw + `"}`, raw
		}, fault.TryAgain, 200, 200}, // good until the new one is used
		{"sign-out", func(a accounts, _ *authCalls, email string) (string, string, string, string) {
			_, raw := a.session(seedUser(a.T, a.Context(), a.st, email))
			return http.MethodPost, "/v1/auth/sign-out", `{"refresh_token":"` + raw + `"}`, raw
		}, fault.TryAgain, 200, 200},
		{"the end of another session", func(a accounts, c *authCalls, email string) (string, string, string, string) {
			c.me = seedUser(a.T, a.Context(), a.st, email)
			id, _ := a.session(c.me)
			return http.MethodDelete, "/v1/sessions/" + id.String(), "", id.String()
		}, fault.TryAgain, 200, 404},
		{"a wallet goes", func(a accounts, c *authCalls, email string) (string, string, string, string) {
			c.me = seedUser(a.T, a.Context(), a.st, email)
			pub, _, _ := ed25519.GenerateKey(rand.Reader)
			wallet := siws.EncodeAddress(pub)
			if err := a.st.CreateIdentifier(a.Context(), nil, &store.Identifier{UserID: c.me, Kind: store.KindSolana, Subject: wallet, Verified: true}); err != nil {
				a.Fatal(err)
			}
			return http.MethodDelete, "/v1/wallets/" + wallet, "", wallet
		}, fault.TryAgain, 200, 404},
		// A challenge is good for one signature, whatever comes of it.
		{"a wallet comes", func(a accounts, c *authCalls, email string) (string, string, string, string) {
			c.me = seedUser(a.T, a.Context(), a.st, email)
			pub, priv, _ := ed25519.GenerateKey(rand.Reader)
			wallet := siws.EncodeAddress(pub)
			started, err := c.svc.StartSiwsBinding(a.Context(), c.me, wallet)
			if err != nil {
				a.Fatal(err)
			}
			signature := siws.EncodeSignature(ed25519.Sign(priv, []byte(started.Challenge)))
			return http.MethodPost, "/v1/auth/siws/complete", `{"wallet_address":"` + wallet + `","signature":"` + signature + `"}`, signature
		}, fault.StartAgain, 401, 401},
	} {
		t.Run(kind.name, func(t *testing.T) {
			cuts := 0
			for at := int32(1); ; at++ {
				var c cutter
				cut := c.connect(t, pool)
				calls := newAuthCalls(t, auth.Options{Store: store.New(cut), Signer: signer}, siws.NewMemoryChallengeStore())
				email := fmt.Sprintf("kate%d.%s@example.org", at, uuid.NewString())
				method, path, body, secret := kind.prepare(accounts{t, store.New(pool)}, calls, email)
				calls.log.Reset()

				c.until.Store(at)
				code, errCode, message := calls.call(method, path, body)
				if c.until.Load() > 0 { // the call was over before
					if code != http.StatusOK {
						t.Errorf("without a cut: %d %s %q", code, errCode, message)
					}
					cut.Close()
					break
				}
				cuts++
				calls.isOurs(t, code, errCode, message, kind.advice, secret, email)
				if code, errCode, message := calls.call(method, path, body); code != kind.again {
					t.Errorf("again after a cut at message %d: %d %s %q, want %d", at, code, errCode, message, kind.again)
				}
				if code, errCode, message := calls.call(method, path, body); code != kind.after {
					t.Errorf("once more after a cut at message %d: %d %s %q, want %d", at, code, errCode, message, kind.after)
				}
				cut.Close()
				if t.Failed() {
					return
				}
			}
			t.Logf("cut at each of its %d messages", cuts)
			if cuts < 2 {
				t.Errorf("%d cuts: the call has more messages than that", cuts)
			}
		})
	}
}

// A header can hold any byte, and PostgreSQL takes UTF-8 only.
func TestALinkIsGoodForAnyUserAgent(t *testing.T) {
	pool, cleanup := pgFixture(t)
	defer cleanup()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	st := store.New(pool)
	svc := auth.New(auth.Options{Store: st, Signer: tokens.NewSignerFromKeys(key, "test", "https://test.example", []string{"x"}, time.Minute)})
	req := httptest.NewRequest(http.MethodPost, "/", nil)
	req.Header.Set("User-Agent", "Caf\xe9/1.0")
	if _, err := svc.CompleteMagicLink(t.Context(), accounts{t, st}.link("kate@example.org"), req); err != nil {
		t.Error(err)
	}
}

// Somebody else changes the row of a link at the same moment, and PostgreSQL ends
// the transaction that came later. That one is run again: the link is good.
func TestALinkIsGoodWhenTwoTransactionsMeet(t *testing.T) {
	pool, cleanup := pgFixture(t)
	defer cleanup()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	st := store.New(pool)
	signer := tokens.NewSignerFromKeys(key, "test", "https://test.example", []string{"x"}, time.Minute)
	calls := newAuthCalls(t, auth.Options{Store: st, Signer: signer}, nil)
	raw := accounts{t, st}.link("kate@example.org")

	other, err := pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = other.Rollback(context.Background()) }()
	if _, err := other.Exec(t.Context(), `UPDATE magic_link_tokens SET return_to = '/' WHERE token_hash = $1`, tokens.SHA256Hex(raw)); err != nil {
		t.Fatal(err)
	}
	got := make(chan string, 1)
	go func() {
		code, errCode, message := calls.call(http.MethodPost, "/v1/auth/magic-link/complete", `{"token":"`+raw+`"}`)
		got <- fmt.Sprint(code, errCode, message)
	}()
	for waits := false; !waits; {
		if err := pool.QueryRow(t.Context(), `
			SELECT EXISTS (SELECT 1 FROM pg_stat_activity
			                WHERE datname = current_database() AND wait_event_type = 'Lock' AND query LIKE '%UPDATE magic_link_tokens%')`).Scan(&waits); err != nil {
			t.Fatal(err)
		}
		select {
		case answer := <-got:
			t.Fatalf("the sign-in did not wait: %s", answer)
		case <-time.After(10 * time.Millisecond):
		}
	}
	if err := other.Commit(t.Context()); err != nil {
		t.Fatal(err)
	}
	if answer := <-got; answer != "200" {
		t.Errorf("a good link: %s", answer)
	}
}
