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
	run      = line.OwnDevices
	openPath = "/open"
	toHeader = "Iogrid-To"
	whyName  = "Iogrid-Why"
	// noRun is how the line says that the computer does not know the run: its owner has not said yes.
	noRun = "Iogrid-Line"
)

// passHeader is where a device shows its pass. No proxy and no browser sends or changes a header of this name.
const passHeader = "Iogrid-Pass"

const (
	// maxAsked is what one device has open and waiting at the same time.
	maxAsked = 128
	// openWithin is a little more than what the computer has to look a name up and to connect.
	openWithin = 12 * time.Second
	// goodFor is how long a pass and its computer count without being looked up again, and how often what is
	// open is counted and looked at.
	goodFor = 10 * time.Second
	// lookWithin is what one question to the database or to providers-svc has.
	lookWithin = 3 * time.Second
	// piece is how much is carried at once.
	piece = 32 << 10
)

// handInMail are the ports over which a mail program hands in its mail; 25 is where servers do.
var handInMail = []uint16{25, 465, 587, 2525}

// Computer is what providers-svc knows of one.
type Computer struct {
	// Owner is empty when it is nobody's any more.
	Owner string
	// Country is where its address is, two capital letters, or empty if nobody knows.
	Country string
}

// Door is where the devices come in.
type Door struct {
	Lines  line.Lines
	Passes Passes
	// Computer asks for one. Nobody else says whose it is and where it stands, also not our page.
	Computer func(ctx context.Context, id string) (Computer, error)
	// NotOfferedIn are countries: no computer there takes a device out.
	NotOfferedIn []string
	// Ours are our own domains. They go around the VPN, and who asks for them all the same is refused.
	Ours []string
	// GBADay is what a device may use in a day, both ways together. A device that takes the place of one that was
	// ended today goes on with what that one had left.
	GBADay int64
	Logger *slog.Logger

	// mu is held for a moment only, and never while a device is waited for.
	mu      sync.Mutex
	devices map[string]*device // by the pass
	ways    map[string]*way    // by the computer
	// owed are bytes of devices that are gone, by the amount that they count for. They are counted with the rest.
	owed map[string]int64
}

// device is one that has come in lately. It is in the list of the door until it is gone, and both change together
// while mu is held (drop). A connection is let in and counted while mu is held as well (enter). So there is none
// that the list does not know, whatever happens at the same moment.
type device struct {
	mu    sync.Mutex // held while it is looked up, so that many connections at once ask once
	gone  bool
	why   error // it is gone, for those that waited for mu. nil: begin again
	known bool
	is    Device
	good  time.Time // until then nobody has to look it up again
	doubt error     // nobody has answered the last time
	// ends is over when everything that is open has to end. A new one takes its place.
	ends context.Context
	end  context.CancelCauseFunc

	open  atomic.Int64 // and waiting
	moved atomic.Int64 // bytes that are not in the table yet
	today atomic.Int64
}

var (
	errUsedUp = errors.New("the amount of today is used up")
	errMany   = errors.New("too many connections at once")

	// Why a computer does not take a device out, whatever its line says.
	errNotTheirs  = errors.New("the computer is not in the account of this person")
	errNotOffered = errors.New("we do not offer it in the country of the computer")
)

func (d *Door) limit() int64 { return d.GBADay * 1_000_000_000 }

// mayUse says whether the devices of a person may go out through a computer now. It is asked when a device is
// added, when one comes in, and every goodFor for what is open: a laptop is taken to another country, a computer
// goes to another account, and a country is added to the list. nil, errNotTheirs, errNotOffered, or that nobody
// answers.
func (d *Door) mayUse(ctx context.Context, owner, computer string) error {
	its, err := d.Computer(ctx, computer)
	switch {
	case err != nil:
		return err
	case owner == "" || its.Owner != owner:
		return errNotTheirs
	case !offeredIn(its.Country, d.NotOfferedIn):
		return errNotOffered
	}
	return nil
}

