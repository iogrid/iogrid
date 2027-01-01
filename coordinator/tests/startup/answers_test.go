//go:build integration

package startup

import (
	"bytes"
	"cmp"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/google/uuid"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/dynamicpb"

	_ "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/antiabuse/v1"
	_ "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/billing/v1"
	_ "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/identity/v1"
	"github.com/iogrid/iogrid/coordinator/shared/freeport"
	"github.com/iogrid/iogrid/coordinator/shared/providerauth"
)

// door is the only way to a server, and can be shut: what is open breaks, and nobody gets in.
type door struct {
	addr, to string
	mu       sync.Mutex
	listener net.Listener
	conns    []net.Conn
}

func newDoor(t *testing.T, to string) *door {
	t.Helper()
	d := &door{addr: freeport.Addr(t), to: to}
	d.open(t)
	t.Cleanup(d.shut)
	return d
}

func (d *door) open(t *testing.T) {
	t.Helper()
	l, err := net.Listen("tcp", d.addr)
	if err != nil {
		t.Fatal(err)
	}
	d.mu.Lock()
	d.listener = l
	d.mu.Unlock()
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			far, err := net.Dial("tcp", d.to)
			if err != nil {
				_ = c.Close()
				continue
			}
			d.mu.Lock()
			if d.listener != l { // shut in the meantime
				_, _ = c.Close(), far.Close()
			}
			d.conns = append(d.conns, c, far)
			d.mu.Unlock()
			for _, way := range [][2]net.Conn{{c, far}, {far, c}} {
				go func() {
					_, _ = io.Copy(way[0], way[1])
					_, _ = way[0].Close(), way[1].Close()
				}()
			}
		}
	}()
}

func (d *door) shut() {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.listener != nil {
		_ = d.listener.Close()
	}
	for _, c := range d.conns {
		_ = c.Close()
	}
	d.listener, d.conns = nil, nil
}

// all are the services as an installation has them: they know each other, and each has doors
// of its own to what it needs.
type all struct {
	w     *world
	runs  map[string]*run
	doors map[string]map[string]*door // kind, service
	names map[string]string           // what stands for a part of a route or a body
	token string                      // of the provider
	inner map[string]string           // what no answer may say, and what it is
}

const (
	somebody = "11111111-1111-4111-8111-111111111111" // the id of everything that is there
	other    = "22222222-2222-4222-8222-222222222222"
)

