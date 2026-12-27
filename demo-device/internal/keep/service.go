package keep

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"golang.org/x/time/rate"
)

// Service is what one opening of a phone has to say to build-gateway (docs/contracts/phones-v1). One call at a time.
type Service struct {
	url   string
	order string // the key of the order, for begin and nothing else
	own   string // ours. It is only here, in memory: an app of the phone may be able to read what this program was started with
	http  *http.Client

	Terms
	made   int // packages of this opening
	counts int // the last one that counts
}

// Terms is what the service says at the beginning.
type Terms struct {
	Data *struct {
		Version int    `json:"version"`
		Recipe  string `json:"recipe"`
		System  string `json:"platform_version"`
		Size    int64  `json:"size"`
		Sum     string `json:"sha256"`
	} `json:"data"` // nil: this phone was never saved
	Every int   `json:"save_every_seconds"` // 0: only at the end
	Ends  int   `json:"end_within_seconds"`
	Most  int64 `json:"most_bytes"`
}

// For `why` of the contract, beside "": the state of the end is in a save, or the phone never had the app open.
const (
	TooLarge    = "too_large"
	NotSent     = "not_sent"
	NotPacked   = "not_packed"
	Unreadable  = "unreadable"
	OtherSystem = "other_system"
)

// Limits of the calls. Others in tests.
var (
	Pauses    = []time.Duration{time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second, 15 * time.Second} // the last one again and again
	Beginning = 5 * time.Minute                                                                                   // so long a call at the beginning is begun again
	Silence   = time.Minute                                                                                       // no byte goes, or comes
	Answer    = 2 * time.Minute                                                                                   // after the last byte of a package: the service has to store it
)

// New takes the address and the key of the order.
func New(address, key string) (*Service, error) {
	u, err := url.Parse(address)
	if err != nil || u.Host == "" || u.RawQuery != "" || u.Fragment != "" {
		return nil, errors.New("PHONE_DATA_URL is no address")
	}
	if ip := net.ParseIP(u.Hostname()); u.Scheme != "https" && (u.Scheme != "http" || ip == nil || !ip.IsLoopback()) {
		return nil, errors.New("PHONE_DATA_URL has to begin with https://")
	}
	random := make([]byte, 32)
	if _, err := rand.Read(random); err != nil {
		return nil, err
	}
	return &Service{url: strings.TrimSuffix(address, "/"), order: key, own: base64.RawURLEncoding.EncodeToString(random), http: &http.Client{
		Transport: &http.Transport{Proxy: http.ProxyFromEnvironment, DialContext: (&net.Dialer{Timeout: 10 * time.Second}).DialContext,
			TLSHandshakeTimeout: 10 * time.Second, ExpectContinueTimeout: 2 * time.Second},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }, // the key is for this address only
	}}, nil
}

// Refused is an answer that no other try changes.
type Refused struct {
	Status int
	Code   string // the service's word, or empty
}

// Stops says that the service takes no package of this opening any more, whatever is in it.
func Stops(err error) bool {
	var refused *Refused
	return errors.As(err, &refused) && !errors.Is(err, errLate) && !errors.Is(err, ErrTooLarge)
}

func (r *Refused) Error() string {
	return strings.TrimSpace(fmt.Sprintf("the service for the data of phones refuses it: %d %s", r.Status, r.Code))
}

// Begin says who we are and learns what there is. Nothing that is not ours may run on this machine before it has come back.
func (s *Service) Begin(ctx context.Context) error {
	sum := sha256.Sum256([]byte(s.own))
	body := fmt.Appendf(nil, `{"key_sha256":%q}`, hex.EncodeToString(sum[:]))
	err := s.again(ctx, time.Now().Add(Beginning), func() (time.Duration, error) {
		return s.call(ctx, "POST", "/begin", s.order, nil, bytes.NewReader(body), int64(len(body)), func(res *http.Response) error {
			var t Terms
			if err := json.NewDecoder(io.LimitReader(res.Body, 64<<10)).Decode(&t); err != nil {
				return errors.New("its answer is none")
			}
			s.Terms = t
			return nil
		})
	})
	if err == nil && (s.Every < 0 || s.Ends <= 0 || s.Most <= 0 || s.Data != nil && (s.Data.Size <= 0 || len(s.Data.Sum) != 64)) {
		err = errors.New("the service for the data of phones says what is not in the contract")
	}
	return err
}

