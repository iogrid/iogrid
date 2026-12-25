//go:build integration

package startup

import (
	"bufio"
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"maps"
	"net"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// mailbox is a mail server that keeps what it gets.
func mailbox(t *testing.T) (host, port string, mails <-chan string) {
	t.Helper()
	return slowMailbox(t, func() {})
}

// slowMailbox greets nobody before wait returns.
func slowMailbox(t *testing.T, wait func()) (host, port string, mails <-chan string) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	got := make(chan string, 10)
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				wait()
				fmt.Fprint(c, "220 test\r\n")
				for in := bufio.NewScanner(c); in.Scan(); {
					if in.Text() != "DATA" {
						fmt.Fprint(c, "250 ok\r\n")
						continue
					}
					fmt.Fprint(c, "354 go on\r\n")
					var mail strings.Builder
					for in.Scan() && in.Text() != "." {
						mail.WriteString(in.Text() + "\n")
					}
					got <- mail.String()
					fmt.Fprint(c, "250 ok\r\n")
				}
			}()
		}
	}()
	host, port, _ = net.SplitHostPort(l.Addr().String())
	return host, port, got
}

// signIn follows the link of the mail and returns the access token.
func signIn(t *testing.T, identity *run, mails <-chan string, email string) string {
	t.Helper()
	identity.post(t, "/v1/auth/magic-link/request", "Accept", "*/*", fmt.Sprintf(`{"email":%q}`, email))
	var link []string
	select {
	case m := <-mails:
		link = regexp.MustCompile(`token=([\w-]+)`).FindStringSubmatch(m)
	case <-time.After(10 * time.Second):
	}
	if link == nil {
		t.Fatalf("no mail with a link:\n%s", &identity.out)
	}
	var answer struct {
		AccessToken string `json:"access_token"`
	}
	body := identity.post(t, "/v1/auth/magic-link/complete", "Accept", "*/*", fmt.Sprintf(`{"token":%q}`, link[1]))
	if err := json.Unmarshal(body, &answer); err != nil || answer.AccessToken == "" {
		t.Fatalf("no token (%v)", err)
	}
	return answer.AccessToken
}