// Each test that starts them has a name of its own, for its databases.
func startAll(t *testing.T, w *world, as string, before ...func(*all)) *all {
	a := &all{w: w, runs: map[string]*run{}, doors: map[string]map[string]*door{"database": {}, "Valkey": {}, "NATS": {}},
		// Of nobody in particular: the words of the drivers, of the system and of Go.
		inner: map[string]string{}}
	for _, word := range []string{"sqlstate", "dial ", "connection re", "no such host", "failed to connect", "fatal", "relation ",
		"127.0.0.1", "localhost", "::1", ".invalid", ".svc", "pgx", "pool", "postgres", "redis", "valkey", "nats", "smtp", "eof",
		"context ", "i/o timeout", "unavailable: ", "internal: ", "http://", ".go:", "rpc error"} {
		a.inner[word] = "a word of inside"
	}
	for _, s := range table(t) {
		if s.name == "proxy-gateway" {
			s.secrets = []string{"IOGRID_SERVICE_TOKEN"}
		}
		name := s.name
		s.name += "-" + as
		r := newRun(t, w, s)
		a.runs[name] = r
		way := func(kind, to string) string {
			d := newDoor(t, to)
			a.doors[kind][name] = d
			a.inner[d.addr[strings.LastIndexByte(d.addr, ':'):]] = "the port of the " + kind + " of " + name
			return d.addr
		}
		if s.database {
			_, port, _ := net.SplitHostPort(way("database", net.JoinHostPort(w.pg.host, w.pg.port)))
			writeFile(t, r.db.dir, "port", port)
			a.inner[r.db.role], a.inner[r.db.database] = "the user of the database of "+name, "the database of "+name
		}
		if s.valkey {
			r.env["REDIS_URL"] = withDatabase("redis://"+way("Valkey", w.valkey.admin.Options().Addr), r.number)
		}
		if s.nats {
			u, err := url.Parse(r.env["NATS_URL"])
			if err != nil {
				t.Fatal(err)
			}
			r.env["NATS_URL"] = "nats://" + way("NATS", u.Host)
		}
		a.inner[r.health[strings.LastIndexByte(r.health, ':'):]] = "the port of " + name
		if pods := r.env["DEMO_GATEWAY_PODS_ADDR"]; pods != "" {
			a.inner[pods[strings.LastIndexByte(pods, ':'):]] = "the port for the other pods of " + name
		}
		for what, mark := range r.marks {
			if what != "MOONPAY_API_KEY" { // it stands in the address of the shop, for the browser
				a.inner[mark] = what + " of " + name
			}
		}
	}

	at := func(name string) string { return "http://" + a.runs[name].health }
	token := a.runs["identity-svc"].env["IOGRID_SERVICE_TOKEN_FILE"]
	for name, r := range a.runs {
		if name != "vpn-gateway" {
			r.env["IOGRID_SERVICE_TOKEN_FILE"] = token
		}
		r.env["HTTPS_PROXY"] = "http://127.0.0.1:1" // nothing of the world outside answers
		for service, setting := range map[string]string{"identity-svc": "IDENTITY_SVC_URL", "providers-svc": "PROVIDERS_SVC_URL",
			"workloads-svc": "WORKLOADS_SVC_URL", "antiabuse-svc": "ANTIABUSE_SVC_URL", "billing-svc": "BILLING_SVC_URL",
			"vpn-svc": "VPN_SVC_URL", "vpn-gateway": "VPN_GATEWAY_URL", "telemetry-svc": "TELEMETRY_SVC_URL",
			"build-gateway": "BUILD_GATEWAY_URL"} {
			r.env[setting] = at(service)
		}
	}
	bff, build := a.runs["gateway-bff"].env, a.runs["build-gateway"].env
	maps.Copy(bff, map[string]string{"JWKS_URL": at("identity-svc") + "/v1/.well-known/jwks.json",
		"AUTHED_RATE_PER_SEC": "100000", "AUTHED_BURST": "100000", "ANONYMOUS_RATE_PER_SEC": "100000", "ANONYMOUS_BURST": "100000"})
	maps.Copy(a.runs["identity-svc"].env, map[string]string{"SMTP_HOST": "127.0.0.1", "SMTP_PORT": "1",
		"MAGIC_LINK_PER_EMAIL_PER_HOUR": "100000", "MAGIC_LINK_PER_IP_PER_HOUR": "100000",
		"GOOGLE_REDIRECT_URL": "https://iogrid.org/callback", "BASE_URL": "https://iogrid.org"})
	build["BUILD_GATEWAY_STATIC_WORKSPACE"] = somebody
	a.runs["demo-gateway"].env["DEMO_GATEWAY_TOKEN_FILE"] = build["DEMO_GATEWAY_TOKEN_FILE"]
	maps.Copy(a.runs["workloads-svc"].env, map[string]string{"BUILD_GATEWAY_INTERNAL_URL": at("build-gateway"),
		"BUILD_GATEWAY_DISPATCH_TOKEN_FILE": build["BUILD_GATEWAY_DISPATCH_TOKEN_FILE"]})

	for _, do := range before {
		do(a)
	}
	for name, r := range a.runs {
		r.start(t, name)
	}
	for _, r := range a.runs {
		r.ready(t)
	}

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	public, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	if a.token, err = providerauth.Token(somebody, key); err != nil {
		t.Fatal(err)
	}
	secret := make([]byte, 32)
	_, _ = rand.Read(secret)
	a.names = map[string]string{"{key}": base64.StdEncoding.EncodeToString(public), "{secret}": base64.RawURLEncoding.EncodeToString(secret),
		"{name}": "App.ipa", "{what}": "box", "{...}": "a/b", "{userID}": other, "{requestID}": somebody, "{providerName}": "moonpay",
		"{request}": other, "{machine}": other, "{workspace}": other, "{customer}": other, "{today}": time.Now().UTC().Format(time.DateOnly),
		"{link}": "0123456789abcdef0123456789abcdef", "{app}": "0123456789abcdef0123456789abcdef", "{visit}": "0123456789abcdef0123456789abcdef", "{number}": "7", "{address}": "7xKXtg2CW87d97TXJSDpbD5jBkheTqA83TZRuJosgAsU"}
	a.settle(t)
	var made struct{ PlaintextKey string }
	_, answer := a.ask(t, call{service: "billing-svc", method: "POST", path: "/iogrid.billing.v1.ApiKeyService/CreateApiKey",
		body: `{"workspaceId":{"value":"` + somebody + `"},"label":"l"}`})
	if err := json.NewDecoder(strings.NewReader(answer)).Decode(&made); err != nil || made.PlaintextKey == "" {
		t.Fatalf("no API key: %s", answer)
	}
	a.names["{apiKey}"] = made.PlaintextKey
	a.names["{invitation}"] = other
	return a
}

