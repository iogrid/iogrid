package vpn

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/line"
	"github.com/iogrid/iogrid/coordinator/shared/publicnet"
)

// The words between us and the computer (docs/contracts/vpn-v1.md, section 4).
const (
	// run is the id under which a computer takes connections of its owner's own devices, "own-devices-v1-1".
	run      = "6f776e2d646576696365732d76312d31"
	openPath = "/open"
	toHeader = "Iogrid-To"
	whyName  = "Iogrid-Why"
	// noRun is how the line says that the computer does not know the run: its owner has not said yes.
	noRun = "Iogrid-Line"
)

// passHeader is where a device shows its pass. No proxy and no browser sends or changes a header of this name.
const passHeader = "Iogrid-Pass"

const (
	// maxOpen is how many connections of one device are open at once: what one line carries.
	maxOpen = 128
	// openWithin is a little more than what the computer has to look a name up and to connect.
	openWithin = 12 * time.Second
	// goodFor is how long a pass and the owner of a computer count without being looked up again, and how
	// often what is open is counted and looked at.
	goodFor = 10 * time.Second
	// lookWithin is what one question to the database or to providers-svc has.
	lookWithin = 3 * time.Second
	// piece is how much is carried at once.
	piece = 32 << 10
)

// handInMail are the ports over which a mail program hands in its mail; 25 is where servers do.
var handInMail = []uint16{25, 465, 587, 2525}

// Owner says whose a computer is. Empty: nobody's any more.
type Owner func(ctx context.Context, providerID string) (string, error)

// Door is where the devices come in.
type Door struct {
	Lines  line.Lines
	Passes Passes
	Owner  Owner
	// Ours are our own domains. They go around the VPN, and who asks for them all the same is refused.
	Ours []string
	// GBADay is what a device may use in a day, both ways together.
	GBADay int64
	Logger *slog.Logger

	mu      sync.Mutex
	devices map[string]*device // by the pass
}

// device is one that has come in lately.
type device struct {
	mu    sync.Mutex // held while it is looked up, so that many connections at once ask once
	is    Device
	good  time.Time // until then nobody has to look it up again
	known bool

	open  atomic.Int64
	moved atomic.Int64 // bytes that are not in the table yet
	today atomic.Int64
	// ends is closed when everything that is open has to end. A new one takes its place.
	ends context.Context
	end  context.CancelCauseFunc
}

var (
	errEnded  = errors.New("the pass was taken back")
	errUsedUp = errors.New("the amount of today is used up")
)

func (d *Door) limit() int64 { return d.GBADay * 1_000_000_000 }

// enter returns the device with this pass if it may open a connection now.
func (d *Door) enter(ctx context.Context, pass string) (*device, error) {
	if len(pass) != passLetters {
		return nil, ErrNone
	}
	d.mu.Lock()
	if d.devices == nil {
		d.devices = map[string]*device{}
	}
	dev, there := d.devices[pass]
	if !there {
		dev = &device{}
		dev.ends, dev.end = context.WithCancelCause(context.Background())
		d.devices[pass] = dev
	}
	d.mu.Unlock()

	dev.mu.Lock()
	defer dev.mu.Unlock()
	if now := time.Now(); !dev.known || now.After(dev.good) {
		is, err := d.look(ctx, pass)
		if err != nil {
			if !dev.known {
				d.forget(pass, dev)
			}
			return nil, err
		}
		dev.is, dev.known, dev.good = is, true, now.Add(goodFor)
		dev.today.Store(is.Today)
	}
	if dev.ends.Err() != nil {
		return nil, context.Cause(dev.ends)
	}
	if dev.today.Load()+dev.moved.Load() >= d.limit() {
		return nil, errUsedUp
	}
	return dev, nil
}

// look asks for a pass, and whether the computer is still its owner's.
func (d *Door) look(ctx context.Context, pass string) (Device, error) {
	ctx, cancel := context.WithTimeout(ctx, lookWithin)
	defer cancel()
	is, err := d.Passes.Find(ctx, pass)
	if err != nil {
		return is, err
	}
	owner, err := d.Owner(ctx, is.Computer)
	if err != nil {
		return is, err
	}
	if owner != is.Owner {
		return is, ErrNone
	}
	return is, nil
}

func (d *Door) forget(pass string, dev *device) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.devices[pass] == dev {
		delete(d.devices, pass)
	}
}

// End ends at once what a device has open here. Its pass is taken back in the table before that.
func (d *Door) End(id string) {
	for pass, dev := range d.all() {
		// Whoever looks it up now has read the table before that, and is through when this gets the lock.
		dev.mu.Lock()
		its := dev.known && dev.is.ID == id
		if its {
			dev.end(errEnded)
		}
		dev.mu.Unlock()
		if its {
			d.forget(pass, dev)
		}
	}
}

