//go:build integration

package startup

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	connectrpc "connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/nats-io/nats-server/v2/server"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
	"github.com/redis/go-redis/v9"

	antiabusev1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/antiabuse/v1"
	"github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/antiabuse/v1/antiabusev1connect"
	commonv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/common/v1"
	workloadsv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/workloads/v1"
	"github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/workloads/v1/workloadsv1connect"
	"github.com/iogrid/iogrid/coordinator/shared/freeport"
	"github.com/iogrid/iogrid/coordinator/shared/natsconn"
)

// openNATS starts a server without logins at an address that the services
// already have.
func openNATS(t *testing.T, addr string) *broker {
	t.Helper()
	_, port, err := net.SplitHostPort(addr)
	if err != nil {
		t.Fatal(err)
	}
	b, opts := &broker{}, &server.Options{}
	if _, err := fmt.Sscan(port, &opts.Port); err != nil {
		t.Fatal(err)
	}
	b.start(t, opts)
	return b
}

func admin(t *testing.T, addr string) jetstream.JetStream {
	t.Helper()
	nc, err := nats.Connect("nats://" + addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(nc.Close)
	js, err := jetstream.New(nc)
	if err != nil {
		t.Fatal(err)
	}
	return js
}

func open(t *testing.T, addr string, streams ...natsconn.Stream) *natsconn.Client {
	t.Helper()
	c, err := natsconn.Open("nats://"+addr, "test", slog.Default(), streams...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	return c
}

func streamConfig(t *testing.T, js jetstream.JetStream, name string) (cfg jetstream.StreamConfig) {
	t.Helper()
	eventually(t, "the stream "+name, func() bool {
		s, err := js.Stream(context.Background(), name)
		if err == nil {
			cfg = s.CachedInfo().Config
		}
		return err == nil
	})
	return cfg
}

// NATS is away at the start, comes, goes, and comes back with an empty disk.
func TestNATSComesAndGoes(t *testing.T) {
	t.Parallel()
	addr := freeport.Addr(t)
	c := open(t, addr, natsconn.Billing)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	got := make(chan string, 10)
	go c.Consume(ctx, natsconn.Consumer{Name: "test", Stream: natsconn.Billing, Subject: "BILLING.metering.>", Pause: time.Second},
		func(_ context.Context, m jetstream.Msg) error {
			got <- string(m.Data())
			return nil
		})
	for _, round := range []string{"first", "second"} {
		start := time.Now()
		if err := c.Publish(ctx, "BILLING.metering.test", []byte("lost")); err == nil {
			t.Fatal("Publish says that the message is stored while NATS is away")
		}
		if d := time.Since(start); d > time.Second {
			t.Errorf("Publish took %s to notice that NATS is away", d)
		}
		b := openNATS(t, addr)
		eventually(t, "a message to be stored", func() bool {
			return c.Publish(ctx, "BILLING.metering.test", []byte(round)) == nil
		})
		select {
		case m := <-got:
			if m != round {
				t.Errorf("got %q, want %q", m, round)
			}
		case <-time.After(30 * time.Second):
			t.Fatalf("the %s message was not consumed", round)
		}
		b.srv.Shutdown()
		b.srv.WaitForShutdown()
		eventually(t, "Publish to notice that NATS is away", func() bool {
			return c.Publish(ctx, "BILLING.metering.test", []byte("lost")) != nil
		})
	}
	if err := c.Publish(ctx, "iogrid.audit.proxy.x", nil); err == nil || !strings.Contains(err.Error(), "no stream of this service") {
		t.Errorf("a subject outside its streams: %v", err)
	}
}

func TestStreamsAreOnlyEverExtended(t *testing.T) {
	t.Parallel()
	addr := freeport.Addr(t)
	openNATS(t, addr)
	js, ctx := admin(t, addr), context.Background()

	// Streams as releases before this one left them, and as an operator set them.
	for _, cfg := range []jetstream.StreamConfig{
		{Name: "BILLING", Subjects: []string{"iogrid.billing.>"}, MaxAge: 7 * 24 * time.Hour, MaxBytes: 1 << 20},
		{Name: "AUDIT", Subjects: []string{"iogrid.audit.proxy.>"}, MaxAge: 7 * 24 * time.Hour, MaxBytes: 1 << 20},
	} {
		if _, err := js.CreateStream(ctx, cfg); err != nil {
			t.Fatal(err)
		}
	}
	c := open(t, addr, natsconn.Audit, natsconn.Billing)
	for subject, stream := range map[string]string{
		"BILLING.metering.x": "BILLING", "iogrid.audit.antiabuse.x": "AUDIT", "iogrid.audit.proxy.x": "AUDIT",
	} {
		eventually(t, subject+" to be stored", func() bool { return c.Publish(ctx, subject, nil) == nil })
		if cfg := streamConfig(t, js, stream); cfg.MaxAge != 7*24*time.Hour || cfg.MaxBytes != 1<<20 {
			t.Errorf("%s: the settings of the operator are gone: %v, %d bytes", stream, cfg.MaxAge, cfg.MaxBytes)
		}
	}
	if got := streamConfig(t, js, "BILLING").Subjects; !slices.Contains(got, "iogrid.billing.>") {
		t.Errorf("the subjects that were there are gone: %q", got)
	}

	// proxy-gateway of the release before replaced the subjects at its start.
	if _, err := js.UpdateStream(ctx, jetstream.StreamConfig{
		Name: "BILLING", Subjects: []string{"iogrid.billing.>"}, MaxAge: 7 * 24 * time.Hour,
	}); err != nil {
		t.Fatal(err)
	}
	if err := c.Publish(ctx, "BILLING.metering.x", nil); err != nil {
		t.Errorf("after an old service took the subject away: %v", err)
	}

	// Only the service with the setting for the retention changes it.
	open(t, addr, natsconn.Audit.KeptFor(30*24*time.Hour))
	eventually(t, "the retention of the setting", func() bool {
		return streamConfig(t, js, "AUDIT").MaxAge == 30*24*time.Hour
	})
	if got := streamConfig(t, js, "AUDIT").Subjects; len(got) != 3 {
		t.Errorf("AUDIT takes %q, not each of its three subjects once", got)
	}
}

// peers is workloads-svc and antiabuse-svc for one proxy-gateway: every
// connection goes to the same provider, which sends back what it gets.
type peers struct {
	workloadsv1connect.UnimplementedWorkloadSubmissionServiceHandler
	antiabusev1connect.UnimplementedAbuseFilterServiceHandler
	provider, endpoint string
	workload           atomic.Value // the id of the next connection, a string
	block              atomic.Bool
}

func (p *peers) SubmitWorkload(context.Context, *connectrpc.Request[workloadsv1.SubmitWorkloadRequest]) (*connectrpc.Response[workloadsv1.SubmitWorkloadResponse], error) {
	return connectrpc.NewResponse(&workloadsv1.SubmitWorkloadResponse{Workload: &workloadsv1.Workload{
		Id:     &commonv1.UUID{Value: p.workload.Load().(string)},
		Labels: map[string]string{"dispatched_provider_id": p.provider, "dispatched_provider_endpoint": p.endpoint},
	}}), nil
}

func (p *peers) CheckUrl(context.Context, *connectrpc.Request[antiabusev1.CheckUrlRequest]) (*connectrpc.Response[antiabusev1.CheckUrlResponse], error) {
	v := &antiabusev1.FilterVerdict{Decision: antiabusev1.FilterDecision_FILTER_DECISION_ALLOW}
	if p.block.Load() {
		v = &antiabusev1.FilterVerdict{Decision: antiabusev1.FilterDecision_FILTER_DECISION_BLOCK, Reason: "phishing"}
	}
	return connectrpc.NewResponse(&antiabusev1.CheckUrlResponse{Verdict: v}), nil
}

// listen gives every connection to addr to handle, and returns the address.
func listen(t *testing.T, addr string, handle func(net.Conn)) string {
	t.Helper()
	l, err := net.Listen("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				handle(c)
			}()
		}
	}()
	return l.Addr().String()
}