// settle makes what the calls speak of, also when one of them has taken it away.
func (a *all) settle(t *testing.T) {
	t.Helper()
	public, err := base64.StdEncoding.DecodeString(a.names["{key}"])
	if err != nil {
		t.Fatal(err)
	}
	identity, providers := a.runs["identity-svc"], a.runs["providers-svc"]
	for _, id := range []string{somebody, other} {
		identity.query(t, `INSERT INTO users (id, primary_email) VALUES ($1, $2) ON CONFLICT (id) DO UPDATE SET deleted_at = NULL`,
			id, id+"@example.org")
	}
	identity.query(t, `INSERT INTO workspaces (id, owner_user_id, name) VALUES ($1, $1, 'n') ON CONFLICT (id) DO UPDATE SET deleted_at = NULL`, somebody)
	identity.query(t, `INSERT INTO workspace_members (workspace_id, user_id, role) VALUES ($1, $1, 'OWNER') ON CONFLICT DO NOTHING`, somebody)
	providers.query(t, `INSERT INTO providers (id, owner_user_id, display_name, public_key) VALUES ($1, $1, 'Mac', $2)
		ON CONFLICT (id) DO UPDATE SET public_key = EXCLUDED.public_key`, somebody, public)
}

// call is a line of testdata/published.txt, or a method of Connect.
type call struct{ service, method, path, answer, body string }

func (c call) String() string { return c.service + " " + c.method + " " + c.path }

func published(t *testing.T) (calls []call) {
	t.Helper()
	text, err := os.ReadFile("testdata/published.txt")
	if err != nil {
		t.Fatal(err)
	}
	for line := range strings.Lines(string(text)) {
		line = strings.TrimSpace(line)
		if line == "" || line[0] == '#' {
			continue
		}
		part := append(strings.SplitN(line, " ", 5), "")
		if len(part) < 5 {
			t.Fatalf("published.txt: %q", line)
		}
		calls = append(calls, call{part[0], part[1], part[2], part[3], part[4]})
	}
	return calls
}

// methods returns a call of every method of every Connect service, with something in every
// field, so that it gets as far as it can.
func methods() (calls []call) {
	services := map[string]string{"antiabuse": "antiabuse-svc", "billing": "billing-svc", "identity": "identity-svc",
		"providers": "providers-svc", "workloads": "workloads-svc"}
	protoregistry.GlobalFiles.RangeFiles(func(f protoreflect.FileDescriptor) bool {
		part := strings.Split(string(f.Package()), ".")
		if part[0] != "iogrid" {
			return true
		}
		for i := range f.Services().Len() {
			for k := range f.Services().Get(i).Methods().Len() {
				m := f.Services().Get(i).Methods().Get(k)
				msg := dynamicpb.NewMessage(m.Input())
				fill(msg, 0)
				body, err := protojson.Marshal(msg)
				if err != nil {
					panic(err)
				}
				answer := "connect"
				if m.IsStreamingClient() || m.IsStreamingServer() {
					answer = "connect stream"
				}
				calls = append(calls, call{services[part[1]], "POST", fmt.Sprintf("/%s/%s", f.Services().Get(i).FullName(), m.Name()), answer, string(body)})
			}
		}
		return true
	})
	return calls
}