// Fetch writes the package that Begin has named into a file. It is that one, byte for byte, or there is an error.
func (s *Service) Fetch(ctx context.Context, path string) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	wrong := 0
	err = s.again(ctx, time.Now().Add(Beginning), func() (time.Duration, error) {
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			return never, err
		}
		if err := f.Truncate(0); err != nil {
			return never, err
		}
		pause, err := s.call(ctx, "GET", "/data", s.own, nil, nil, 0, func(res *http.Response) error {
			sum := sha256.New()
			n, err := io.Copy(io.MultiWriter(f, sum), io.LimitReader(res.Body, s.Data.Size+1))
			if err != nil {
				return errors.New("it broke off")
			}
			if n != s.Data.Size || hex.EncodeToString(sum.Sum(nil)) != s.Data.Sum {
				return errWrong
			}
			return nil
		})
		if errors.Is(err, errWrong) {
			if wrong++; wrong == 3 { // not the line, then: that is what lies there
				return never, err
			}
		}
		return pause, err
	})
	if errors.Is(err, errWrong) {
		err = fmt.Errorf("%w: %w", ErrUnreadable, err)
	}
	return errors.Join(err, f.Close())
}

var errWrong = errors.New("its size or its checksum is wrong")

// Made is a package that was made and may be sent.
type Made struct {
	Path   string
	Head   Head
	number int
}

// Number gives a package its number. A later one has a higher one, whatever becomes of this.
func (s *Service) Number(path string, head Head) Made {
	s.made++
	return Made{path, head, s.made}
}

// Save sends a package, again and again until it counts, somebody refuses it, or it is until. What is on its way then goes on: only ctx
// cuts it. kbps is how much of the line it may take, 0 is all of it.
func (s *Service) Save(ctx context.Context, m Made, until time.Time, kbps int) error {
	f, err := os.Open(m.Path)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	sum := sha256.New()
	size, err := io.Copy(sum, f)
	if err != nil {
		return err
	}
	if size > s.Most {
		return ErrTooLarge
	}
	headers := http.Header{"X-Iogrid-Sha256": {hex.EncodeToString(sum.Sum(nil))}, "X-Iogrid-Save": {strconv.Itoa(m.number)}, "X-Iogrid-Recipe": {m.Head.Recipe},
		"X-Iogrid-Platform-Version": {m.Head.System}, "Expect": {"100-continue"}} // whoever refuses it says so before all of it is sent
	err = s.again(ctx, until, func() (time.Duration, error) {
		var body io.Reader = io.NewSectionReader(f, 0, size)
		if kbps > 0 {
			body = slowly{ctx, body, rate.NewLimiter(rate.Limit(kbps*1000/8), slice)}
		}
		return s.call(ctx, "PUT", "/data", s.own, headers, body, size, nil)
	})
	var refused *Refused
	if errors.As(err, &refused) && refused.Status == http.StatusRequestEntityTooLarge {
		return fmt.Errorf("%w: %w", ErrTooLarge, err)
	}
	if err == nil {
		s.counts = m.number
	}
	return err
}

var errLate = errors.New("there is no more time for it")

// Came says which apps the phone did not take, and why. It has the time of ctx.
func (s *Service) Came(ctx context.Context, refused map[string]string) error {
	if refused == nil {
		refused = map[string]string{}
	}
	body, err := json.Marshal(map[string]any{"not_installed": refused})
	if err != nil {
		return err
	}
	return s.again(ctx, time.Now().Add(Beginning), func() (time.Duration, error) {
		return s.call(ctx, "POST", "/apps", s.own, nil, bytes.NewReader(body), int64(len(body)), nil)
	})
}

// Done says that nothing more comes. The service takes the machine away at once.
// apps is what there is to say of single ones.
func (s *Service) Done(ctx context.Context, until time.Time, why string, apps map[string]string) error {
	body, err := json.Marshal(struct {
		Last int               `json:"last_save"`
		Why  string            `json:"why,omitempty"`
		Apps map[string]string `json:"apps,omitempty"`
	}{s.counts, why, apps})
	if err != nil {
		return err
	}
	return s.again(ctx, until, func() (time.Duration, error) {
		return s.call(ctx, "POST", "/done", s.own, nil, bytes.NewReader(body), int64(len(body)), nil)
	})
}

// Counts is the number of the last package that counts, 0 for none.
func (s *Service) Counts() int { return s.counts }

// never is the pause before a try that has no sense.
const never = time.Duration(-1)

