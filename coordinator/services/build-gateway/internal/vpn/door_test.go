package vpn

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/iotest"
	"time"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/line"
	"github.com/iogrid/iogrid/coordinator/shared/ownhome"
)

func TestTheWordsAreThoseOfTheContract(t *testing.T) {
	v := readVectors(t)
	if v.Run != run || v.Path != openPath || !strings.EqualFold(v.To, toHeader) || !strings.EqualFold(v.Why, whyName) || !strings.EqualFold(v.Pass, passHeader) {
		t.Errorf("other words than %+v", v)
	}
	for _, want := range v.Targets {
		if got, ok := target(want.To); !ok || got != net.JoinHostPort(want.Host, strconv.Itoa(want.Port)) {
			t.Errorf("%q became %q, %v", want.To, got, ok)
		}
	}
	for _, wrong := range v.Wrong {
		if got, ok := target(wrong); ok {
			t.Errorf("%q became %q", wrong, got)
		}
	}
	d := &Door{Ours: []string{"iogrid.example"}}
	for _, address := range v.Private {
		if d.allowed(net.JoinHostPort(address, "443")) {
			t.Errorf("%s is allowed", address)
		}
	}
	for _, port := range v.Ports {
		if d.allowed("shop.example:" + strconv.Itoa(port)) {
			t.Errorf("port %d is allowed", port)
		}
	}
	for to, want := range map[string]bool{
		"iogrid.example:443": false, "api.iogrid.example:443": false, "notiogrid.example:443": true, "93.184.216.34:443": true,
	} {
		if d.allowed(to) != want {
			t.Errorf("%s: %v", to, !want)
		}
	}
}

func TestADeviceGoesOutThroughItsHome(t *testing.T) {
	w := newWorld(t)
	w.its.connect(t, w.line)
	d, pass := w.device(t)
	conn := w.phone(pass).mustConnect(t, "Shop.Example.:443")
	if conn.resp.StatusCode != http.StatusOK || conn.resp.ProtoMajor != 2 {
		t.Fatal(conn.resp.Status, conn.resp.Proto)
	}
	conn.says(t, "a question")
	conn.says(t, "and another one")
	// The device says its last word, and the website's comes back.
	_ = conn.Close()
	if rest, err := io.ReadAll(conn); err != nil || len(rest) != 0 {
		t.Errorf("%q, %v", rest, err)
	}
	if got := w.its.hasAsked(); !slices.Equal(got, []string{"shop.example:443"}) {
		t.Errorf("asked for %q", got)
	}
	w.count(t.Context())
	if got, want := w.table.today(d.ID), int64(2*len("a question\nand another one\n")); got != want {
		t.Errorf("%d bytes are counted, not %d", got, want)
	}
	if said := w.log.String(); strings.Contains(said, "shop") || strings.Contains(said, pass) {
		t.Errorf("the log has it: %s", said)
	}
}

func TestItSaysWhyThereIsNoConnection(t *testing.T) {
	w := newWorld(t)
	_, pass := w.device(t)
	p := w.phone(pass)
	const unavailable = "iogrid; error=destination_unavailable"
	if status, why := p.refusal(t, "shop.example:443"); status != 503 || why != unavailable {
		t.Errorf("no line: %d, %s", status, why)
	}
	w.its.answers = map[string]word{}
	for _, says := range readVectors(t).Answers {
		w.its.answers[strings.ReplaceAll(says.Why, "_", "-")+".example:443"] = says
	}
	w.its.connect(t, w.line)
	for to, want := range map[string]struct {
		status int
		why    string
	}{
		"refused.example:443":           {403, "destination_ip_prohibited"},
		"not-found.example:443":         {502, "dns_error"},
		"no-answer.example:443":         {504, "connection_timeout"},
		"busy.example:443":              {503, "connection_limit_reached"},
		"not-yet.example:443":           {503, "destination_unavailable"},
		"192.168.1.1:443":               {403, "destination_ip_prohibited"},
		"[fe80::1]:443":                 {403, "destination_ip_prohibited"},
		"mail.example:587":              {403, "destination_ip_prohibited"},
		"www.iogrid.example:443":        {403, "destination_ip_prohibited"},
		"shop.example:70000":            {400, "http_request_error"},
		"shop.example:0":                {400, "http_request_error"},
		strings.Repeat("a", 254) + ":1": {400, "http_request_error"},
	} {
		if status, why := p.refusal(t, to); status != want.status || why != "iogrid; error="+want.why {
			t.Errorf("%s: %d, %s", to, status, why)
		}
	}
	w.its.mu.Lock()
	w.its.yes = false
	w.its.mu.Unlock()
	if status, why := p.refusal(t, "shop.example:443"); status != 503 || why != unavailable {
		t.Errorf("no yes: %d, %s", status, why)
	}
}