func fill(m protoreflect.Message, depth int) {
	for i := range m.Descriptor().Fields().Len() {
		f := m.Descriptor().Fields().Get(i)
		if o := f.ContainingOneof(); f.IsList() || f.IsMap() || o != nil && !o.IsSynthetic() && f != o.Fields().Get(0) {
			continue
		}
		name := string(f.Name())
		switch f.Kind() {
		case protoreflect.MessageKind:
			if depth < 4 && !strings.HasPrefix(string(f.Message().FullName()), "google.protobuf.") {
				fill(m.Mutable(f).Message(), depth+1)
			}
		case protoreflect.StringKind:
			text := "x"
			switch {
			case strings.HasSuffix(name, "id"), name == "value":
				text = somebody
			case strings.Contains(name, "email"):
				text = "ada@example.org"
			case strings.HasSuffix(name, "url"):
				text = "https://iogrid.org/"
			case strings.Contains(name, "wallet"):
				text = "7xKXtg2CW87d97TXJSDpbD5jBkheTqA83TZRuJosgAsU"
			}
			m.Set(f, protoreflect.ValueOfString(text))
		case protoreflect.EnumKind:
			m.Set(f, protoreflect.ValueOfEnum(f.Enum().Values().Get(min(1, f.Enum().Values().Len()-1)).Number()))
		case protoreflect.BytesKind:
			m.Set(f, protoreflect.ValueOfBytes([]byte("x")))
		case protoreflect.BoolKind:
			m.Set(f, protoreflect.ValueOfBool(true))
		case protoreflect.Int32Kind:
			m.Set(f, protoreflect.ValueOfInt32(1))
		case protoreflect.Int64Kind:
			m.Set(f, protoreflect.ValueOfInt64(1))
		case protoreflect.Uint32Kind:
			m.Set(f, protoreflect.ValueOfUint32(1))
		case protoreflect.Uint64Kind:
			m.Set(f, protoreflect.ValueOfUint64(1))
		}
	}
}

// caller has streams in both directions for the methods of Connect that have them.
var caller = func() *http.Client {
	var h2c http.Protocols
	h2c.SetUnencryptedHTTP2(true)
	return &http.Client{Transport: &http.Transport{Protocols: &h2c}}
}()

