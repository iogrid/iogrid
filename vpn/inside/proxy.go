package inside

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/netip"
	"strconv"
	"sync"
	"time"
)

// Dial opens a connection, for example Net.DialContext.
type Dial func(ctx context.Context, network, address string) (net.Conn, error)

// Proxy serves the programs of this computer on one port: SOCKS5 (RFC 1928, without a password, CONNECT only) and HTTP
// (CONNECT and plain requests, RFC 9110). listener has to be on this computer's own address, because it asks for no
// password.
func Proxy(listener net.Listener, dial Dial) error {
	at, err := netip.ParseAddrPort(listener.Addr().String())
	if err != nil || !at.Addr().IsLoopback() {
		_ = listener.Close()
		return errors.New("the address for the programs of this computer has to be its own, for example 127.0.0.1:1080")
	}
	web := &conns{at: listener.Addr(), all: make(chan net.Conn), closed: make(chan struct{})}
	server := &http.Server{Handler: httpProxy(dial), ReadHeaderTimeout: 30 * time.Second}
	go func() { _ = server.Serve(web) }()
	defer func() { _ = server.Close() }()
	for {
		c, err := listener.Accept()
		if err != nil {
			return err
		}
		go func() {
			b := bufio.NewReader(c)
			_ = c.SetReadDeadline(time.Now().Add(30 * time.Second))
			first, err := b.Peek(1)
			_ = c.SetReadDeadline(time.Time{})
			switch {
			case err != nil:
				_ = c.Close()
			case first[0] == 5:
				socks(&read{c, b}, dial)
			default:
				select {
				case web.all <- &read{c, b}:
				case <-web.closed:
					_ = c.Close()
				}
			}
		}()
	}
}

// read is a connection of which something has been read already.
type read struct {
	net.Conn
	b *bufio.Reader
}

func (r *read) Read(p []byte) (int, error) { return r.b.Read(p) }

func (r *read) CloseWrite() error {
	if c, ok := r.Conn.(interface{ CloseWrite() error }); ok {
		return c.CloseWrite()
	}
	return r.Close()
}

type conns struct {
	at     net.Addr
	all    chan net.Conn
	closed chan struct{}
	once   sync.Once
}

func (c *conns) Accept() (net.Conn, error) {
	select {
	case one := <-c.all:
		return one, nil
	case <-c.closed:
		return nil, net.ErrClosed
	}
}

func (c *conns) Close() error {
	c.once.Do(func() { close(c.closed) })
	return nil
}

func (c *conns) Addr() net.Addr { return c.at }

func socks(c net.Conn, dial Dial) {
	defer func() { _ = c.Close() }()
	_ = c.SetDeadline(time.Now().Add(30 * time.Second))
	head := make([]byte, 256)
	if _, err := io.ReadFull(c, head[:2]); err != nil {
		return
	}
	if _, err := io.ReadFull(c, head[2:2+int(head[1])]); err != nil {
		return
	}
	none := byte(0xff)
	for _, way := range head[2 : 2+int(head[1])] {
		if way == 0 {
			none = 0
		}
	}
	if _, err := c.Write([]byte{5, none}); err != nil || none != 0 {
		return
	}
	if _, err := io.ReadFull(c, head[:4]); err != nil {
		return
	}
	answer := func(code byte) { _, _ = c.Write([]byte{5, code, 0, 1, 0, 0, 0, 0, 0, 0}) }
	command, kind := head[1], head[3]
	var host string
	switch kind {
	case 1, 4:
		size := 4
		if kind == 4 {
			size = 16
		}
		if _, err := io.ReadFull(c, head[:size]); err != nil {
			return
		}
		ip, _ := netip.AddrFromSlice(head[:size])
		host = ip.String()
	case 3:
		if _, err := io.ReadFull(c, head[:1]); err != nil {
			return
		}
		size := int(head[0])
		if _, err := io.ReadFull(c, head[:size]); err != nil {
			return
		}
		host = string(head[:size])
	default:
		answer(8) // no such kind of address
		return
	}
	if _, err := io.ReadFull(c, head[:2]); err != nil {
		return
	}
	port := binary.BigEndian.Uint16(head)
	if command != 1 {
		answer(7) // no such command
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	to, err := dial(ctx, "tcp", net.JoinHostPort(host, strconv.Itoa(int(port))))
	if err != nil {
		answer(5) // refused
		return
	}
	answer(0)
	_ = c.SetDeadline(time.Time{})
	both(c, to)
}

// both passes on what comes from each side until both have ended.
func both(a, b net.Conn) {
	defer func() { _ = a.Close(); _ = b.Close() }()
	done := make(chan struct{})
	one := func(to, from net.Conn) {
		_, err := io.CopyBuffer(onlyWriter{to}, onlyReader{from}, make([]byte, 64<<10))
		if half, ok := to.(interface{ CloseWrite() error }); ok && err == nil {
			_ = half.CloseWrite()
		} else {
			_ = to.Close()
			_ = from.Close()
		}
		done <- struct{}{}
	}
	go one(a, b)
	go one(b, a)
	<-done
	<-done
}

type (
	onlyWriter struct{ io.Writer }
	onlyReader struct{ io.Reader }
)

func httpProxy(dial Dial) http.Handler {
	// A failed site gives an answer that a browser shows; nothing about it is written down.
	failed := func(w http.ResponseWriter, _ *http.Request, _ error) {
		http.Error(w, "The site does not answer through the computer at home.", http.StatusBadGateway)
	}
	plain := &httputil.ReverseProxy{
		Rewrite:      func(*httputil.ProxyRequest) {},
		Transport:    &http.Transport{DialContext: dial, MaxIdleConnsPerHost: 8, IdleConnTimeout: time.Minute, DisableCompression: true},
		ErrorHandler: failed,
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodConnect {
			if !r.URL.IsAbs() || r.URL.Scheme != "http" {
				http.Error(w, "This is a proxy for the programs of this computer.", http.StatusBadRequest)
				return
			}
			// A site may answer while the request is still coming. Without this the rest of the request would be thrown away
			// as soon as the answer begins.
			if err := http.NewResponseController(w).EnableFullDuplex(); err != nil {
				failed(w, r, err)
				return
			}
			plain.ServeHTTP(w, r)
			return
		}
		to, err := dial(r.Context(), "tcp", r.Host)
		if err != nil {
			failed(w, r, err)
			return
		}
		c, b, err := http.NewResponseController(w).Hijack()
		if err != nil {
			_ = to.Close()
			failed(w, r, err)
			return
		}
		if _, err := io.WriteString(c, "HTTP/1.1 200 OK\r\n\r\n"); err != nil {
			_ = c.Close()
			_ = to.Close()
			return
		}
		both(&read{c, b.Reader}, to)
	})
}
