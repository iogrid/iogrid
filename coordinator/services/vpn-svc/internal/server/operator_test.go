package server

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus/testutil"

	"github.com/iogrid/iogrid/coordinator/services/vpn-svc/internal/store"
	"github.com/iogrid/iogrid/coordinator/shared/goal"
)

// told is a Traffic that notes what it was asked.
type told struct {
	provider, run uuid.UUID
	measured      []store.Measured
	which         store.Which
	days          int
	rows          int
	above         store.Added
	fault         error
}

func (f *told) Add(_ context.Context, provider, run uuid.UUID, all []store.Measured) (store.Added, error) {
	f.provider, f.run, f.measured = provider, run, all
	f.above.Kept = len(all)
	return f.above, f.fault
}
func (f *told) Machines(context.Context) ([]store.Machine, error) { return []store.Machine{}, nil }
func (f *told) Connections(_ context.Context, w store.Which) ([]store.Connection, error) {
	f.which = w
	return make([]store.Connection, f.rows), nil
}
func (f *told) Customers(context.Context, int) ([]store.Customer, error) {
	return []store.Customer{}, nil
}
func (f *told) Days(_ context.Context, days int) ([]store.Day, error) {
	f.days = days
	return []store.Day{}, nil
}
func (f *told) Refusals(_ context.Context, days int) ([]store.Refusal, error) {
	if days != f.days {
		return nil, errors.New("other days than those of the traffic")
	}
	return []store.Refusal{{Region: "it-milan", Why: store.RefusedNoComputer, Times: 3}, {Region: "de-frankfurt", Why: store.RefusedNoComputer, Times: 1}}, nil
}
func (f *told) Health(_ context.Context, span time.Duration) (store.Health, error) {
	half, nine := 1500.0, 4200.0
	f.days = int(span.Hours()/24) + 1 // the refusals are those of every day that the span touches
	return store.Health{Connected: f.days, Failed: 1, Timed: 1, Half: &half, Nine: &nine}, f.fault
}

func (f *told) Did(context.Context, time.Time) ([]goal.Did, error) {
	return []goal.Did{{Kind: store.Connections, Asked: 9, Misses: []string{"answered"}}}, f.fault
}

func TestTraffic_AComputerReportsForItself(t *testing.T) {
	g, run := bootGuarded(t, nil, svcToken), uuid.New()
	path := "/v1/vpn/providers/" + g.provA.String() + "/traffic"
	say := func(sessions string) (int, string) {
		return g.call(t, http.MethodPost, path, "Authorization", "Bearer "+g.credA, `{"run":"`+run.String()+`","sessions":[`+sessions+`]}`)
	}
	id := `"session_id":"` + g.session.String() + `"`
	if code, body := say(`{` + id + `,"bytes_in":7,"bytes_out":70,"handshake_age_s":60},{` + id + `,"bytes_in":1,"bytes_out":2}`); code != http.StatusOK || !strings.Contains(body, `"taken":2`) {
		t.Fatal(code, body)
	}
	m := g.traffic.measured
	if g.traffic.provider != g.provA || g.traffic.run != run || m[0].SessionID != g.session || m[0].BytesIn != 7 || m[0].BytesOut != 70 {
		t.Errorf("stored: %+v", g.traffic)
	}
	if age := time.Since(*m[0].HandshakeAt); age < 59*time.Second || age > 70*time.Second {
		t.Errorf("the handshake was %v ago, want a minute", age)
	}
	if m[1].HandshakeAt != nil {
		t.Error("a handshake that nobody has reported")
	}
	for _, bad := range []string{`{` + id + `,"bytes_in":-1}`, `{` + id + `,"bytes_out":9000000000000000000}`, `7`} {
		if code, _ := say(bad); code != http.StatusBadRequest {
			t.Errorf("%s: %d, want 400", bad, code)
		}
	}
	g.traffic.fault = store.ErrReporting
	if code, _ := say(""); code != http.StatusTooManyRequests {
		t.Errorf("a report beside another one: %d, want 429", code)
	}
	if code, _ := g.call(t, http.MethodPost, path, "Authorization", "Bearer "+g.credA, `{"sessions":[]}`); code != http.StatusBadRequest {
		t.Errorf("a report without its run: %d, want 400", code)
	}
}