// isNo tells a no from a question that nobody has answered.
func isNo(err error) bool {
	return errors.Is(err, ErrNone) || errors.Is(err, errNotTheirs) || errors.Is(err, errNotOffered)
}

// visit is one connection of a device, from the moment it is let in.
type visit struct {
	door     *Door
	dev      *device
	computer string
	// ends is over when the connection has to end.
	ends context.Context
}

func (v *visit) leave() {
	v.dev.open.Add(-1)
	v.dev.mu.Lock()
	defer v.dev.mu.Unlock()
	v.door.settle(v.dev)
}

// settle writes down what a device that is gone has not been counted for, when the last of its connections is over.
// dev.mu is held.
func (d *Door) settle(dev *device) {
	if !dev.gone || !dev.known || dev.open.Load() > 0 {
		return
	}
	moved := dev.moved.Swap(0)
	if moved == 0 {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.owed == nil {
		d.owed = map[string]int64{}
	}
	d.owed[dev.is.Amount] += moved
}

// enter lets one connection of the device with this pass in, until it leaves.
func (d *Door) enter(ctx context.Context, pass string) (*visit, error) {
	if len(pass) != passLetters {
		return nil, ErrNone
	}
	for {
		if v, err := d.letIn(ctx, pass, d.listed(pass)); v != nil || err != nil {
			return v, err
		}
	}
}

// listed returns the device with this pass, a new one if there is none.
func (d *Door) listed(pass string) *device {
	d.mu.Lock()
	defer d.mu.Unlock()
	dev, there := d.devices[pass]
	if !there {
		dev = &device{}
		dev.ends, dev.end = context.WithCancelCause(context.Background())
		if d.devices == nil {
			d.devices = map[string]*device{}
		}
		d.devices[pass] = dev
	}
	return dev
}

// letIn decides about one connection. Neither a visit nor an error: the device went out of the list meanwhile,
// and the connection begins again.
func (d *Door) letIn(ctx context.Context, pass string, dev *device) (*visit, error) {
	dev.mu.Lock()
	defer dev.mu.Unlock()
	if dev.gone {
		return nil, dev.why
	}
	if !dev.known || time.Now().After(dev.good) {
		if err := ctx.Err(); err != nil { // it was given up while it waited
			if !dev.known {
				d.drop(pass, dev, nil)
			}
			return nil, err
		}
		switch is, err := d.look(ctx, pass); {
		case err == nil:
			dev.is, dev.known, dev.good, dev.doubt = is, true, time.Now().Add(goodFor), nil
			dev.today.Store(is.Today)
		case dev.known && !isNo(err):
			// Nobody answers. What is open goes on, and those that wait now need not ask as well.
			dev.good, dev.doubt = time.Now().Add(time.Second), err
		default: // a no counts at once, also for what is open
			d.drop(pass, dev, err)
			return nil, err
		}
	}
	switch {
	case dev.doubt != nil:
		return nil, dev.doubt
	case dev.today.Load()+dev.moved.Load() >= d.limit():
		return nil, errUsedUp
	case dev.open.Load() >= maxAsked:
		return nil, errMany
	}
	dev.open.Add(1)
	return &visit{door: d, dev: dev, computer: dev.is.Computer, ends: dev.ends}, nil
}

// look asks for a pass, and whether its computer may be used. Others wait for the same answer, so it does not end
// when the connection that asks is given up.
func (d *Door) look(ctx context.Context, pass string) (Device, error) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), lookWithin)
	defer cancel()
	is, err := d.Passes.Find(ctx, pass)
	if err != nil {
		return is, err
	}
	return is, d.mayUse(ctx, is.Owner, is.Computer)
}

// drop ends what a device has open and takes it out of the list. dev.mu is held, and dev is not gone.
func (d *Door) drop(pass string, dev *device, why error) {
	dev.gone, dev.why = true, why
	dev.end(why)
	d.settle(dev)
	d.mu.Lock()
	defer d.mu.Unlock()
	delete(d.devices, pass)
}

