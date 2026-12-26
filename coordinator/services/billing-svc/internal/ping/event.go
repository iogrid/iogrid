package ping

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/ping/wire"
)

// ErrNotFromPing means that nobody with our secret signed this message just now.
var ErrNotFromPing = errors.New("ping: the signature or the time of this message is wrong")

// tolerance is how far the time of a message may be away from now.
const tolerance = 5 * time.Minute

// signed checks a message as the Standard Webhooks specification says, on exactly the bytes
// that arrived. Our file may hold two secrets, and Ping may send two signatures, while one is
// replaced: one match is enough.
func (f files) signed(h http.Header, body []byte, now time.Time) error {
	secrets, err := f.secrets()
	if err != nil {
		return err
	}
	id, sent := h.Get(wire.MessageID), h.Get(wire.MessageTime)
	at, err := strconv.ParseInt(sent, 10, 64)
	if err != nil || id == "" || now.Sub(time.Unix(at, 0)).Abs() > tolerance {
		return ErrNotFromPing
	}
	match := false
	for _, secret := range secrets {
		mac := hmac.New(sha256.New, secret)
		mac.Write([]byte(id + "." + sent + "."))
		mac.Write(body)
		want := []byte("v1," + base64.StdEncoding.EncodeToString(mac.Sum(nil)))
		for _, got := range strings.Fields(h.Get(wire.Signature)) {
			match = match || hmac.Equal([]byte(got), want)
		}
	}
	if !match {
		return ErrNotFromPing
	}
	return nil
}

// about returns the id of the payment that a signed message is about, or "" for a kind of
// message that has none.
func about(body []byte) string {
	var e wire.Event
	if json.Unmarshal(body, &e) != nil || !paymentForm.MatchString(e.Payment.ID) {
		return ""
	}
	return e.Payment.ID
}