func startPeers(t *testing.T) (p *peers, address string) {
	t.Helper()
	p = &peers{provider: uuid.NewString()}
	p.workload.Store(uuid.NewString())
	p.endpoint = listen(t, "127.0.0.1:0", func(c net.Conn) { _, _ = io.Copy(c, c) })
	mux := http.NewServeMux()
	mux.Handle(workloadsv1connect.NewWorkloadSubmissionServiceHandler(p))
	mux.Handle(antiabusev1connect.NewAbuseFilterServiceHandler(p))
	// And providers-svc for build-gateway: whose Mac it is. The charge of a build waits for that name, and its usage for the charge.
	mux.HandleFunc("GET /internal/v1/providers/{id}/build-trust", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprintf(w, `{"trusted":true,"owner_user_id":%q}`, p.provider)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return p, srv.URL
}

// throughProxy sends n bytes to the provider and back, and returns the status
// that the proxy answered.
func throughProxy(t *testing.T, r *run, key string, n int) string {
	t.Helper()
	c, status := openTunnel(t, r, key, n)
	_ = c.Close()
	return status
}

// openTunnel does the same and leaves the connection open.
func openTunnel(t *testing.T, r *run, key string, n int) (net.Conn, string) {
	t.Helper()
	c, err := net.DialTimeout("tcp", r.env["LISTEN_ADDR"], 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	_ = c.SetDeadline(time.Now().Add(20 * time.Second))
	login := base64.StdEncoding.EncodeToString([]byte("user:" + key))
	fmt.Fprintf(c, "CONNECT example.com:443 HTTP/1.1\r\nHost: example.com:443\r\nProxy-Authorization: Basic %s\r\n\r\n", login)
	answer := make([]byte, 0, 512)
	for one := make([]byte, 1); !strings.HasSuffix(string(answer), "\r\n\r\n"); answer = append(answer, one[0]) {
		if _, err := io.ReadFull(c, one); err != nil {
			t.Fatalf("the proxy answered %q, then: %v", answer, err)
		}
	}
	_, rest, _ := strings.Cut(string(answer), " ")
	status, _, _ := strings.Cut(rest, " ")
	if status == "200" {
		go func() { _, _ = c.Write(make([]byte, n)) }()
		if _, err := io.CopyN(io.Discard, c, int64(n)); err != nil {
			t.Fatalf("through the proxy: %v", err)
		}
	}
	return c, status
}

// findProxy returns a proxy-gateway that takes connections of this workspace with
// the key "key" and asks the peers at address where they go.
func findProxy(t *testing.T, w *world, suffix, addr, address, workspace string) *run {
	t.Helper()
	r := find(t, w, "proxy-gateway", suffix, addr)
	r.env["WORKLOADS_SVC_URL"], r.env["DEV_API_KEYS"] = address, "key="+workspace
	delete(r.env, "DEV_API_KEYS_FILE")
	return r
}

// withValkey gives a service the database with this number at addr, which may be
// away, and returns a client for it.
func (r *run) withValkey(t *testing.T, addr string, db int) *redis.Client {
	t.Helper()
	r.env["REDIS_URL"], r.env["REDIS_PASSWORD_FILE"] = withDatabase("redis://"+addr, db), r.w.valkey.passwordFile
	opts := *r.w.valkey.admin.Options()
	opts.DB = db
	c := redis.NewClient(&opts)
	t.Cleanup(func() { _ = c.Close() })
	return c
}

// find returns a service of the table without Valkey and with NATS at addr. The name of
// its database has the suffix, which says in the log of Postgres what test it is.
func find(t *testing.T, w *world, name, suffix, addr string) *run {
	t.Helper()
	s := entry(t, name)
	s.name, s.nats, s.valkey = name+"-"+suffix, false, false
	r := newRun(t, w, s)
	r.env["NATS_URL"] = "nats://" + addr
	return r
}

// withLedger starts a billing-svc that keeps the credit of a workspace, and has build-gateway
// ask it. It takes part in nothing else: it does not know the NATS server of build-gateway.
func (r *run) withLedger(t *testing.T, suffix, workspace string) {
	t.Helper()
	const secret = "IOGRID_SERVICE_TOKEN"
	ledger := find(t, r.w, "billing-svc", "ledger-"+suffix, freeport.Addr(t))
	ledger.start(t, "billing-svc")
	ledger.ready(t)
	ledger.post(t, "/v1/credit/grants", "Authorization", "Bearer "+ledger.value[secret], fmt.Sprintf(
		`{"id":%q,"workspace_id":%q,"amount":"100000000000","by":"startup-test","reason":"100 GRID to build with"}`,
		uuid.NewString(), workspace))
	r.env["BILLING_SVC_URL"] = "http://" + ledger.health
	r.env[secret+"_FILE"], r.value[secret], r.marks[secret] = ledger.env[secret+"_FILE"], ledger.value[secret], ledger.marks[secret]
}

// query asks the database of a service.
func (r *run) query(t *testing.T, sql string, args ...any) [][]any {
	t.Helper()
	ctx := context.Background()
	cfg := r.w.pg.admin.Config().Copy()
	cfg.Database = r.db.database
	conn, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close(ctx) }() // not at the end of the test: eventually asks again and again
	rows, err := conn.Query(ctx, sql, args...)
	if err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
	all, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) ([]any, error) { return row.Values() })
	if err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
	return all
}