// again makes a call until it says that no other try helps, or until it is late. A call that goes on is not cut.
func (s *Service) again(ctx context.Context, until time.Time, call func() (pause time.Duration, err error)) error {
	for n := 0; ; n++ {
		pause, err := call()
		if err == nil || pause == never {
			return err
		}
		if ctx.Err() != nil {
			return errors.Join(context.Cause(ctx), err)
		}
		pause = cmp.Or(pause, Pauses[min(n, len(Pauses)-1)])
		if time.Now().Add(pause).After(until) {
			return errors.Join(errLate, err)
		}
		select {
		case <-ctx.Done():
			return errors.Join(context.Cause(ctx), err)
		case <-time.After(pause):
		}
	}
}

// call is one try. A pause of 0 leaves it to the caller how long to wait before the next one.
func (s *Service) call(ctx context.Context, method, path, key string, headers http.Header, body io.Reader, size int64, take func(*http.Response) error) (pause time.Duration, err error) {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	silence, answer := Silence, Answer // the line may still read the end of a package when this call is over
	late := time.AfterFunc(silence, func() { cancel(errors.New("nothing moves any more")) })
	defer late.Stop()
	if body != nil {
		body = io.NopCloser(moving{body, late, silence, answer})
	}
	req, err := http.NewRequestWithContext(ctx, method, s.url+path, body)
	if err != nil {
		return never, err
	}
	req.ContentLength = size
	for name, value := range headers {
		req.Header[name] = value
	}
	req.Header.Set("Authorization", "Bearer "+key)
	if method == "POST" {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := s.http.Do(req)
	if err != nil {
		// Not with the address: the owner of the app reads the log.
		var broken *url.Error
		if errors.As(err, &broken) {
			err = broken.Err
		}
		if cause := context.Cause(ctx); cause != nil {
			err = cause
		}
		return 0, fmt.Errorf("no answer of the service for the data of phones: %w", plain(err))
	}
	defer func() { _ = res.Body.Close() }()
	late.Reset(silence)
	res.Body = struct {
		io.Reader
		io.Closer
	}{moving{res.Body, late, silence, answer}, res.Body}
	if res.StatusCode >= 200 && res.StatusCode < 300 {
		if take == nil {
			return 0, nil
		}
		if err := take(res); err != nil {
			return 0, fmt.Errorf("the service for the data of phones: %w", err)
		}
		return 0, nil
	}
	var said struct {
		Error string `json:"error"`
	}
	_ = json.NewDecoder(io.LimitReader(res.Body, 64<<10)).Decode(&said) // what is on the way in between may say something else
	refused := &Refused{res.StatusCode, word(said.Error)}
	switch code := res.StatusCode; {
	case code == http.StatusBadRequest && (said.Error == "checksum_mismatch" || said.Error == "transfer_broke_off"):
	case code == http.StatusRequestTimeout, code == http.StatusTooManyRequests, code == http.StatusInsufficientStorage,
		code == 500, code == 502, code == 503, code == 504:
	default:
		return never, refused
	}
	if wait, err := strconv.Atoi(res.Header.Get("Retry-After")); err == nil && wait > 0 {
		pause = min(time.Duration(wait)*time.Second, time.Minute)
	}
	return pause, refused
}

// plain leaves out what an error of the network says about addresses.
func plain(err error) error {
	var name *net.DNSError
	var op *net.OpError
	switch {
	case errors.As(err, &name):
		return errors.New("its name is not known")
	case errors.As(err, &op) && op.Err != nil:
		return op.Err
	}
	return err
}

// word is a word of the contract, for the log. Anything else stays out of it.
func word(text string) string {
	if len(text) > 40 || strings.Trim(text, "abcdefghijklmnopqrstuvwxyz_") != "" {
		return ""
	}
	return text
}

// moving gives a call its time anew with each part that goes or comes.
type moving struct {
	io.Reader
	late            *time.Timer
	silence, answer time.Duration
}

func (m moving) Read(b []byte) (int, error) {
	n, err := m.Reader.Read(b)
	if err == io.EOF {
		m.late.Reset(m.answer)
	} else if n > 0 {
		m.late.Reset(m.silence)
	}
	return n, err
}

// slowly leaves room on the line for the pictures of the phone.
type slowly struct {
	ctx context.Context
	io.Reader
	limit *rate.Limiter
}

const slice = 16 << 10

func (s slowly) Read(b []byte) (int, error) {
	n, err := s.Reader.Read(b[:min(len(b), slice)])
	if n > 0 {
		if err := s.limit.WaitN(s.ctx, n); err != nil {
			return 0, err
		}
	}
	return n, err
}