// dropIf does it to every device of which `its` says so. What changes that is done before, in the table: whoever
// looks a device up in this moment is through before this gets its lock, and whoever comes later finds none.
func (d *Door) dropIf(its func(is Device) bool) {
	for pass, dev := range d.all() {
		dev.mu.Lock()
		if !dev.gone && dev.known && its(dev.is) {
			d.drop(pass, dev, ErrNone)
		}
		dev.mu.Unlock()
	}
}

// End ends at once what a device has open here.
func (d *Door) End(id string) { d.dropIf(func(is Device) bool { return is.ID == id }) }

// EndAll does it for all devices of a person.
func (d *Door) EndAll(owner string) { d.dropIf(func(is Device) bool { return is.Owner == owner }) }

// all returns a copy: nobody locks a device while they hold the lock of the list.
func (d *Door) all() map[string]*device {
	d.mu.Lock()
	defer d.mu.Unlock()
	return maps.Clone(d.devices)
}

// Keep counts what goes through, and ends what is open for a pass that was taken back somewhere else, for a
// computer that may not be used any more, or when the amount of today is used up. It ends with its context.
func (d *Door) Keep(ctx context.Context) {
	tick, hour := time.NewTicker(goodFor), time.NewTicker(time.Hour)
	defer tick.Stop()
	defer hour.Stop()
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
		case <-hour.C:
			tidy, cancel := context.WithTimeout(ctx, lookWithin)
			if err := d.Passes.Tidy(tidy); err != nil {
				d.Logger.WarnContext(ctx, "vpn: what is old is not forgotten yet", slog.String("error", err.Error()))
			}
			cancel()
		}
	}
}

func (d *Door) count(ctx context.Context) {
	for pass, dev := range d.all() {
		d.countOne(ctx, pass, dev)
	}
	d.mu.Lock()
	owed := d.owed
	d.owed = nil
	d.mu.Unlock()
	for amount, moved := range owed {
		ctx, cancel := context.WithTimeout(ctx, lookWithin)
		_, err := d.Passes.Count(ctx, "", amount, moved)
		cancel()
		if err == nil || errors.Is(err, ErrNone) {
			continue
		}
		d.notYet(ctx, err)
		d.mu.Lock()
		if d.owed == nil {
			d.owed = map[string]int64{}
		}
		d.owed[amount] += moved
		d.mu.Unlock()
	}
}

func (d *Door) notYet(ctx context.Context, err error) {
	d.Logger.WarnContext(ctx, "vpn: what went through is not counted yet", slog.String("error", err.Error()))
}

func (d *Door) countOne(ctx context.Context, pass string, dev *device) {
	dev.mu.Lock()
	is, known := dev.is, dev.known && !dev.gone
	idle := dev.open.Load() == 0 && dev.moved.Load() == 0
	if known && idle && time.Now().After(dev.good) {
		d.drop(pass, dev, nil)
	}
	dev.mu.Unlock()
	if !known || idle {
		return
	}
	over := func(why error) {
		dev.mu.Lock()
		defer dev.mu.Unlock()
		if !dev.gone {
			d.drop(pass, dev, why)
		}
	}
	ctx, cancel := context.WithTimeout(ctx, lookWithin)
	defer cancel()
	moved := dev.moved.Swap(0)
	today, err := d.Passes.Count(ctx, is.ID, is.Amount, moved)
	switch {
	case errors.Is(err, ErrNone):
		over(err)
		return
	case err != nil:
		dev.moved.Add(moved) // the next time
		d.notYet(ctx, err)
	default:
		dev.today.Store(today)
		if today >= d.limit() {
			d.stop(dev, errUsedUp)
		}
	}
	if err := d.mayUse(ctx, is.Owner, is.Computer); isNo(err) {
		over(err)
	}
}