func TestNobodyGetsInWithoutAPass(t *testing.T) {
	w := newWorld(t)
	w.its.connect(t, w.line)
	_, pass := w.device(t)
	const denied = "iogrid; error=http_request_denied"
	for what, pass := range map[string]string{"none": "", "short": pass[1:], "another": strings.Repeat("x", passLetters), "long": pass + pass} {
		if status, why := w.phone(pass).refusal(t, "shop.example:443"); status != 403 || why != denied {
			t.Errorf("%s: %d, %s", what, status, why)
		}
	}
	if len(w.devices) != 0 {
		t.Errorf("%d are kept", len(w.devices))
	}
	// Who does not ask for a connection hears nothing.
	req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, "https://"+w.addr+"/", nil)
	req.Header.Set(passHeader, pass)
	p := w.phone(pass)
	resp, err := p.via.RoundTrip(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound || resp.Header.Get("Proxy-Status") != "" {
		t.Error(resp.Status, resp.Header)
	}
	// The computer is somebody else's by now.
	w.stands("somebody else", "DE", nil)
	if status, why := p.refusal(t, "shop.example:443"); status != 403 || why != denied {
		t.Errorf("another owner: %d, %s", status, why)
	}
	// Whoever cannot tell lets nobody in.
	w.stands("", "", errors.New("no answer"))
	if status, _ := p.refusal(t, "shop.example:443"); status != 503 {
		t.Errorf("unknown owner: %d", status)
	}
	if len(w.its.hasAsked()) != 0 {
		t.Error("the computer was asked")
	}
}

func TestAPassThatIsTakenBackEndsWhatIsOpen(t *testing.T) {
	w := newWorld(t)
	w.its.connect(t, w.line)
	d, pass := w.device(t)
	other, otherPass := w.device(t)
	conn := w.phone(pass).mustConnect(t, "shop.example:443")
	stays := w.phone(otherPass).mustConnect(t, "shop.example:443")
	conn.says(t, "hello")
	stays.says(t, "hello")
	if err := w.Passes.End(t.Context(), owner, d.ID); err != nil {
		t.Fatal(err)
	}
	w.End(d.ID)
	conn.breaksOff(t)
	if status, _ := w.phone(pass).refusal(t, "shop.example:443"); status != 403 {
		t.Error(status)
	}
	stays.says(t, "still here")

	// The other one is taken back at another pod: this one sees it when it counts.
	if err := w.Passes.End(t.Context(), owner, other.ID); err != nil {
		t.Fatal(err)
	}
	stays.says(t, "still here")
	w.count(t.Context())
	stays.breaksOff(t)
	if status, _ := w.phone(otherPass).refusal(t, "shop.example:443"); status != 403 {
		t.Error(status)
	}
}

// Whose a computer is and where it stands counts for as long as a connection is open, not only when it is opened
// or when the device was added.
func TestAComputerThatMayNotBeUsedEndsWhatIsOpen(t *testing.T) {
	for what, now := range map[string]ownhome.Computer{
		"it is nobody's":        {Country: "DE"},
		"it is somebody else's": {Owner: "somebody else", Country: "DE"},
		"it was taken abroad":   {Owner: owner, Country: "OM"},
		"nobody knows where":    {Owner: owner},
	} {
		t.Run(what, func(t *testing.T) {
			w := newWorld(t)
			w.its.connect(t, w.line)
			_, pass := w.device(t)
			p := w.phone(pass)
			conn := p.mustConnect(t, "shop.example:443")
			conn.says(t, "hello")
			w.count(t.Context())
			w.stands("", "", errors.New("no answer"))
			w.count(t.Context())
			conn.says(t, "nobody has said no")
			w.stands(now.Owner, now.Country, nil)
			w.table.fails = errors.New("the database is away") // that holds nothing up
			w.count(t.Context())
			conn.breaksOff(t)
			w.table.fails = nil
			if status, why := p.refusal(t, "shop.example:443"); status != 403 || why != "iogrid; error=http_request_denied" {
				t.Error(status, why)
			}
			// Its pass is not lost: at home again, it goes on by itself.
			w.stands(owner, "DE", nil)
			p.mustConnect(t, "shop.example:443").says(t, "hello again")
		})
	}
	// Also a no that a new connection hears first.
	w := newWorld(t)
	w.its.connect(t, w.line)
	_, pass := w.device(t)
	conn := w.phone(pass).mustConnect(t, "shop.example:443")
	w.stands(owner, "OM", nil)
	w.devices[pass].good = time.Time{}
	if status, _ := w.phone(pass).refusal(t, "shop.example:443"); status != 403 {
		t.Error(status)
	}
	conn.breaksOff(t)
}

