package vpndirect

import (
	"bytes"
	"encoding/binary"
	"net/http"
	"net/netip"
	"sync/atomic"
)

// seen is what has come to our server in binary messages: sealed words of the two ends, and anything else. It looks at the
// lines themselves, so it does not depend on what our server makes of them.
type seen struct{ words, others atomic.Int64 }

// take counts the packets of one message (vpn-way-v1, section 3).
func (s *seen) take(message []byte) {
	if len(message) < 4 {
		s.others.Add(1)
		return
	}
	for rest := message[4:]; len(rest) > 0; {
		size := len(rest)
		if size >= 2 {
			size = min(size, 2+int(binary.BigEndian.Uint16(rest)))
		}
		if size > 6 && bytes.HasPrefix(rest[2:], []byte("iog1")) {
			s.words.Add(1)
		} else {
			s.others.Add(1)
		}
		rest = rest[size:]
	}
}

// listener reads what one end sends on its line (RFC 6455, section 5.2).
type listener struct {
	to      *seen
	b       []byte
	message []byte
}

func (l *listener) hears(b []byte) {
	l.b = append(l.b, b...)
	for len(l.b) >= 6 {
		if bytes.HasPrefix(l.b, []byte("GET ")) {
			_, rest, isWhole := bytes.Cut(l.b, []byte("\r\n\r\n"))
			if !isWhole {
				return
			}
			l.b = rest
			continue
		}
		at, size := 2, int(l.b[1]&127)
		switch size {
		case 126:
			at, size = 4, int(binary.BigEndian.Uint16(l.b[2:]))
		case 127:
			if len(l.b) < 10 {
				return
			}
			at, size = 10, int(binary.BigEndian.Uint64(l.b[2:]))
		}
		if len(l.b) < at+4+size {
			return
		}
		mask, data := l.b[at:at+4], l.b[at+4:at+4+size]
		if kind := l.b[0]; kind&15 == 0 || kind&15 == 2 {
			for i, one := range data {
				l.message = append(l.message, one^mask[i%4])
			}
			if kind&128 != 0 {
				l.to.take(l.message)
				l.message = nil
			}
		}
		l.b = l.b[at+4+size:]
	}
}

// outer is the address that the internet sees of whoever is in this network.
func (n *network) outer() netip.Addr {
	if len(n.routers) == 0 {
		return n.v4
	}
	return n.routers[len(n.routers)-1].outer
}

func (p *phone) outer() netip.Addr { return p.network().outer() }

// comesFrom: who shows this credential comes from there.
func (s *scene) comesFrom(credential string, outer func() netip.Addr) {
	s.edge.Store("Bearer "+credential, outer)
}

// before is what stands in front of our server: it writes down which address it has seen.
func (s *scene) before(server http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		from := "203.0.113.1"
		if outer, ok := s.edge.Load(req.Header.Get("Authorization")); ok {
			from = outer.(func() netip.Addr)().String()
		}
		req.Header.Set("X-Forwarded-For", from)
		server.ServeHTTP(w, req)
	})
}
