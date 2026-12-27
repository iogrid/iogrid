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
// service has introduced for this connection. Our service charges the smaller of the two, and nothing for a call
// that only one of them has signed.

// Statement is what an end says about one call.
type Statement struct {
	Call  uint64 // of this connection, from 1 on
	Units uint64 // a call that brought nothing is not signed
}

// statementBytes is what is signed. The two certificates bind it to this one connection.
func statementBytes(tool, home []byte, s Statement) []byte {
	t, h := sha256.Sum256(tool), sha256.Sum256(home)
	b := append([]byte("iogrid-direct-count-1"), t[:]...)
	b = append(b, h[:]...)
	b = binary.BigEndian.AppendUint64(b, s.Call)
	return binary.BigEndian.AppendUint64(b, s.Units)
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
	return Message{Kind: Count, Call: s.Call, Units: s.Units, Signature: k.sign(tool, home, s)}
}

// Signed says whether the owner of a certificate has signed a statement about the connection of these two.
func Signed(by, tool, home []byte, m Message) (Statement, bool) {
	s := Statement{Call: m.Call, Units: m.Units}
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

// saw signs what a call has used, if it has used something.
func (t *tally) saw(s Statement) {
	if s.Units == 0 {
		return
	}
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

// ofItsForm are tokens that a model puts around the messages.
const ofItsForm = 500

// question is what is known of a chat before its answer. Both ends know the same, so an answer that names more
// than its question can have used costs no more than that.
type question struct {
	letters uint64 // its bytes: more than it has tokens
	tokens  uint64 // how many the answer may have
}

func (q question) units(in, out uint64) uint64 {
	return ChatUnits(min(in, q.letters+ofItsForm), min(out, q.tokens))
}

// left is what a stream has used that did not say it: what was read, by the usual four letters to a token, and
// the pieces that came.
func (q question) left(pieces uint64) uint64 { return ChatUnits(q.letters/4, pieces) }

// usage reads the tokens out of an answer to a chat while it passes: a whole one, or a stream of events, where
// they come in the last one before the end.
type usage struct {
	question
	stream bool
	line   []byte
	units  uint64
	seen   bool
	done   bool   // the stream has said that it is whole
	pieces uint64 // events with a piece of the answer
}

// mostOfAnswer is what is kept of an answer at most. The home gives no longer one.
const mostOfAnswer = 8 << 20

func (u *usage) add(b []byte) {
	for u.stream {
		end := bytes.IndexByte(b, '\n')
		if end < 0 {
			break
		}
		u.keep(b[:end])
		if event, ok := bytes.CutPrefix(u.line, []byte("data:")); ok {
			u.read(event)
		}
		u.line, b = u.line[:0], b[end+1:]
	}
	u.keep(b)
}

func (u *usage) keep(b []byte) {
	if len(u.line)+len(b) <= mostOfAnswer {
		u.line = append(u.line, b...)
	}
}

func (u *usage) read(raw []byte) {
	if string(bytes.TrimSpace(raw)) == "[DONE]" {
		u.done = true
		return
	}
	var answer struct {
		Choices []json.RawMessage `json:"choices"`
		Usage   *struct {
			In  uint64 `json:"prompt_tokens"`
			Out uint64 `json:"completion_tokens"`
		} `json:"usage"`
	}
	if json.Unmarshal(raw, &answer) != nil {
		return
	}
	if len(answer.Choices) > 0 {
		u.pieces++
	}
	if answer.Usage != nil {
		u.units, u.seen = u.question.units(answer.Usage.In, answer.Usage.Out), true
	}
}

// used is what was used until now. ended: the answer has come to its end. One that then is not whole, or does not
// say what it has used, broke off at the home and costs nothing.
func (u *usage) used(ended bool) uint64 {
	if ended && !u.stream {
		u.read(u.line)
	}
	switch {
	case ended && (u.stream && !u.done || !u.stream && !u.seen):
		return 0
	case u.seen:
		return u.units
	}
	return u.left(u.pieces)
}
