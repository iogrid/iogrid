package app

import (
	"bufio"
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/netip"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	keyLasts = 2 * time.Minute // a browser that is not running yet may need a while
	quiet    = 3 * time.Minute // a page in the background says a word each minute
)

// door serves the panel to this person's browser, at 127.0.0.1, while somebody looks. Everybody on the computer and every
// website in the browser can knock there, so:
//
//   - the connection must belong to an account that is ours, by what the kernel says. That keeps the other accounts out,
//     also one that has read the key in the list of the processes, or has got the cookie at another port of 127.0.0.1;
//   - the way in is a key that opens once, and then a cookie that no script and no other website gets;
//   - the host must be ours, against a name of somebody else that points here; and who asks must be our own page;
//   - and the other way round: once this has ended, any account can have its port, and the page that is still open would
//     believe it. So the page gets a secret when it opens, and each answer proves for its own question that it knows it.
//     An order with the code of a month comes sealed with it.
type door struct {
	panel  http.Handler
	uid    int
	tables []string // where the kernel lists the connections
	quiet  time.Duration
	closed func() // nobody looks any more

	mu     sync.Mutex
	server *http.Server // nil while it is closed
	host   string
	cookie string
	secret string
	keys   map[string]key
	seen   time.Time
}

// key opens once, and until then. to is where it leads, when that is not the panel.
type key struct {
	until time.Time
	to    string
}

func newDoor(panel http.Handler) *door {
	return &door{panel: panel, uid: os.Getuid(), tables: []string{"/proc/net/tcp", "/proc/net/tcp6"}, quiet: quiet, closed: func() {}}
}

// address is a way in for one browser, once.
func (d *door) address() (string, error) { return d.leadTo("") }

// leadTo is an address that leads on to another one, once, and only who comes from this account. Every account reads
// the command line of a browser, so an address with a secret in it must not stand there.
func (d *door) leadTo(to string) (string, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.server == nil {
		l, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			return "", err
		}
		d.host, d.cookie, d.secret, d.keys = l.Addr().String(), rand.Text(), rand.Text(), map[string]key{}
		d.server = &http.Server{Handler: d, ReadHeaderTimeout: 10 * time.Second, IdleTimeout: time.Minute, ErrorLog: log.New(io.Discard, "", 0)}
		go func(s *http.Server) { _ = s.Serve(ours{l, d}) }(d.server)
		go d.end(d.server)
	}
	d.seen = time.Now()
	word := rand.Text()
	d.keys[word] = key{d.seen.Add(keyLasts), to}
	return "http://" + d.host + "/open/" + word, nil
}

// end closes it when nobody has asked for anything for a while.
func (d *door) end(s *http.Server) {
	for {
		time.Sleep(d.quiet / 10)
		d.mu.Lock()
		isOver := time.Since(d.seen) > d.quiet
		if isOver {
			d.server = nil
			_ = s.Close()
		}
		d.mu.Unlock()
		if isOver {
			d.closed()
			return
		}
	}
}

func (d *door) isOpen() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.server != nil
}