// What is above a line is in the metrics each time, and in the log once: which computer, and nothing of whom it served.
func TestTraffic_ACountAboveALineIsSeen(t *testing.T) {
	var log bytes.Buffer
	before := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&log, nil)))
	t.Cleanup(func() { slog.SetDefault(before) })
	g, had := bootGuarded(t, nil, svcToken), testutil.ToFloat64(TrafficAboveALine)
	for i, first := range []int{1, 0} {
		g.traffic.above = store.Added{Above: 500, NewAbove: first}
		code, body := g.call(t, http.MethodPost, "/v1/vpn/providers/"+g.provA.String()+"/traffic", "Authorization", "Bearer "+g.credA,
			`{"run":"`+uuid.NewString()+`","sessions":[{"session_id":"`+g.session.String()+`","bytes_in":7,"bytes_out":70}]}`)
		if code != http.StatusOK || testutil.ToFloat64(TrafficAboveALine)-had != float64(500*(i+1)) {
			t.Errorf("report %d: %d %s, %v bytes above", i, code, body, testutil.ToFloat64(TrafficAboveALine)-had)
		}
	}
	lines := log.String()
	if strings.Count(lines, "more than a line carries") != 1 || !strings.Contains(lines, g.provA.String()) {
		t.Errorf("the log says %s", lines)
	}
	if strings.Contains(lines, g.session.String()) || strings.Contains(lines, g.one.String()) {
		t.Errorf("the log says whose connection it is: %s", lines)
	}
}

func TestOperator_AsksForWhatIsNamed(t *testing.T) {
	g := bootGuarded(t, nil, svcToken)
	get := func(path string) (int, string) {
		return g.call(t, http.MethodGet, "/v1/vpn/operator/"+path, "Authorization", "Bearer "+svcToken, "")
	}
	if code, body := get("network"); code != http.StatusOK || !strings.Contains(body, `"machines":[]`) || !strings.Contains(body, `"customers":[]`) {
		t.Error(code, body)
	}
	g.traffic.rows = mostRows + 1
	at, since := "2026-12-30T18:00:00.123Z", "2026-12-30T16:00:00Z"
	code, body := get("connections?open=yes&customer=" + g.one.String() + "&machine=" + g.provA.String() + "&before=" + at + "&since=" + since)
	if w := g.traffic.which; code != http.StatusOK || !w.OnlyOpen || *w.Customer != g.one || *w.Machine != g.provA ||
		w.Before.Format(time.RFC3339Nano) != at || w.Since.Format(time.RFC3339Nano) != since {
		t.Errorf("%d, asked for %+v", code, w)
	}
	if strings.Count(body, `"began"`) != mostRows || !strings.Contains(body, `"more":true`) {
		t.Errorf("a full page does not say that there are more")
	}
	if code, body := get("traffic"); code != http.StatusOK || g.traffic.days != 30 || !strings.Contains(body, `"region":"it-milan","why":"no_peer","times":3`) {
		t.Errorf("%d, %d days, %s", code, g.traffic.days, body)
	}
	code, body = get("health")
	for _, want := range []string{
		`"spans":[{"hours":24,"connected":2,"failed":1,"unknown":0,"timed":1,"half_ms":1500,"nine_ms":4200,"turned_away":{"no_peer":4},"turned_since":"`,
		`{"hours":168,"connected":8,`,
		`"did":[{"kind":"connection","asked":9,"answered":0,"none":0,"busy":0,"broken":0,"late":0,"left":0,"misses":["answered"]}]`,
		`"goals":[{"kind":"connection","answered_percent":95,"whole_ms":5000}]`,
	} {
		if code != http.StatusOK || !strings.Contains(body, want) {
			t.Errorf("%d, without %s: %s", code, want, body)
		}
	}
	g.traffic.fault = errors.New("the database is away")
	if code, body := get("health"); code < 500 || strings.Contains(body, "database") {
		t.Errorf("without a database: %d %s", code, body)
	}
	g.traffic.fault = nil
	for _, bad := range []string{"connections?customer=x", "connections?machine=x", "connections?before=today", "connections?since=today", "traffic?days=0", "traffic?days=93"} {
		if code, _ := get(bad); code != http.StatusBadRequest {
			t.Errorf("%s: %d, want 400", bad, code)
		}
	}
}
