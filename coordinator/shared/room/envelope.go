package room

import (
	"bytes"
	"crypto/ecdh"
	"crypto/hpke"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
)

// The three kinds of envelopes: contract, section 6. The key of an order has one of its own. Otherwise somebody
// on the way could bring it to the room as content, and a program may print its content.
const (
	markRoom  = "IOGRIDR1"
	markKey   = "IOGRIDK1"
	markOrder = "IOGRIDO1"
	infoRoom  = "iogrid envelope 1 room\x00"
	infoKey   = "iogrid envelope 1 key\x00"
	infoOrder = "iogrid envelope 1 order\x00"

	// pieceSize is how much content one piece holds.
	pieceSize = 16384
	more      = 0 // the additional data of a piece that another one follows
	last      = 1
)

// Close writes an envelope with this content. It opens only in the room of this pass, which must have come
// out of Check.
//
// An envelope does not say who closed it, so what works together belongs into one.
func (p Pass) Close(to io.Writer, content io.Reader) error {
	return p.close(to, content, markRoom, infoRoom)
}

func (p Pass) close(to io.Writer, content io.Reader, mark, info string) error {
	if p.text == "" {
		return errors.New("room: nothing is closed for a pass that was not checked")
	}
	sum := sha256.Sum256([]byte(p.text))
	return closeFor(to, content, mark, info+p.Run, sum[:], p.Room)
}

// NewOrderKey makes the pair of keys of an order, for content that is closed before anybody knows the
// computer. Whoever has the private half can read it: contract, section 8.
func NewOrderKey() (private, public []byte, err error) {
	key, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return nil, nil, err
	}
	return key.Bytes(), key.PublicKey().Bytes(), nil
}

// CloseForOrder writes an envelope with this content for the key of an order.
func CloseForOrder(to io.Writer, content io.Reader, order string, public []byte) error {
	if !idRe.MatchString(order) {
		return errors.New("room: this is no id of an order")
	}
	return closeFor(to, content, markOrder, infoOrder+order, public, public)
}

// orderKey is what the room gets, to open what was closed for the order.
type orderKey struct {
	Order string `json:"order"`
	Key   string `json:"key"`
}

// HandOver closes the private key of the order for the room of this pass. It is for whoever keeps that key.
func (p Pass) HandOver(to io.Writer, private []byte) error {
	if len(private) != keySize {
		return errors.New("room: this is no private key of an order")
	}
	raw, err := json.Marshal(orderKey{Order: p.Order, Key: b64.EncodeToString(private)})
	if err != nil {
		return err
	}
	return p.close(to, bytes.NewReader(raw), markKey, infoKey)
}

func closeFor(to io.Writer, content io.Reader, mark, info string, which, public []byte) error {
	key, err := hpke.DHKEM(ecdh.X25519()).NewPublicKey(public)
	if err != nil {
		return fmt.Errorf("room: the public key: %w", err)
	}
	enc, sender, err := hpke.NewSender(key, hpke.HKDFSHA256(), hpke.AES256GCM(), slices.Concat([]byte(info), which))
	if err != nil {
		return fmt.Errorf("room: the public key: %w", err)
	}
	if _, err := to.Write(slices.Concat([]byte(mark), which, enc)); err != nil {
		return err
	}
	this, next := make([]byte, pieceSize), make([]byte, pieceSize)
	n, err := fill(content, this)
	if err != nil {
		return err
	}
	for {
		following, err := fill(content, next)
		if err != nil {
			return err
		}
		place := []byte{more}
		if following == 0 {
			place[0] = last
		}
		piece, err := sender.Seal(place, this[:n])
		if err != nil {
			return fmt.Errorf("room: %w", err)
		}
		if _, err := to.Write(piece); err != nil {
			return err
		}
		if following == 0 {
			return nil
		}
		this, next, n = next, this, following
	}
}

// fill reads until buf is full or the content has ended. It tells the end from a reader that was cut, which
// io.ReadFull does not: both are io.ErrUnexpectedEOF there, and half a file would be closed as a whole one.
func fill(from io.Reader, buf []byte) (n int, err error) {
	for n < len(buf) && err == nil {
		var m int
		m, err = from.Read(buf[n:])
		n += m
	}
	if err == io.EOF {
		err = nil
	}
	return n, err
}