// all returns a copy: nobody locks a device while they hold the lock of the list.
func (d *Door) all() map[string]*device {
	d.mu.Lock()
	defer d.mu.Unlock()
	return maps.Clone(d.devices)
}

// Keep counts what goes through, and ends what is open for a pass that was taken back somewhere else, for a
// computer that is somebody else's now, or when the amount of today is used up. It ends with its context.
func (d *Door) Keep(ctx context.Context) {
	tick := time.NewTicker(goodFor)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			// What went through until the end counts.
			ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), lookWithin)
			d.count(ctx)
			cancel()
			return
		case <-tick.C:
			d.count(ctx)
		}
	}
}

func (d *Door) count(ctx context.Context) {
	for pass, dev := range d.all() {
		d.countOne(ctx, pass, dev)
	}
}

func (d *Door) countOne(ctx context.Context, pass string, dev *device) {
	dev.mu.Lock()
	is, known, old := dev.is, dev.known, time.Now().After(dev.good)
	dev.mu.Unlock()
	if !known {
		return
	}
	moved := dev.moved.Swap(0)
	if moved == 0 && dev.open.Load() == 0 {
		if old {
			d.forget(pass, dev)
		}
		return
	}
	ctx, cancel := context.WithTimeout(ctx, lookWithin)
	defer cancel()
	today, err := d.Passes.Count(ctx, is.ID, moved)
	switch {
	case errors.Is(err, ErrNone):
		dev.end(errEnded)
		d.forget(pass, dev)
		return
	case err != nil:
		dev.moved.Add(moved) // the next time
		d.Logger.WarnContext(ctx, "vpn: what went through is not counted yet", slog.String("error", err.Error()))
		return
	}
	dev.today.Store(today)
	if today >= d.limit() {
		d.stop(dev, errUsedUp)
	}
	if owner, err := d.Owner(ctx, is.Computer); err == nil && owner != is.Owner {
		dev.end(errEnded)
		d.forget(pass, dev)
	}
}

// stop ends what is open, and a later connection may stand again.
func (d *Door) stop(dev *device, why error) {
	dev.mu.Lock()
	defer dev.mu.Unlock()
	dev.end(why)
	dev.ends, dev.end = context.WithCancelCause(context.Background())
}

// ServeHTTP takes one connection of a device.
func (d *Door) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.ProtoMajor != 2 {
		// Who names no protocol in TLS is taken for one that speaks HTTP/1.
		panic(http.ErrAbortHandler)
	}
	if r.Method != http.MethodConnect {
		http.NotFound(w, r) // nobody hears here what this is
		return
	}
	passes := r.Header.Values(passHeader)
	if len(passes) != 1 {
		refuse(w, http.StatusForbidden, "http_request_denied")
		return
	}
	dev, err := d.enter(r.Context(), passes[0])
	switch {
	case errors.Is(err, ErrNone), errors.Is(err, errEnded), errors.Is(err, errUsedUp):
		refuse(w, http.StatusForbidden, "http_request_denied")
		return
	case err != nil:
		d.Logger.WarnContext(r.Context(), "vpn: a pass cannot be looked up", slog.String("error", err.Error()))
		refuse(w, http.StatusServiceUnavailable, "destination_unavailable")
		return
	}
	to, ok := target(r.Host)
	if !ok {
		refuse(w, http.StatusBadRequest, "http_request_error")
		return
	}
	if !d.allowed(to) {
		refuse(w, http.StatusForbidden, "destination_ip_prohibited")
		return
	}
	if dev.open.Add(1) > maxOpen {
		dev.open.Add(-1)
		refuse(w, http.StatusServiceUnavailable, "connection_limit_reached")
		return
	}
	defer dev.open.Add(-1)
	d.carry(w, r, dev, to)
}

// Yes says whether a computer lets its owner's devices out now. A computer that has a line for something else
// may not have the owner's yes to this, so it is asked, without a target: that it refuses, if the yes stands.
func (d *Door) Yes(ctx context.Context, computer string) bool {
	if !d.Lines.Alive(computer) {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, lookWithin)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://localhost"+openPath, nil)
	if err != nil {
		return false
	}
	resp, err := d.Lines.Do(ctx, computer, run, req)
	if err != nil {
		return false
	}
	_ = resp.Body.Close()
	return resp.Header.Get(noRun) == "" && resp.Header.Get(whyName) == "refused"
}

