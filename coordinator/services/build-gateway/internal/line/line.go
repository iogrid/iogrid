// Package line is ioGrid's end of the connection that a computer opens outwards to us, so that requests can
// reach a program on it (docs/adr/0015, docs/contracts/line-v1.md). This file has its words, which the tests
// of both ends read from docs/contracts/line-v1/vectors.json, and what the doors for customers need of it.
package line

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
)

const (
	// Path is where a computer comes to, at the host that it knows for its other calls.
	Path = "/v1/line"
	// Protocol is the subprotocol of the WebSocket. Another way to talk gets another name.
	Protocol = "iogrid-line-1"

	// HelloWithin is what a computer has for its first message.
	HelloWithin = 5 * time.Second
	// SignEvery is how often each end says that it is there, and GoneAfter how long nothing may come.
	SignEvery = 2 * time.Second
	GoneAfter = 6 * time.Second
	// MoveWithin is how long a line that is to move still serves the requests that are open on it.
	MoveWithin = 30 * time.Second

	// MaxText is the most bytes of a text message, MaxBinary of a binary one.
	MaxText   = 4 << 10
	MaxBinary = 64 << 10
)

// The kinds of a text message.
const (
	Hello   = "hello"   // the computer, first
	Welcome = "welcome" // we, as the answer
	Alive   = "alive"   // both
	Move    = "move"    // we: open a second line now, this one ends
	Bye     = "bye"     // we: the last message
)

// Why a line ends.
const (
	// ByeReplaced: a line with a higher number is there. Who gets it on his newest line stays away.
	ByeReplaced = "replaced"
	// ByeKey: the key was used before, or is of nobody. The computer comes again at once without one.
	ByeKey = "key"
	// ByeWords: the computer has sent something that this version of the line does not have.
	ByeWords = "words"
)

// Message is one text message. Binary messages are the bytes of one HTTP/2 connection and no matter of it.
type Message struct {
	Kind string `json:"t"`
	// Version of the program on the computer, in hello.
	Version string `json:"version,omitempty"`
	// Key: in welcome what the computer comes back with, once; in hello the one from the last welcome.
	Key string `json:"key,omitempty"`
	// Number of the line, in welcome. For one computer it only grows.
	Number uint64 `json:"number,omitempty"`
	Why    string `json:"why,omitempty"`
	// Help, in hello: the computer helps its own person with signing in, and this is its place.
	Help Place `json:"help,omitempty"`
	// HelpOthers, in hello: it helps other people too (docs/contracts/sign-in-help-find-v1.md).
	HelpOthers Yes `json:"help_others,omitempty"`
}

// Yes is true for `true` alone. Anything else is a no, and no reason to end a line.
type Yes bool

func (y *Yes) UnmarshalJSON(raw []byte) error {
	*y = string(raw) == "true"
	return nil
}

// Place names a computer to an iPhone that its person has let in there, and says nothing about it
// (docs/contracts/sign-in-help-v1.md). It is known here while the line stands, and stands in no log.
type Place string

// UnmarshalJSON takes anything but 32 lower hex digits for no place: it is no reason to end a line that carries
// the requests of customers.
func (p *Place) UnmarshalJSON(raw []byte) error {
	var s string
	if json.Unmarshal(raw, &s) != nil || len(s) != 32 || strings.Trim(s, "0123456789abcdef") != "" {
		s = ""
	}
	*p = Place(s)
	return nil
}

// Read takes a text message apart. Fields that it does not know are left out, a kind that it does not know is
// an error: neither end sends one that the other has not named.
func Read(raw []byte) (Message, error) {
	var m Message
	if len(raw) > MaxText {
		return m, fmt.Errorf("line: a message of %d bytes", len(raw))
	}
	if err := json.Unmarshal(raw, &m); err != nil {
		return m, fmt.Errorf("line: %w", err)
	}
	ok := false
	switch m.Kind {
	case Hello:
		ok = m.Version != "" && (m.Key == "" || len(m.Key) == keyLetters)
	case Welcome:
		ok = m.Number > 0 && len(m.Key) == keyLetters
	case Alive, Move:
		ok = true
	case Bye:
		ok = m.Why != ""
	}
	if !ok {
		return m, errors.New("line: a message that is not in the contract")
	}
	return m, nil
}

// keyLetters is the length of a key: 256 random bits in base64url without its end.
const keyLetters = 43

// ErrGone says that the computer cannot be reached now, or was lost while it answered. Nobody repeats the
// request by himself: it may have done something.
var ErrGone = errors.New("line: the computer is gone")

// Lines are the computers that are connected. The server of the line has them, the doors use them.
type Lines interface {
	// Do sends one request to a run on a computer and returns as soon as the answer begins. The path of the
	// request is what the customer's program gets. A body that is read to its end or closed frees the place.
	Do(ctx context.Context, providerID, runID string, r *http.Request) (*http.Response, error)
	// Alive says whether a computer has given a sign of life in the last GoneAfter.
	Alive(providerID string) bool
	// Await says whether one of these computers is there, and waits for them when this pod is new.
	Await(ctx context.Context, providerIDs ...string) bool
	// Helps says whether a computer has this place.
	Helps(place string) bool
	// ForOthers returns the places of the computers whose owners let other people in too, in no order. One that an
	// administrator has stopped is not among them, and Help does not reach it.
	ForOthers() []string
	// Help sends one question of an iPhone, "join", "ask" or "let-in", to the computer that has this place, and returns as
	// soon as the answer begins. The answer has to be read to its end or closed.
	Help(ctx context.Context, place, what string, question []byte) (*http.Response, error)
}

// RunPath is the path on the line for a path of a run.
func RunPath(runID, path string) string { return "/v1/runs/" + runID + "/http" + path }

// HelpPath is the path on the line for a question for help with signing in.
func HelpPath(place, what string) string { return "/v1/help/" + place + "/" + what }