// stop ends what is open, and a later connection may stand again.
func (d *Door) stop(dev *device, why error) {
	dev.mu.Lock()
	defer dev.mu.Unlock()
	if !dev.gone {
		dev.end(why)
		dev.ends, dev.end = context.WithCancelCause(context.Background())
	}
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
	v, err := d.enter(r.Context(), passes[0])
	switch {
	case isNo(err), errors.Is(err, errUsedUp):
		refuse(w, http.StatusForbidden, "http_request_denied")
		return
	case errors.Is(err, errMany):
		busy(w)
		return
	case err != nil:
		d.Logger.WarnContext(r.Context(), "vpn: a pass cannot be looked up", slog.String("error", err.Error()))
		refuse(w, http.StatusServiceUnavailable, "destination_unavailable")
		return
	}
	defer v.leave()
	to, ok := target(r.Host)
	if !ok {
		refuse(w, http.StatusBadRequest, "http_request_error")
		return
	}
	if !d.allowed(to) {
		refuse(w, http.StatusForbidden, "destination_ip_prohibited")
		return
	}
	d.carry(w, r, v, to)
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
		return errors.Is(err, line.ErrBusy) // so many of its owner's devices are out
	}
	_ = resp.Body.Close()
	return resp.Header.Get(noRun) == "" && resp.Header.Get(whyName) == "refused"
}

// whenOver calls do when ctx is over. What it returns has to be called before the handler returns: from then on do
// is not called, or it is through. So do may use what the handler has got, and which is nobody's after it.
func whenOver(ctx context.Context, do func()) (leave func()) {
	through := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		defer close(through)
		do()
	})
	return func() {
		if !stop() {
			<-through
		}
	}
}

// carry opens the connection at the computer and passes the bytes on, both ways.
func (d *Door) carry(w http.ResponseWriter, r *http.Request, v *visit, to string) {
	ctx, cancel := context.WithCancelCause(r.Context())
	defer cancel(nil)
	defer whenOver(v.ends, func() { cancel(context.Cause(v.ends)) })()
	c, free, err := d.place(ctx, v.computer, v.dev, cancel)
	switch {
	case errors.Is(err, errMany):
		busy(w)
		return
	case err != nil: // its pass was ended, or it has hung up and hears nothing
		refuse(w, http.StatusForbidden, "http_request_denied")
		return
	}
	defer free()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://localhost"+openPath, counted{r.Body, v.dev, c})
	if err != nil {
		refuse(w, http.StatusBadRequest, "http_request_error")
		return
	}
	req.Header.Set(toHeader, to)
	late := time.AfterFunc(openWithin, func() { cancel(errLate) })
	resp, err := d.Lines.Do(ctx, v.computer, run, req)
	if !late.Stop() && err == nil {
		err = errLate
		_ = resp.Body.Close()
	}
	if err != nil {
		switch {
		case errors.Is(context.Cause(ctx), errLate):
			refuse(w, http.StatusGatewayTimeout, "connection_timeout")
		case v.ends.Err() != nil:
			refuse(w, http.StatusForbidden, "http_request_denied")
		case errors.Is(err, line.ErrBusy), errors.Is(context.Cause(ctx), errGiveWay):
			busy(w)
		default: // line.ErrGone or line.ErrNoRun, or the device has hung up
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
	defer whenOver(ctx, func() { _ = conn.SetWriteDeadline(time.Now()) })()
	w.WriteHeader(http.StatusOK)
	if conn.Flush() != nil {
		return
	}
	buf := pieces.Get().(*[piece]byte)
	defer pieces.Put(buf)
	for {
		n, err := resp.Body.Read(buf[:])
		if n > 0 {
			v.dev.moved.Add(int64(n))
			c.use()
			if _, err := w.Write(buf[:n]); err != nil || conn.Flush() != nil {
				return
			}
		}
		// Only io.EOF itself is the last word of the website. A line that is cut may have one inside of its error.
		if err == io.EOF {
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
	dev   *device
	claim *claim
}

func (c counted) Read(p []byte) (int, error) {
	n, err := c.ReadCloser.Read(p)
	if n > 0 {
		c.dev.moved.Add(int64(n))
		c.claim.use()
	}
	return n, err
}

// busy says that all places are taken, and that it is worth a try in a moment.
func busy(w http.ResponseWriter) {
	w.Header().Set("Retry-After", "1")
	refuse(w, http.StatusServiceUnavailable, "connection_limit_reached")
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