// carry opens the connection at the computer and passes the bytes on, both ways.
func (d *Door) carry(w http.ResponseWriter, r *http.Request, dev *device, to string) {
	dev.mu.Lock()
	computer, ends := dev.is.Computer, dev.ends
	dev.mu.Unlock()
	ctx, cancel := context.WithCancelCause(r.Context())
	defer cancel(nil)
	defer context.AfterFunc(ends, func() { cancel(context.Cause(ends)) })()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://localhost"+openPath, counted{r.Body, &dev.moved})
	if err != nil {
		refuse(w, http.StatusBadRequest, "http_request_error")
		return
	}
	req.Header.Set(toHeader, to)
	late := time.AfterFunc(openWithin, func() { cancel(errLate) })
	resp, err := d.Lines.Do(ctx, computer, run, req)
	if !late.Stop() && err == nil {
		err = errLate
		_ = resp.Body.Close()
	}
	if err != nil {
		switch {
		case errors.Is(context.Cause(ctx), errLate):
			refuse(w, http.StatusGatewayTimeout, "connection_timeout")
		case errors.Is(context.Cause(ctx), errEnded):
			refuse(w, http.StatusForbidden, "http_request_denied")
		default: // line.ErrGone, or the device has hung up
			refuse(w, http.StatusServiceUnavailable, "destination_unavailable")
		}
		return
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		status, word := reason(resp)
		refuse(w, status, word)
		return
	}
	// A device that does not read must not hold up the end.
	conn := http.NewResponseController(w)
	defer context.AfterFunc(ctx, func() { _ = conn.SetWriteDeadline(time.Now()) })()
	w.WriteHeader(http.StatusOK)
	if conn.Flush() != nil {
		return
	}
	buf := pieces.Get().(*[piece]byte)
	defer pieces.Put(buf)
	for {
		n, err := resp.Body.Read(buf[:])
		if n > 0 {
			dev.moved.Add(int64(n))
			if _, err := w.Write(buf[:n]); err != nil || conn.Flush() != nil {
				return
			}
		}
		if errors.Is(err, io.EOF) {
			return
		}
		if err != nil {
			// It broke off. The device must not take what it has for the whole.
			panic(http.ErrAbortHandler)
		}
	}
}

var errLate = errors.New("the computer has not connected in time")

var pieces = sync.Pool{New: func() any { return new([piece]byte) }}

// counted counts what a device sends.
type counted struct {
	io.ReadCloser
	bytes *atomic.Int64
}

func (c counted) Read(p []byte) (int, error) {
	n, err := c.ReadCloser.Read(p)
	c.bytes.Add(int64(n))
	return n, err
}

// refuse answers in the words of RFC 9209.
func refuse(w http.ResponseWriter, status int, word string) {
	w.Header().Set("Proxy-Status", "iogrid; error="+word)
	w.WriteHeader(status)
}

// reason says what the answer of a computer means for the device.
func reason(resp *http.Response) (status int, word string) {
	if resp.Header.Get(noRun) != "" {
		return http.StatusServiceUnavailable, "destination_unavailable"
	}
	switch resp.Header.Get(whyName) {
	case "refused":
		return http.StatusForbidden, "destination_ip_prohibited"
	case "not_found":
		return http.StatusBadGateway, "dns_error"
	case "no_answer":
		return http.StatusGatewayTimeout, "connection_timeout"
	case "busy":
		return http.StatusServiceUnavailable, "connection_limit_reached"
	default: // not_yet, or one from later
		return http.StatusServiceUnavailable, "destination_unavailable"
	}
}

// hostName has the letters of names and of IPv4 addresses.
var hostName = regexp.MustCompile(`^[a-z0-9._-]{1,253}$`)

// target reads "host:port" and writes it as the computer takes it.
func target(authority string) (string, bool) {
	host, port, err := net.SplitHostPort(authority)
	if err != nil {
		return "", false
	}
	n, err := strconv.ParseUint(port, 10, 16)
	if err != nil || n == 0 || port[0] == '+' {
		return "", false
	}
	port = strconv.FormatUint(n, 10)
	if strings.HasPrefix(authority, "[") {
		ip, err := netip.ParseAddr(host)
		if err != nil || !ip.Is6() || ip.Zone() != "" {
			return "", false
		}
		return net.JoinHostPort(ip.String(), port), true
	}
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	if !hostName.MatchString(host) {
		return "", false
	}
	return net.JoinHostPort(host, port), true
}

// allowed says no to what the computer refuses as well, so that it is not even asked, and to our own domains.
// The computer has the last word: only it sees where a name leads to.
func (d *Door) allowed(to string) bool {
	host, port, _ := net.SplitHostPort(to)
	n, _ := strconv.ParseUint(port, 10, 16)
	if p := uint16(n); slices.Contains(handInMail, p) || slices.Contains(publicnet.RefusedPorts, p) {
		return false
	}
	if ip, err := netip.ParseAddr(host); err == nil {
		return !publicnet.Special(ip)
	}
	return !slices.ContainsFunc(d.Ours, func(ours string) bool { return host == ours || strings.HasSuffix(host, "."+ours) })
}