// The token that identity-svc gives at a sign-in is good at gateway-bff, which
// keeps running while the signing key changes twice: from key files to a secret,
// and to another secret.
func TestTokenOfASignIn(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	identity, bff := find(t, w, "identity-svc", "signin", "127.0.0.1:1"), find(t, w, "gateway-bff", "signin", "127.0.0.1:1")
	identity.withValkey(t, w.valkey.admin.Options().Addr, w.valkey.number(t))
	host, port, mails := mailbox(t)
	identity.env["SMTP_HOST"], identity.env["SMTP_PORT"], identity.env["SMTP_STARTTLS"] = host, port, "false"
	const pair = services + "/identity-svc/internal/auth/fixtures/jwt_test"
	first, second := identity.env["JWT_PREVIOUS_SIGNING_SECRET_FILE"], identity.env["JWT_SIGNING_SECRET_FILE"]
	for _, name := range []string{"GOOGLE_CLIENT_ID", "GOOGLE_CLIENT_SECRET_FILE", "SMTP_USERNAME_FILE", "SMTP_PASSWORD_FILE"} {
		delete(identity.env, name)
	}
	setKeys := func(keys map[string]string) {
		for _, name := range []string{"JWT_PRIVATE_KEY_PATH", "JWT_PUBLIC_KEY_PATH", "JWT_SIGNING_SECRET_FILE",
			"JWT_PREVIOUS_SIGNING_SECRET_FILE", "JWT_VERIFIER_PUBLIC_KEY_PATHS"} {
			delete(identity.env, name)
		}
		maps.Copy(identity.env, keys)
	}

	bff.env["IDENTITY_SVC_URL"] = "http://" + identity.health
	bff.env["JWKS_URL"] = "http://" + identity.health + "/v1/.well-known/jwks.json"
	bff.env["IOGRID_SERVICE_TOKEN_FILE"] = identity.env["IOGRID_SERVICE_TOKEN_FILE"]
	bff.start(t, "gateway-bff")
	bff.ready(t)

	var tokens []string
	for i, keys := range []map[string]string{
		{"JWT_PRIVATE_KEY_PATH": pair + ".key", "JWT_PUBLIC_KEY_PATH": pair + ".pub"},
		{"JWT_SIGNING_SECRET_FILE": first, "JWT_VERIFIER_PUBLIC_KEY_PATHS": "primary=" + pair + ".pub"},
		{"JWT_SIGNING_SECRET_FILE": second, "JWT_PREVIOUS_SIGNING_SECRET_FILE": first},
	} {
		setKeys(keys)
		identity.start(t, "identity-svc")
		identity.ready(t)
		tokens = append(tokens, signIn(t, identity, mails, fmt.Sprintf("user%d@example.com", i)))
		// The newest first: its unknown key makes gateway-bff read the keys again.
		for n := i; n >= 0; n-- {
			want := 200
			if n < i-1 {
				want = 401 // its key is gone since two changes
			}
			for _, r := range []*run{bff, identity} {
				path := map[*run]string{bff: "/api/v1/me", identity: "/v1/sessions/"}[r]
				if got := r.call(t, "GET", path, "Authorization", "Bearer "+tokens[n], ""); got != want {
					t.Errorf("with key %d, the token of key %d gets %d from %s, want %d", i, n, got, path, want)
				}
			}
		}
		if got := identity.call(t, "POST", "/v1/auth/google/start", "", "", "{}"); got != 501 {
			t.Errorf("a sign-in with Google, which is not set up, gets %d", got)
		}
		identity.stop(t)
	}

	// Everything in the token is right, only the key is not the one it names.
	_, foreign, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	signed := tokens[2][:strings.LastIndexByte(tokens[2], '.')]
	forged := signed + "." + base64.RawURLEncoding.EncodeToString(ed25519.Sign(foreign, []byte(signed)))
	if got := bff.call(t, "GET", "/api/v1/me", "Authorization", "Bearer "+forged, ""); got != 401 {
		t.Errorf("a token signed with a foreign key gets %d", got)
	}
	// Its own signature is good without identity-svc, which is gone: 503 is what the page behind it says.
	if got := bff.call(t, "GET", "/api/v1/me", "Authorization", "Bearer "+tokens[2], ""); got != 503 {
		t.Errorf("the token with its own signature gets %d", got)
	}
	bff.stop(t)
	identity.silent(t)
	bff.silent(t)

	short := identity.value["JWT_SIGNING_SECRET"][:31]
	for name, keys := range map[string]map[string]string{
		"no key":     {},
		"both forms": {"JWT_SIGNING_SECRET_FILE": second, "JWT_PRIVATE_KEY_PATH": pair + ".key", "JWT_PUBLIC_KEY_PATH": pair + ".pub"},
		"too short":  {"JWT_SIGNING_SECRET_FILE": writeFile(t, t.TempDir(), "short", short)},
	} {
		t.Run(name, func(t *testing.T) {
			setKeys(keys)
			refused := &run{w: w, env: identity.env, marks: map[string]string{"the secret": short}}
			refused.start(t, "identity-svc")
			select {
			case err := <-refused.exited:
				if err == nil {
					t.Error("it ended without an error")
				}
			case <-time.After(20 * time.Second):
				t.Fatal("it started")
			}
			if !strings.Contains(refused.out.String(), "JWT_SIGNING_SECRET") {
				t.Errorf("it does not name the setting:\n%s", &refused.out)
			}
			refused.silent(t)
		})
	}
	if _, err := os.Stat(pair + ".key"); err != nil {
		t.Fatal(err) // else "both forms" proves nothing
	}
}