// ask makes a call as the one it is there for: gateway-bff's with the login of an admin, those
// of Connect as a service of ours, a daemon's as the provider, a customer's with an API key.
func (a *all) ask(t *testing.T, c call) (status int, answer string) {
	t.Helper()
	id := somebody
	if strings.Contains(c.path, "/builds/") || strings.Contains(c.path, "/holds/") || strings.Contains(c.path, "/demos/") {
		id = a.names["{link}"]
	} else if strings.Contains(c.path, "/alarms/") || strings.Contains(c.path, "/credit/money/") || strings.Contains(c.path, "/credit/receipts/") {
		id = "1"
	}
	put := func(text string) string {
		text = strings.ReplaceAll(text, "{id}", id)
		for name, value := range a.names {
			text = strings.ReplaceAll(text, name, value)
		}
		return text
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	body, kind := []byte(put(c.body)), "application/json"
	daemon := strings.HasSuffix(c.path, "/StreamHeartbeats") || strings.HasSuffix(c.path, "/Dispatch")
	stream := daemon || c.answer == "connect stream"
	if stream {
		ctx, cancel = context.WithTimeout(ctx, 3*time.Second) // what goes on is read so long
		defer cancel()
		body, kind = append(binary.BigEndian.AppendUint32([]byte{0}, uint32(len(body))), body...), "application/connect+json"
	}
	r := a.runs[c.service]
	req, err := http.NewRequestWithContext(ctx, c.method, "http://"+r.health+put(c.path), bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", kind)
	req.Header.Set("X-Forwarded-For", "93.184.215.14") // a public one: providers-svc tells another without its database
	bearer := a.runs["identity-svc"].value["IOGRID_SERVICE_TOKEN"]
	switch provider := strings.Contains(c.path, "/providers/") || strings.HasSuffix(c.path, "/bind-provider"); {
	case strings.HasPrefix(c.answer, "connect") && !daemon:
	case c.service == "gateway-bff":
		req.Header.Set("X-Iogrid-User-Id", somebody)
		req.Header.Set("X-Iogrid-User-Roles", "admin")
		req.Header.Set("X-Iogrid-User-Email", "ada@example.org")
		req.Header.Set("X-Iogrid-Signed-In-At", time.Now().UTC().Format(time.RFC3339))
	case strings.HasPrefix(c.path, "/v1/installs"), c.method == http.MethodPost && strings.HasPrefix(c.path, "/v1/demos"):
		bearer = a.names["{secret}"]
	case c.service == "build-gateway":
		bearer = r.value["BUILD_GATEWAY_STATIC_API_KEY"]
	case c.service == "vpn-svc" && !provider:
		bearer = a.names["{apiKey}"]
	default:
		bearer = a.token
	}
	req.Header.Set("Authorization", "Bearer "+bearer)
	if c.answer == "101" {
		return socket(ctx, t, c, req.URL.String(), put(c.body))
	}
	if c.service == "demo-gateway" { // it looks at this before anything else
		req.Header.Set("Sec-WebSocket-Protocol", demoProtocol)
	}
	resp, err := caller.Do(req)
	if err != nil {
		t.Errorf("%s: %v", c, err)
		return 0, ""
	}
	defer func() { _ = resp.Body.Close() }()
	text, err := io.ReadAll(resp.Body)
	if err != nil && ctx.Err() == nil {
		t.Errorf("%s: %v", c, err)
	}
	return resp.StatusCode, string(text) + headers(resp)
}

// headers is what an answer says beside its body.
func headers(resp *http.Response) (text string) {
	for name, values := range resp.Header {
		text += "\n" + name + ": " + strings.Join(values, ",")
	}
	return text
}

const demoProtocol = "iogrid-demo.v1" // docs/contracts/demo-v1

// socket opens a WebSocket, says first and returns all that it hears until the other side
// closes it, the reason with it.
func socket(ctx context.Context, t *testing.T, c call, address, first string) (status int, answer string) {
	t.Helper()
	conn, resp, err := websocket.Dial(ctx, address, &websocket.DialOptions{Subprotocols: []string{demoProtocol}})
	if err != nil {
		t.Errorf("%s: %v", c, err)
		return 0, ""
	}
	defer func() { _ = conn.CloseNow() }()
	answer = headers(resp)
	err = conn.Write(ctx, websocket.MessageText, []byte(first))
	for err == nil {
		var text []byte
		_, text, err = conn.Read(ctx)
		answer += "\n" + string(text)
	}
	var closed websocket.CloseError
	if !errors.As(err, &closed) {
		t.Errorf("%s: nobody closed it: %v", c, err)
	}
	return resp.StatusCode, fmt.Sprintf("%s\nclosed with %d %s", answer, closed.Code, closed.Reason)
}

// connectThrough asks the proxy for a connection and returns its whole answer. It remembers a
// key for a minute, so that it asks billing-svc only for one that it has not seen.
func (a *all) connectThrough(t *testing.T, key string) (status int, answer string) {
	t.Helper()
	if key == "" {
		key = uuid.NewString()
	} else {
		key = a.names[key]
	}
	c, err := net.DialTimeout("tcp", a.runs["proxy-gateway"].env["LISTEN_ADDR"], 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close() }()
	_ = c.SetDeadline(time.Now().Add(20 * time.Second))
	_, _ = fmt.Fprintf(c, "CONNECT example.com:443 HTTP/1.1\r\nHost: example.com:443\r\nProxy-Authorization: Basic %s\r\n\r\n",
		base64.StdEncoding.EncodeToString([]byte("user:"+key)))
	text, _ := io.ReadAll(c)
	_, _ = fmt.Sscanf(string(text), "HTTP/1.1 %d", &status)
	return status, string(text)
}

// has reports whether text has the word, but for a place where it stands by chance.
func has(text, word string) bool {
	for at := 0; ; at++ {
		i := strings.Index(text[at:], word)
		if i < 0 {
			return false
		}
		if at += i; !byChance(text, at, at+len(word)) {
			return true
		}
	}
}

// byChance knows two such places. A port has no more digits behind it: ":34693" is not in a time
// with "nanos":346931000. And a few letters are in a long random text now and then: "pgx" was in
// the signature of an address of the shop.
func byChance(text string, from, to int) bool {
	if text[from] == ':' {
		return to < len(text) && text[to] >= '0' && text[to] <= '9'
	}
	if word := text[from:to]; len(word) > 5 || strings.Trim(word, "abcdefghijklmnopqrstuvwxyz") != "" {
		return false
	}
	random := func(r rune) bool {
		return r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || strings.ContainsRune("+/%_-", r)
	}
	for from > 0 && random(rune(text[from-1])) {
		from--
	}
	for to < len(text) && random(rune(text[to])) {
		to++
	}
	return to-from >= 24 && strings.ContainsAny(text[from:to], "0123456789")
}

func TestHas(t *testing.T) {
	for text, want := range map[string]bool{`"nanos":346931000`: false, ":3469": false, "10.0.0.1:34693": true,
		"db:34693: refused": true, `"nanos":346931000, db:34693`: true} {
		if has(text, ":34693") != want {
			t.Errorf("%s: %v", text, !want)
		}
	}
	for text, want := range map[string]bool{"&signature=k1vapgx9qz%2bm3w8r0t5y7u2i4o6%3d": false, "pgx: no rows": true,
		"pgxpool: closed": true, "k1vapgx9qz%2bm3w8r0t5y7u2i4o6%3d, pgx: no rows": true, `"pgx"`: true} {
		if has(text, "pgx") != want {
			t.Errorf("%s: %v", text, !want)
		}
	}
}

// numbered finds the sentence of a fault and its number.
var numbered = regexp.MustCompile(`this did not work just now, and it is not your fault: [a-z -]+ \(fault ([0-9a-f]{8})\)`)

// Whatever is away or broken inside: an answer to a caller outside says only that it did not
// work, with a number, and the log of the service says the rest with the same number.
func TestNoAnswerSaysWhatIsInside(t *testing.T) {
	t.Parallel()
	a := startAll(t, newWorld(t), "answers")
	routes, connects := published(t), methods()
	numbers := map[string]string{}

	// look asks all these routes at the same time, and last those that take something away.
	look := func(state string, calls []call, judge func(c call, status int, answer string) (want string)) {
		t.Helper()
		slices.SortStableFunc(calls, func(x, y call) int { return cmp.Compare(btoi(x.method == "DELETE"), btoi(y.method == "DELETE")) })
		var mu sync.Mutex
		var wg sync.WaitGroup
		turn := make(chan struct{}, 16)
		faults, last := 0, false
		for _, c := range calls {
			if del := c.method == "DELETE"; del != last {
				wg.Wait()
				last = del
			}
			turn <- struct{}{}
			wg.Go(func() {
				defer func() { <-turn }()
				var status int
				var answer string
				if c.service == "proxy-gateway" {
					status, answer = a.connectThrough(t, c.body)
				} else {
					status, answer = a.ask(t, c)
				}
				mu.Lock()
				defer mu.Unlock()
				for _, found := range numbered.FindAllStringSubmatch(answer, -1) {
					numbers[found[1]] = state + ", " + c.String()
					faults++
				}
				if strings.Contains(answer, `"account_deleted"`) { // then this test sees only the gate
					t.Errorf("%s: %s: the account of everybody here is gone", state, c)
				}
				low := strings.ToLower(numbered.ReplaceAllString(answer, ""))
				for word, what := range a.inner {
					if has(low, strings.ToLower(word)) {
						t.Errorf("%s: %s: the answer has %s (%q):\n%s", state, c, what, word, answer)
					}
				}
				if want := judge(c, status, answer); want != "" {
					why := ""
					if found := numbered.FindStringSubmatch(answer); found != nil {
						time.Sleep(300 * time.Millisecond) // the log comes through a pipe
						for line := range strings.Lines(everyLog(a)) {
							if strings.Contains(line, found[1]) {
								why += line
							}
						}
					}
					t.Errorf("%s: %s: %d, want %s:\n%s\n%s", state, c, status, want, answer, why)
				}
			})
		}
		wg.Wait()
		t.Logf("%s: %d calls, %d faults", state, len(calls), faults)
	}
	// Whoever gives no sentence of its own has to give the one with the number.
	decent := func(c call, status int, answer string) string {
		if (status == 500 || status == 502 || status == 504) && !numbered.MatchString(answer) && c.service != "proxy-gateway" {
			return "the sentence with a number"
		}
		return ""
	}
	everything := slices.Concat(routes, connects, []call{{"proxy-gateway", "CONNECT", "a new key", "503", ""},
		{"proxy-gateway", "CONNECT", "a known key", "502|503", "{apiKey}"}})
	mend := func(doors map[string]*door) {
		for _, d := range doors {
			d.open(t)
		}
		for _, r := range a.runs {
			r.ready(t)
		}
		a.settle(t)
	}

	look("nothing is away", slices.Clone(everything), decent)
	a.settle(t)
	for _, kind := range []string{"Valkey", "NATS"} {
		for _, d := range a.doors[kind] {
			d.shut()
		}
		look("every "+kind+" is away", slices.Clone(everything), decent)
		mend(a.doors[kind])
	}
	for name, d := range a.doors["database"] {
		d.shut()
		look("the database of "+name+" is away", slices.Clone(everything), decent)
		mend(map[string]*door{name: d})
	}

	asListed := func(c call, status int, answer string) string {
		if strings.HasPrefix(c.answer, "connect") {
			return decent(c, status, answer)
		}
		got := fmt.Sprint(status)
		if numbered.MatchString(answer) {
			got = map[int]string{503: "fault", 200: "stream"}[status]
		}
		if !slices.Contains(strings.Split(c.answer, "|"), got) {
			return c.answer
		}
		return ""
	}
	for _, d := range a.doors["database"] {
		d.shut()
	}
	look("every database is away", slices.Clone(everything), asListed)
	mend(a.doors["database"])

	switchDemos := func(to string) {
		r := a.runs["build-gateway"]
		r.stop(t)
		r.env["BUILD_GATEWAY_DEMOS"] = to
		r.start(t, "build-gateway")
		r.ready(t)
	}
	switchDemos("off")
	demos := slices.DeleteFunc(slices.Clone(routes), func(c call) bool { return !strings.Contains(c.path, "/demo") })
	look("demos are switched off", slices.Clone(demos), decent)
	a.doors["database"]["build-gateway"].shut()
	look("demos are switched off, and the database is away", demos, decent)
	mend(map[string]*door{"build-gateway": a.doors["database"]["build-gateway"]})
	switchDemos("on")

	for _, name := range slices.Sorted(maps.Keys(a.doors["database"])) {
		// The services go on asking: whoever loses a deadlock with one of them tries again.
		a.runs[name].query(t, `DO $$ BEGIN
			FOR i IN 1..20 LOOP
				BEGIN DROP SCHEMA public CASCADE; RETURN; EXCEPTION WHEN deadlock_detected THEN NULL; END;
			END LOOP;
			RAISE EXCEPTION $m$the schema cannot be dropped$m$;
		END $$`)
	}
	look("every database is empty", slices.Clone(everything), decent)

	asks := func(name string) bool { return name == "gateway-bff" || name == "demo-gateway" } // only the others
	for name, r := range a.runs {
		if !asks(name) {
			_ = r.cmd.Process.Kill()
			<-r.exited
		}
	}
	look("the other services are away", slices.DeleteFunc(slices.Clone(routes), func(c call) bool { return !asks(c.service) }),
		func(c call, status int, answer string) string {
			c.answer += "|fault" // what another service would know without its database
			return asListed(c, status, answer)
		})

	// An answer can be here before the line of its fault has come through the pipe of the service.
	lines, faults := map[string]string{}, regexp.MustCompile(`.*"fault":"([0-9a-f]{8})".*`)
	for until := time.Now().Add(20 * time.Second); ; time.Sleep(100 * time.Millisecond) {
		for _, found := range faults.FindAllStringSubmatch(everyLog(a), -1) {
			lines[found[1]] = found[0]
		}
		missing := 0
		for number := range numbers {
			missing += btoi(lines[number] == "")
		}
		if missing == 0 || time.Now().After(until) {
			break
		}
	}
	for _, r := range a.runs {
		r.silent(t)
	}
	for number, of := range numbers {
		var line struct{ Route, Error string }
		if err := json.Unmarshal([]byte(lines[number]), &line); err != nil || line.Error == "" || line.Route == "" {
			t.Errorf("the fault %s (%s) stands in no log with its route and its error: %q", number, of, lines[number])
		}
	}
}

func btoi(b bool) int {
	if b {
		return 1
	}
	return 0
}

// everyLog is what all services have written so far: a fault of one passes through another.
func everyLog(a *all) string {
	var text strings.Builder
	for _, r := range a.runs {
		text.WriteString(r.out.String())
	}
	return text.String()
}