func TestTheAmountOfADay(t *testing.T) {
	w := newWorld(t)
	w.its.connect(t, w.line)
	d, pass := w.device(t)
	conn := w.phone(pass).mustConnect(t, "shop.example:443")
	conn.says(t, "hello")
	if _, err := w.Passes.Count(t.Context(), d.ID, d.Amount, w.limit()-20); err != nil {
		t.Fatal(err)
	}
	w.count(t.Context())
	conn.says(t, "just so")
	w.count(t.Context())
	conn.breaksOff(t)
	if status, why := w.phone(pass).refusal(t, "shop.example:443"); status != 403 || why != "iogrid; error=http_request_denied" {
		t.Error(status, why)
	}
	// The next day it goes on by itself.
	w.table.mu.Lock()
	w.table.has[pass].Today = 0
	w.table.mu.Unlock()
	w.devices[pass].good = time.Time{}
	w.phone(pass).mustConnect(t, "shop.example:443").says(t, "good morning")
}

// Whoever ends a device and adds it again has the amount of the first one, up to the last byte of it.
func TestANewDeviceGivesNoNewAmount(t *testing.T) {
	w := newWorld(t)
	w.its.connect(t, w.line)
	d, pass := w.device(t)
	conn := w.phone(pass).mustConnect(t, "shop.example:443")
	conn.says(t, "hello")
	if err := w.Passes.End(t.Context(), owner, d.ID); err != nil {
		t.Fatal(err)
	}
	next, nextPass := w.device(t)
	w.End(d.ID)
	conn.breaksOff(t)
	eventually(t, "the last bytes of the first one count", func() bool {
		w.table.fails = errors.New("the database is away")
		w.count(t.Context()) // that is no reason to forget them
		w.table.fails = nil
		w.count(t.Context())
		return w.table.today(next.ID) == 12
	})
	if _, err := w.Passes.Count(t.Context(), next.ID, next.Amount, w.limit()); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if status, why := w.phone(nextPass).refusal(t, "shop.example:443"); status != 403 || why != "iogrid; error=http_request_denied" {
			t.Error(status, why)
		}
		if err := w.Passes.End(t.Context(), owner, next.ID); err != nil {
			t.Fatal(err)
		}
		w.End(next.ID)
		next, nextPass = w.device(t)
	}
	// A device beside it has its own.
	_, besides := w.device(t)
	w.phone(besides).mustConnect(t, "shop.example:443").says(t, "hello")
}

func TestWhatCannotBeCountedIsCountedLater(t *testing.T) {
	w := newWorld(t)
	w.its.connect(t, w.line)
	d, pass := w.device(t)
	conn := w.phone(pass).mustConnect(t, "shop.example:443")
	conn.says(t, "hello")
	w.table.fails = errors.New("the database is away")
	w.count(t.Context())
	conn.says(t, "hello")
	w.table.fails = nil
	w.count(t.Context())
	if got := w.table.today(d.ID); got != 24 {
		t.Errorf("%d", got)
	}
	// And what is new when this pod stops.
	conn.says(t, "hello")
	stopped, stop := context.WithCancel(t.Context())
	stop()
	w.Keep(stopped)
	if got := w.table.today(d.ID); got != 36 {
		t.Errorf("%d", got)
	}
	// A device that is not there any more is forgotten.
	_ = conn.Close()
	eventually(t, "nothing is open", func() bool { return w.devices[pass].open.Load() == 0 })
	w.devices[pass].good = time.Time{}
	w.count(t.Context())
	if len(w.devices) != 0 {
		t.Error("it is still known")
	}
}

func TestAComputerThatGoesAway(t *testing.T) {
	w := newWorld(t)
	w.its.connect(t, w.line)
	_, pass := w.device(t)
	conn := w.phone(pass).mustConnect(t, "shop.example:443")
	conn.says(t, "hello")
	w.line.mu.Lock()
	its := w.line.conn
	w.line.mu.Unlock()
	_ = its.Close()
	conn.breaksOff(t)
	eventually(t, "the line is gone", func() bool { return !w.Yes(t.Context(), home) })
	if status, _ := w.phone(pass).refusal(t, "shop.example:443"); status != 503 {
		t.Error(status)
	}
	// It comes back, and nobody has to do anything.
	w.its.connect(t, w.line)
	w.phone(pass).mustConnect(t, "shop.example:443").says(t, "again")
}

// cutLine ends in the middle of an answer, as a WebSocket does whose other end is gone.
type cutLine struct{ line.Lines }