// The limits of the settings hold for the mails with a sign-in link, and a mail that
// is on its way when the service has to stop still arrives.
func TestMailsWithASignInLink(t *testing.T) {
	w := newWorld(t)
	identity := find(t, w, "identity-svc", "mails", "127.0.0.1:1")
	identity.withValkey(t, w.valkey.admin.Options().Addr, 1)
	var slow atomic.Bool
	reached := make(chan struct{}, 10)
	host, port, mails := slowMailbox(t, func() {
		if slow.Load() {
			reached <- struct{}{}
			time.Sleep(3 * time.Second)
		}
	})
	maps.Copy(identity.env, map[string]string{
		"SMTP_HOST": host, "SMTP_PORT": port, "SMTP_STARTTLS": "false",
		"MAGIC_LINK_PER_EMAIL_PER_HOUR": "2", "MAGIC_LINK_PER_IP_PER_HOUR": "4", "MAGIC_LINK_UNKNOWN_IP_PER_HOUR": "5",
	})
	for _, name := range []string{"SMTP_USERNAME_FILE", "SMTP_PASSWORD_FILE"} {
		delete(identity.env, name)
	}
	identity.start(t, "identity-svc")
	identity.ready(t)
	run := time.Now().UnixNano() // the counts of a run before this one are still there
	ask := func(caller, address string) int {
		t.Helper()
		return identity.call(t, "POST", "/v1/auth/magic-link/request", "X-Forwarded-For", caller, fmt.Sprintf(`{"email":%q}`, address))
	}
	arrived := func(within time.Duration) (n int) {
		for {
			select {
			case <-mails:
				n++
			case <-time.After(within):
				return n
			}
		}
	}
	known := fmt.Sprintf("2001:db8:%x:%x::1", run>>16&0xffff, run&0xffff)
	for name, c := range map[string]struct {
		caller string
		want   int
	}{"a caller": {known, 4}, "all callers without an address": {"10.42.0.1", 5}} {
		for i := range 9 {
			if got := ask(c.caller, fmt.Sprintf("%s%d.%d@example.com", name[:1], i, run)); got != 200 {
				t.Errorf("%s: ask %d gets %d", name, i+1, got)
			}
		}
		if n := arrived(2 * time.Second); n != c.want {
			t.Errorf("%s: %d mails, want %d", name, n, c.want)
		}
	}
	elsewhere := fmt.Sprintf("2001:db9:%x:%x::1", run>>16&0xffff, run&0xffff)
	for i := range 3 {
		want := 200
		if i == 2 {
			want = 429
		}
		if got := ask(elsewhere, fmt.Sprintf("one.%d@example.com", run)); got != want {
			t.Errorf("ask %d for one address gets %d, want %d", i+1, got, want)
		}
	}
	if n := arrived(2 * time.Second); n != 2 {
		t.Errorf("%d mails to one address, want 2", n)
	}

	slow.Store(true)
	if got := ask(elsewhere, fmt.Sprintf("last.%d@example.com", run)); got != 200 {
		t.Fatalf("the last ask gets %d", got)
	}
	<-reached
	identity.stop(t)
	if n := arrived(100 * time.Millisecond); n != 1 {
		t.Errorf("%d mails after the end of the service, want the one that was on its way:\n%s", n, &identity.out)
	}
}

