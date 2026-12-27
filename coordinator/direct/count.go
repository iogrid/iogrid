package direct

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/binary"
	"encoding/json"
	"strconv"
	"sync"
	"sync/atomic"
	"unicode/utf8"
)

// What is charged by its amount does not pass our service on the direct way. So each end counts by the same
// rule (docs/contracts/direct-v1.md, section 7) and signs what it saw of each call, with the key that our
// service has introduced for this connection. Our service charges what both have signed.

// Statement is what an end says about one call.
type Statement struct {
	Call   uint64 // of this connection, from 1 on
	Units  uint64
	Broken bool // it did not see the end: then the count of the other end is taken
}

// statementBytes is what is signed. The two certificates bind it to this one connection.
func statementBytes(tool, home []byte, s Statement) []byte {
	t, h := sha256.Sum256(tool), sha256.Sum256(home)
	b := append([]byte("iogrid-direct-count-1"), t[:]...)
	b = append(b, h[:]...)
	b = binary.BigEndian.AppendUint64(b, s.Call)
	b = binary.BigEndian.AppendUint64(b, s.Units)
	if s.Broken {
		return append(b, 1)
	}
	return append(b, 0)
}

func (k *Key) sign(tool, home []byte, s Statement) []byte {
	hash := sha256.Sum256(statementBytes(tool, home, s))
	signature, err := ecdsa.SignASN1(rand.Reader, k.cert.PrivateKey.(*ecdsa.PrivateKey), hash[:])
	if err != nil {
		return nil // it never fails with a key that is one
	}
	return signature
}

// Count is a statement as it is sent, signed with this key.
func (k *Key) Count(tool, home []byte, s Statement) Message {
	return Message{Kind: Count, Call: s.Call, Units: s.Units, Broken: s.Broken, Signature: k.sign(tool, home, s)}
}

// Signed says whether the owner of a certificate has signed a statement about the connection of these two.
func Signed(by, tool, home []byte, m Message) (Statement, bool) {
	s := Statement{Call: m.Call, Units: m.Units, Broken: m.Broken}
	cert, err := x509.ParseCertificate(by)
	if err != nil {
		return s, false
	}
	key, ok := cert.PublicKey.(*ecdsa.PublicKey)
	hash := sha256.Sum256(statementBytes(tool, home, s))
	return s, ok && ecdsa.VerifyASN1(key, hash[:], m.Signature)
}

// tally are the statements of this end about one connection.
type tally struct {
	end     *End
	home    []byte // its certificate
	session atomic.Pointer[Session]
	mu      sync.Mutex
	call    uint64
	said    []Message // the last ones, for a link that broke may have lost them
}

const saidAgain = 64

func formatCall(n uint64) string { return strconv.FormatUint(n, 10) }

func (t *tally) next() uint64 {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.call++
	return t.call
}

func (t *tally) saw(s Statement) {
	key := t.end.key
	m := key.Count(key.Cert(), t.home, s)
	t.mu.Lock()
	t.said = append(t.said, m)
	t.said = t.said[max(0, len(t.said)-saidAgain):]
	t.mu.Unlock()
	t.session.Load().say(m)
}

// again says the last ones once more, over a new link. Our service takes each call once.
func (t *tally) again() {
	t.mu.Lock()
	said := append([]Message(nil), t.said...)
	t.mu.Unlock()
	for _, m := range said {
		t.session.Load().say(m)
	}
}

// ChatUnits is what a chat costs: 1 for each 1,000 tokens in and 2 for each 1,000 out that are begun, at
// least 1 (docs/contracts/programs-v1.md, section 7).
func ChatUnits(in, out uint64) uint64 {
	return max(1, begun(in)+2*begun(out))
}

// SpeechUnits is what speech costs: 10 for each 1,000 characters that are begun.
func SpeechUnits(input string) uint64 {
	return max(1, 10*begun(uint64(utf8.RuneCountInString(input)))) //nolint:gosec // it is not negative
}

func begun(n uint64) uint64 { return (n + 999) / 1000 }

// usage reads the tokens out of an answer to a chat while it passes: a whole one, or a stream of events, where
// they come in the last one before the end.
type usage struct {
	stream bool
	line   []byte
	units  uint64
	seen   bool
	done   bool // the stream has said that it is whole
}

// mostOfAnswer is what is kept of an answer at most.
const mostOfAnswer = 8 << 20

func (u *usage) add(b []byte) {
	if !u.stream {
		if len(u.line)+len(b) <= mostOfAnswer {
			u.line = append(u.line, b...)
		}
		return
	}
	for len(b) > 0 {
		end := bytes.IndexByte(b, '\n')
		if end < 0 {
			if len(u.line)+len(b) <= mostOfAnswer {
				u.line = append(u.line, b...)
			}
			return
		}
		u.line = append(u.line, b[:end]...)
		if event, ok := bytes.CutPrefix(u.line, []byte("data:")); ok {
			u.read(event)
		}
		u.line, b = u.line[:0], b[end+1:]
	}
}

func (u *usage) read(raw []byte) {
	if string(bytes.TrimSpace(raw)) == "[DONE]" {
		u.done = true
		return
	}
	var answer struct {
		Usage *struct {
			In  uint64 `json:"prompt_tokens"`
			Out uint64 `json:"completion_tokens"`
		} `json:"usage"`
	}
	if json.Unmarshal(raw, &answer) == nil && answer.Usage != nil {
		u.units, u.seen = ChatUnits(answer.Usage.In, answer.Usage.Out), true
	}
}

// end is what was used, and whether the answer was whole. One that says nothing about it costs the least.
func (u *usage) end() (units uint64, whole bool) {
	if !u.stream {
		u.read(u.line)
	}
	switch {
	case u.seen:
		return u.units, true
	case u.stream && !u.done:
		return 0, false
	}
	return 1, true
}