// startOrders has each of the names in each place, and each pair in both orders.
func startOrders(names []string) (orders [][]string) {
	for range 2 {
		for i := range names {
			orders = append(orders, slices.Concat(names[i:], names[:i]))
		}
		names = slices.Clone(names)
		slices.Reverse(names)
	}
	return orders
}

// Usage is there before, between and after the start of each program, NATS
// included. Every piece of it must become one row of billing-svc.
func TestUsageReachesBillingInEveryStartOrder(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	for i, order := range startOrders([]string{"nats", "billing-svc", "vpn-svc", "build-gateway", "proxy-gateway"}) {
		t.Run(strings.Join(order, " "), func(t *testing.T) {
			t.Parallel()
			usageReachesBilling(t, w, i, order)
		})
	}
}

func usageReachesBilling(t *testing.T, w *world, n int, order []string) {
	const relayed, tunneled = 300_000, 5 << 30
	addr, suffix := freeport.Addr(t), fmt.Sprint(n)
	billing, vpn := find(t, w, "billing-svc", suffix, addr), find(t, w, "vpn-svc", suffix, addr)
	workspace, session, vpnProvider, buildProvider := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	p, address := startPeers(t)
	build, proxy := find(t, w, "build-gateway", suffix, addr), findProxy(t, w, suffix, addr, address, workspace)
	build.env["BUILD_GATEWAY_STATIC_WORKSPACE"], build.env["BUILD_GATEWAY_REAP_INTERVAL"] = workspace, "1s"
	build.env["BUILD_GATEWAY_ANDROID"], build.env["PROVIDERS_SVC_URL"] = "on", address
	build.withLedger(t, suffix, workspace)
	if n%2 == 0 { // without Valkey it has to work too
		proxy.withValkey(t, w.valkey.admin.Options().Addr, w.valkey.number(t))
	}

	// A session that ended while vpn-svc was down. The first start makes the table.
	vpn.start(t, "vpn-svc")
	vpn.ready(t)
	vpn.stop(t)
	vpn.query(t, `INSERT INTO vpn_sessions (id, customer_id, region, primary_provider_id, current_provider_id, state, bytes_in, bytes_out, terminated_at)
		VALUES ($1, $2, 'eu', $3, $3, 'TERMINATING', $4, 1, now())`, session, workspace, vpnProvider, int64(tunneled))

	want := map[string]string{
		session: fmt.Sprintf("BANDWIDTH_VPN %s %s %d 140", workspace, vpnProvider, int64(tunneled)),

		p.workload.Load().(string): fmt.Sprintf("BANDWIDTH %s %s %d 0", workspace, p.provider, relayed),
	}
	for _, name := range order {
		switch name {
		case "nats":
			openNATS(t, addr)
		case "billing-svc":
			billing.start(t, name)
			billing.ready(t)
		case "vpn-svc":
			vpn.start(t, name)
			vpn.ready(t)
		case "build-gateway":
			build.start(t, name)
			build.ready(t)
			for platform, workload := range map[string]string{"ios": "IOS_BUILD", "android": "ANDROID_BUILD"} {
				id := finishBuild(t, build, platform, buildProvider)
				// What its owner earns stands in the ledger, so the usage names no Mac and no price.
				want[id] = fmt.Sprintf("%s %s 1 0", workload, workspace)
			}
		case "proxy-gateway":
			proxy.start(t, name)
			proxy.ready(t)
			if got := throughProxy(t, proxy, "key", relayed); got != "200" {
				t.Fatalf("the proxy answered %s:\n%s", got, &proxy.out)
			}
		}
	}

	usageArrives(t, billing, want)
	for _, r := range []*run{proxy, build, vpn, billing} {
		r.stop(t)
		if t.Failed() {
			t.Logf("%s:\n%s", r.cmd.Path, &r.out)
		}
	}
}