// The operator's command writes the list, and the service that is closed goes by it: a
// person comes in, and her session ends when she is taken off the list.
func TestInvitedOnly(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	identity := find(t, w, "identity-svc", "invited", "127.0.0.1:1")
	identity.withValkey(t, w.valkey.admin.Options().Addr, w.valkey.number(t))
	host, port, mails := mailbox(t)
	maps.Copy(identity.env, map[string]string{
		"SMTP_HOST": host, "SMTP_PORT": port, "SMTP_STARTTLS": "false", "IOGRID_PRIVATE_BETA": "true",
	})
	for _, name := range []string{"SMTP_USERNAME_FILE", "SMTP_PASSWORD_FILE"} {
		delete(identity.env, name)
	}
	identity.start(t, "identity-svc")
	identity.ready(t)

	const open = "lets in everybody"
	invited := func(closed, line string, wantCode int, wantOut, wantErrs string) {
		t.Helper()
		cmd := exec.Command(identity.cmd.Path, strings.Fields(line)...)
		cmd.Env = append(identity.cmd.Env, "IOGRID_PRIVATE_BETA="+closed)
		var out, errs bytes.Buffer
		cmd.Stdout, cmd.Stderr = &out, &errs
		_ = cmd.Run()
		_, _ = identity.out.Write(errs.Bytes()) // silent looks at it, too
		if code := cmd.ProcessState.ExitCode(); code != wantCode || out.String() != wantOut {
			t.Errorf("%s: %d\n%s%s", line, code, &out, &errs)
		}
		if !strings.Contains(errs.String(), wantErrs) || wantErrs == "" && errs.Len() > 0 {
			t.Errorf("%s says %q, want %q", line, &errs, wantErrs)
		}
	}
	invited("true", "invited list", 0, "", "")
	invited("true", "invited add Ann@Example.org ben@xn--bcher-kva.example", 0, "ann@example.org is invited\nben@bücher.example is invited\n", "")
	invited("true", "invited add ann@example.org", 0, "ann@example.org was invited before\n", "")
	invited("true", "invited list", 0, "ann@example.org\nben@bücher.example\n", "")
	invited("true", "invited add nobody kate@example.org", 1, "kate@example.org is invited\n", "not one bare e-mail address")
	invited("true", "invited remove KATE@example.org", 0, "kate@example.org is not invited any more\n", "")
	invited("true", "invited remove kate@example.org", 0, "kate@example.org was not invited\n", "")
	invited("false", "invited remove ben@bücher.example", 0, "ben@bücher.example is not invited any more\n", open)
	invited("perhaps", "invited list", 1, "", "InvitedOnly")
	for _, line := range []string{"invited", "invited add", "invited remove", "invited list all", "invited drop ann@example.org", "serve now", "serve"} {
		invited("true", line, 2, "", "usage")
	}

	signIn(t, identity, mails, "ann@example.org")
	identity.post(t, "/v1/auth/magic-link/request", "Accept", "*/*", `{"email":"ann@example.org"}`)
	link := regexp.MustCompile(`token=([\w-]+)`).FindStringSubmatch(<-mails)
	var session struct {
		RefreshToken string `json:"refresh_token"`
	}
	if err := json.Unmarshal(identity.post(t, "/v1/auth/magic-link/complete", "Accept", "*/*", fmt.Sprintf(`{"token":%q}`, link[1])), &session); err != nil {
		t.Fatal(err)
	}
	identity.post(t, "/v1/auth/magic-link/request", "Accept", "*/*", `{"email":"stranger@example.org"}`)
	select {
	case m := <-mails:
		t.Errorf("a stranger gets a mail:\n%s", m)
	case <-time.After(2 * time.Second):
	}

	asWebsite := func(path, body string) int {
		return identity.call(t, "POST", path, "Authorization", "Bearer "+identity.value["IOGRID_SERVICE_TOKEN"], body)
	}
	const ann, person = `{"email":"ann@example.org"}`, `{"kind":"magic_link","email_verified":true,"email":"ann@example.org"}`
	refresh := func() int {
		return identity.call(t, "POST", "/v1/auth/refresh", "", "", fmt.Sprintf(`{"refresh_token":%q}`, session.RefreshToken))
	}
	if got := []int{asWebsite("/internal/v1/invited", ann), asWebsite("/internal/v1/users/sign-in", person)}; got[0] != 204 || got[1] != 200 {
		t.Errorf("the website asks about her: %v, want 204 and 200", got)
	}
	invited("true", "invited remove ann@example.org", 0, "ann@example.org is not invited any more\n", "")
	if got := []int{asWebsite("/internal/v1/invited", ann), asWebsite("/internal/v1/users/sign-in", person), refresh()}; got[0] != 403 || got[1] != 403 || got[2] != 401 {
		t.Errorf("off the list: %v, want 403, 403 and 401", got)
	}
	identity.stop(t)
	identity.silent(t)
}
