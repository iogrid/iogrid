package notice

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/iogrid/iogrid/coordinator/shared/mail"
)

// Type is a kind of notice of our own, as the service takes it: its words, and what each value in them
// must look like. The service refuses a value that looks different, so nobody can write another mail
// with it.
type Type struct {
	Credential      bool            `json:"credential,omitempty"`
	DefaultLanguage string          `json:"defaultLanguage"`
	Values          map[string]Rule `json:"values,omitempty"`
	Texts           map[string]Text `json:"texts"` // by language
}

// Rule is for one value.
type Rule struct {
	Type    string   `json:"type"` // string, integer or link
	Pattern string   `json:"pattern,omitempty"`
	Minimum *int64   `json:"minimum,omitempty"`
	Maximum *int64   `json:"maximum,omitempty"`
	Hosts   []string `json:"hosts,omitempty"` // that a link may go to
}

// Text is one language of a Type.
type Text struct {
	Subject string `json:"subject"`
	Text    string `json:"text"`
}

// Notice is one mail to one person.
type Notice struct {
	Type   string
	To     string
	Values map[string]any
	// Key names this notice. However often it is sent, the service makes one mail of it, as long as it
	// remembers the key: 24 hours.
	Key  string
	Ends time.Time // after that the service does not send it any more; at most 7 days from now
}

// State is what the service says of a notice.
type State string

const (
	Sent    State = "sent"
	Waits   State = "waits"   // the service has it and has not sent it yet
	Refused State = "refused" // nobody gets it, for good
	Late    State = "late"    // it could not be sent before its end
)

// Became is what became of a notice until now. The words are the service's, for the log.
type Became struct {
	State      State
	ID, Reason string
}

// Why there is no such word. No error has the address or a value in it.
var (
	// ErrNoTypes: this service knows its own notices only. A later version of it takes ours.
	ErrNoTypes = errors.New("notice: the notification service takes no types of ours yet")
	// ErrUnknownType: it does not know this one, or not any more.
	ErrUnknownType = errors.New("notice: the notification service does not know this type")
	// ErrNoMailbox: the address is none that it writes to.
	ErrNoMailbox = errors.New("notice: the notification service does not take this address")
	// ErrNotThere: it says that it has no notice of this key, so no try has brought one.
	ErrNotThere = errors.New("notice: the notification service does not have this notice")
	// ErrNotAsked: this try has left nothing there. What an earlier one has done it does not say.
	ErrNotAsked = errors.New("notice: the notification service was not asked")
	// ErrOther: it had another notice of this key before, and does not say what became of that.
	ErrOther = errors.New("notice: the notification service has another notice of this key")
)

// Send hands over a notice, once. After an error that is neither ErrNotThere nor ErrNotAsked nobody knows whether the
// service has it: send the same one again and it says so.
func (c *Client) Send(ctx context.Context, n Notice) (Became, error) {
	_, to := mail.Forms(n.To) // the service takes no letters outside ASCII, and a domain has a form without
	body, err := json.Marshal(map[string]any{
		"notice":    n.Type,
		"to":        map[string]string{"mail": to},
		"language":  "en",
		"values":    n.Values,
		"expiresAt": n.Ends.UTC().Format(time.RFC3339),
	})
	if err != nil {
		return Became{}, fmt.Errorf("%w: a value is none", ErrNotAsked)
	}
	got, err := c.once(ctx, http.MethodPost, "notices", n.Key, body)
	if err != nil {
		return Became{}, err
	}
	switch got.status {
	case http.StatusAccepted, http.StatusOK:
		return got.became()
	case http.StatusUnprocessableEntity:
		// The service looks for the key first, so with these words there is none.
		err = ErrNotThere
		switch got.Error {
		case "unknown-notice":
			err = fmt.Errorf("%w: %w", ErrNotThere, ErrUnknownType)
		case "invalid-recipient":
			err = fmt.Errorf("%w: %w", ErrNotThere, ErrNoMailbox)
		}
	case http.StatusTooManyRequests:
		err = ErrNotThere
	case http.StatusConflict:
		err = ErrOther
	case http.StatusUnauthorized, http.StatusForbidden:
		err = ErrNotAsked
	default:
		return Became{}, got.unexpected()
	}
	return Became{}, fmt.Errorf("%w: %w", err, got.unexpected())
}

func (a answer) became() (Became, error) {
	b := Became{ID: word(a.ID)}
	switch a.State {
	case "sent", "delivered":
		b.State = Sent
	case "queued":
		b.State = Waits
	case "failed":
		b.State, b.Reason = Refused, word(a.Reason)
		if a.Reason == "expired" {
			b.State = Late
		}
	default:
		return b, fmt.Errorf("notice: the notification service says %s of a notice", word(a.State))
	}
	return b, nil
}

// Register gives the service a type of ours, or its next version. The same one again changes nothing.
func (c *Client) Register(ctx context.Context, name string, t Type) error {
	return c.register(ctx, "notice-types/"+name, t)
}

// Call sets the name of the sender that stands in our mails.
func (c *Client) Call(ctx context.Context, name string) error {
	return c.register(ctx, "caller", map[string]string{"displayName": name})
}

func (c *Client) register(ctx context.Context, path string, what any) error {
	body, err := json.Marshal(what)
	if err != nil {
		return err
	}
	// The same once more only confirms it, and somebody may be waiting for a code.
	got, err := c.twice(ctx, http.MethodPut, path, "", body)
	switch {
	case err != nil:
		return err
	case (got.status == http.StatusNotFound || got.status == http.StatusMethodNotAllowed) && got.Error == "": // no word of the service: it has no such route
		return ErrNoTypes
	case got.status != http.StatusNoContent:
		// It names the field that is wrong, and nothing of a person is in a type.
		return fmt.Errorf("%w for %s: %.200q", got.unexpected(), path, got.Message)
	}
	return nil
}

// Crockford's letters, of which a ULID is made.
const letters = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"

// KeyOf makes the ULID that has the same 128 bits as an id.
func KeyOf(id [16]byte) string {
	high, low := binary.BigEndian.Uint64(id[:8]), binary.BigEndian.Uint64(id[8:])
	key := make([]byte, 26)
	for i := len(key) - 1; i >= 0; i-- {
		key[i] = letters[low&31]
		low, high = low>>5|high<<59, high>>5
	}
	return string(key)
}