func (l cutLine) Do(ctx context.Context, id, run string, r *http.Request) (*http.Response, error) {
	resp, err := l.Lines.Do(ctx, id, run, r)
	if err == nil && resp.StatusCode == http.StatusOK {
		half := io.MultiReader(strings.NewReader("half a page"), iotest.ErrReader(fmt.Errorf("read a frame: %w", io.EOF)))
		resp.Body = struct {
			io.Reader
			io.Closer
		}{half, resp.Body}
	}
	return resp, err
}

func TestALineThatIsCutIsNotTheLastWordOfTheWebsite(t *testing.T) {
	w := newWorld(t)
	w.Lines = cutLine{w.line}
	w.its.connect(t, w.line)
	_, pass := w.device(t)
	w.phone(pass).mustConnect(t, "shop.example:443").breaksOff(t)
}

// A phone holds a connection open for minutes in which nothing comes.
func TestAConnectionThatIsSilentGoesOn(t *testing.T) {
	w := newWorld(t)
	w.its.connect(t, w.line)
	_, pass := w.device(t)
	conn := w.phone(pass).mustConnect(t, "shop.example:443")
	conn.says(t, "hello")
	for range 3 {
		w.forget()
	}
	conn.says(t, "still here")
	if w.all()[pass] == nil {
		t.Error("the device is in no list")
	}
}

func TestManyConnectionsAtOnce(t *testing.T) {
	w := newWorld(t)
	w.its.connect(t, w.line)
	_, pass := w.device(t)
	var all sync.WaitGroup
	for i := range 100 {
		all.Go(func() {
			// More than the buffers on the way hold, both ways at the same time.
			conn, err := w.phone(pass).connect(t.Context(), "shop.example:443")
			if err != nil || conn.resp.StatusCode != http.StatusOK {
				t.Errorf("%d: %v, %v", i, conn, err)
				return
			}
			sent := strings.Repeat(strconv.Itoa(i%10), 1<<20)
			go func() { _, _ = io.WriteString(conn, sent); _ = conn.Close() }()
			if got, err := io.ReadAll(conn); err != nil || string(got) != sent {
				t.Errorf("%d: %d bytes came back, %v", i, len(got), err)
			}
		})
	}
	all.Wait()
	dev := w.devices[pass]
	eventually(t, "nothing is open", func() bool { return dev.open.Load() == 0 })
	if got := dev.moved.Load(); got != 200<<20 {
		t.Errorf("%d bytes are counted", got)
	}
	dev.open.Store(maxAsked)
	if status, why := w.phone(pass).refusal(t, "shop.example:443"); status != 503 || why != "iogrid; error=connection_limit_reached" {
		t.Error(status, why)
	}
}

func TestADeviceThatDoesNotReadHoldsNothingUp(t *testing.T) {
	w := newWorld(t)
	w.its.connect(t, w.line)
	d, pass := w.device(t)
	conn := w.phone(pass).mustConnect(t, "shop.example:443")
	go func() { _, _ = io.WriteString(conn, strings.Repeat("x", 64<<20)) }()
	dev := w.devices[pass]
	last := int64(-1)
	eventually(t, "nothing goes on", func() bool {
		now := dev.moved.Load()
		still := now == last && now > 0
		last = now
		time.Sleep(200 * time.Millisecond)
		return still
	})
	if last > 32<<20 {
		t.Errorf("%d MB lie on the way", last>>20)
	}
	if err := w.Passes.End(t.Context(), owner, d.ID); err != nil {
		t.Fatal(err)
	}
	w.End(d.ID)
	eventually(t, "it ends all the same", func() bool { return dev.open.Load() == 0 })
}

func TestOnlyHTTP2AndANewCertificate(t *testing.T) {
	w := newWorld(t)
	h1 := new(http.Protocols)
	h1.SetHTTP1(true)
	p := w.phone("")
	p.via.Protocols = h1
	req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, "https://"+w.addr, nil)
	if resp, err := p.via.RoundTrip(req); err == nil {
		_ = resp.Body.Close()
		t.Errorf("HTTP/1.1 is answered: %s", resp.Status)
	}
	_, pass := w.device(t)
	w.its.connect(t, w.line)

	certs := &certificate{cert: w.files[0], key: w.files[1]}
	first, err := certs.get(nil)
	if err != nil {
		t.Fatal(err)
	}
	newCert, newKey, _ := newCertificate(t, "localhost")
	certs.cert, certs.key = newCert, w.files[1] // half of it is new
	certs.read = time.Time{}
	if again, err := certs.get(nil); err != nil || again != first {
		t.Error("the old one does not count on", err)
	}
	certs.key, certs.read = newKey, time.Time{}
	if again, err := certs.get(nil); err != nil || again == first {
		t.Error("the new one does not count", err)
	}
	w.phone(pass).mustConnect(t, "shop.example:443").says(t, "hello")
}