// usageArrives waits until billing-svc has the rows that begin like these, by
// workload_id.
func usageArrives(t *testing.T, billing *run, want map[string]string) {
	t.Helper()
	var got map[string]string
	for deadline := time.Now().Add(3 * time.Minute); len(got) < len(want) && time.Now().Before(deadline); time.Sleep(time.Second) {
		got = map[string]string{}
		for _, row := range billing.query(t, `SELECT workload_id::text, concat_ws(' ', workload_type, workspace_id, provider_id, quantity, cost_cents) FROM usage_event`) {
			got[row[0].(string)] = row[1].(string)
		}
	}
	for id, row := range want {
		if !strings.HasPrefix(got[id], row) {
			t.Errorf("usage_event of %s: got %q, want %q", id, got[id], row)
		}
	}
}

func submitBuild(t *testing.T, r *run) (id string) {
	t.Helper()
	return submitBuildFor(t, r, "ios")
}

func submitBuildFor(t *testing.T, r *run, platform string) (id string) {
	t.Helper()
	var answer struct {
		ID string `json:"build_id"`
	}
	body := r.post(t, "/v1/builds", "Authorization", "Bearer "+r.value["BUILD_GATEWAY_STATIC_API_KEY"],
		`{"platform":"`+platform+`","git_url":"https://example.com/app.git","git_ref":"main","build_command":"make"}`)
	if err := json.Unmarshal(body, &answer); err != nil || answer.ID == "" {
		t.Fatalf("no build id (%v) in %s", err, body)
	}
	return answer.ID
}