func (d *door) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cross-Origin-Opener-Policy", "same-origin")
	w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
	d.mu.Lock()
	host, cookie, secret, name := d.host, d.cookie, d.secret, "iogrid-vpn-"+d.host[strings.LastIndex(d.host, ":")+1:]
	origin, site := r.Header.Get("Origin"), r.Header.Get("Sec-Fetch-Site")
	isOurs := r.Host == host && (origin == "http://"+host || origin == "" && r.Method == http.MethodGet) &&
		(site == "" || site == "same-origin" || site == "none")
	isKnown := slices.ContainsFunc(r.CookiesNamed(name), func(c *http.Cookie) bool {
		return subtle.ConstantTimeCompare([]byte(c.Value), []byte(cookie)) == 1
	})
	word, isOpening := strings.CutPrefix(r.URL.Path, "/open/")
	isOpening = isOpening && isOurs && r.Method == http.MethodGet
	to := ""
	if isOpening {
		if its := d.keys[word]; time.Now().Before(its.until) {
			isKnown, to = true, its.to
		}
		delete(d.keys, word)
	}
	if isOurs && isKnown {
		d.seen = time.Now()
	}
	d.mu.Unlock()
	switch {
	case !isOurs || !isKnown:
		http.Error(w, "This page belongs to the program ioGrid VPN.\nOpen it with its sign beside the clock, or from the list of your programs.", http.StatusForbidden)
	case isOpening:
		if to == "" {
			to = "/"
			http.SetCookie(w, &http.Cookie{Name: name, Value: cookie, Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode})
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		http.Redirect(w, r, to, http.StatusSeeOther)
	default:
		if question := r.Header.Get("Iogrid-Question"); question != "" {
			proof := hmac.New(sha256.New, []byte(secret))
			_, _ = io.WriteString(proof, question)
			w.Header().Set("Iogrid-Proof", hex.EncodeToString(proof.Sum(nil)))
		}
		if r.Header.Get("Iogrid-Sealed") != "" {
			r.Body = io.NopCloser(bytes.NewReader(unseal(secret, r.Body)))
		}
		d.panel.ServeHTTP(w, r)
		if r.URL.Path == "/" {
			_, _ = fmt.Fprintf(w, "<data id=\"secret\" value=\"%s\" hidden></data>\n", secret)
		}
	}
}

// unseal opens an order that only we may read. nil: it is not sealed with the secret of this page.
func unseal(secret string, body io.Reader) []byte {
	key := sha256.Sum256([]byte(secret))
	b, _ := aes.NewCipher(key[:])
	box, _ := cipher.NewGCM(b)
	all, _ := io.ReadAll(io.LimitReader(body, 1024))
	if len(all) < box.NonceSize() {
		return nil
	}
	line, _ := box.Open(nil, all[:box.NonceSize()], all[box.NonceSize():], nil)
	return line
}

// ours takes connections of our own account only. Nobody else gets one byte.
type ours struct {
	net.Listener
	d *door
}

func (o ours) Accept() (net.Conn, error) {
	for {
		c, err := o.Listener.Accept()
		if err != nil {
			return nil, err
		}
		if who, err := ownerOf(c, o.d.tables); err == nil && who == o.d.uid {
			return c, nil
		}
		_ = c.Close()
	}
}

// ownerOf is the account of the other end of a connection inside this computer.
func ownerOf(c net.Conn, tables []string) (int, error) {
	from, err := netip.ParseAddrPort(c.RemoteAddr().String())
	if err != nil {
		return 0, err
	}
	to, err := netip.ParseAddrPort(c.LocalAddr().String())
	if err != nil {
		return 0, err
	}
	for range 3 { // a list that changes while it is read may leave one out
		for _, file := range tables {
			if who, ok := search(file, from, to); ok {
				return who, nil
			}
		}
	}
	return 0, fmt.Errorf("nobody has the connection from %s", from)
}

// search looks for a connection that stands: "0: 0100007F:A1B2 0100007F:1F90 01 ... 1000 ...", the eighth is the account.
func search(table string, from, to netip.AddrPort) (who int, ok bool) {
	f, err := os.Open(table)
	if err != nil {
		return 0, false
	}
	defer func() { _ = f.Close() }()
	a, b := inTable(from), inTable(to)
	lines := bufio.NewScanner(f)
	for lines.Scan() {
		p := strings.Fields(lines.Text())
		if len(p) > 7 && strings.HasSuffix(p[1], a) && strings.HasSuffix(p[2], b) && p[3] == "01" {
			who, err = strconv.Atoi(p[7])
			return who, err == nil
		}
	}
	return 0, false
}

// inTable is how the kernel writes an address there; in the second table, 0000000000000000FFFF0000 stands before it.
func inTable(a netip.AddrPort) string {
	b := a.Addr().Unmap().As4()
	slices.Reverse(b[:]) // it writes a number of 32 bits, and our processors begin with the small end
	return strings.ToUpper(hex.EncodeToString(b[:])) + fmt.Sprintf(":%04X", a.Port())
}