// finishBuild has a build submitted, started and ended, and returns its id.
func finishBuild(t *testing.T, r *run, platform, provider string) string {
	t.Helper()
	id := submitBuildFor(t, r, platform)
	for _, status := range []string{"running", "succeeded"} {
		r.post(t, "/internal/v1/builds/"+id+"/status", "X-Iogrid-Dispatch-Token", r.value["BUILD_GATEWAY_DISPATCH_TOKEN"],
			fmt.Sprintf(`{"status":%q,"provider_id":%q}`, status, provider))
	}
	return uuid.MustParse(id).String() // as billing-svc writes it
}

// post makes a call that has to succeed and returns the answer.
func (r *run) post(t *testing.T, path, header, value, body string) []byte {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, "http://"+r.health+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(header, value)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil || resp.StatusCode/100 != 2 {
		t.Fatalf("%s: %d %s (%v)", path, resp.StatusCode, b, err)
	}
	return b
}

// A connection that proxy-gateway refuses for abuse is in the feed of the
// provider that would have carried it, also when providers-svc starts later.
func TestAbuseBlockReachesTheActivityFeed(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	for i, order := range []string{"providers-svc first", "proxy-gateway first"} {
		t.Run(order, func(t *testing.T) {
			t.Parallel()
			addr := freeport.Addr(t)
			p, address := startPeers(t)
			providers, proxy := find(t, w, "providers-svc", fmt.Sprint(i), addr), findProxy(t, w, fmt.Sprint(i), addr, address, uuid.NewString())
			proxy.env["ANTIABUSE_SVC_URL"] = address
			t.Cleanup(func() {
				if t.Failed() {
					t.Logf("proxy-gateway:\n%s\nproviders-svc:\n%s", &proxy.out, &providers.out)
				}
			})
			startProviders := func() {
				providers.start(t, "providers-svc")
				providers.ready(t)
			}
			if i == 0 {
				startProviders()
			}
			proxy.start(t, "proxy-gateway")
			proxy.ready(t)
			openNATS(t, addr)
			// Of these two only proxy-gateway has this stream. A block that it meets
			// before it is connected is in its log and nowhere else.
			streamConfig(t, admin(t, addr), "BILLING")
			// The first connection ties the customer to a provider.
			if got := throughProxy(t, proxy, "key", 10); got != "200" {
				t.Fatalf("the proxy answered %s:\n%s", got, &proxy.out)
			}
			p.block.Store(true)
			if got := throughProxy(t, proxy, "key", 10); got != "403" {
				t.Fatalf("the proxy answered %s to a blocked connection:\n%s", got, &proxy.out)
			}
			if i == 1 {
				startProviders()
			}
			ask := fmt.Sprintf(`{"providerId":{"value":%q}}`, p.provider)
			var feed string
			eventually(t, "the block in the feed", func() bool {
				feed = string(providers.post(t, "/iogrid.providers.v1.DashboardService/ListAuditEvents",
					"Authorization", "Bearer "+providers.value["IOGRID_SERVICE_TOKEN"], ask))
				return strings.Contains(feed, "EVENT_KIND_ABUSE_FLAGGED")
			})
			if !strings.Contains(feed, "example.com") || strings.Count(feed, "EVENT_KIND_ABUSE_FLAGGED") != 1 {
				t.Errorf("the feed is %s", feed)
			}
			proxy.stop(t)
			providers.stop(t)
		})
	}
}

// NATS that nobody can reach must not keep a service from its other work.
func TestReadyWithoutNATS(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	for _, name := range []string{"antiabuse-svc", "providers-svc", "billing-svc", "vpn-svc", "build-gateway", "proxy-gateway"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			addr := freeport.Addr(t)
			r := find(t, w, name, "alone", addr)
			r.start(t, name)
			r.ready(t)
			if !strings.Contains(r.out.String(), "NATS cannot be reached yet") {
				t.Errorf("it does not say that NATS is away:\n%s", &r.out)
			}
			b := openNATS(t, addr)
			eventually(t, "its connection", func() bool { return b.srv.NumClients() > 0 })
			streams := admin(t, addr)
			eventually(t, "its stream", func() bool {
				for range streams.ListStreams(context.Background()).Info() {
					return true
				}
				return false
			})
			r.stop(t)
		})
	}
}
