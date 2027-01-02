package server

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"log/slog"

	"github.com/google/uuid"
)

var thisRun = func() []byte {
	key := make([]byte, 32)
	_, _ = rand.Read(key) // it never fails
	return key
}()

// someone is a customer in the log: the same few letters as long as this pod runs, so that his lines can be read together,
// and nothing that leads to him later. Who uses the VPN is made from his number, and nobody knows how long logs are kept.
func someone(customer uuid.UUID) slog.Attr {
	sum := hmac.New(sha256.New, thisRun)
	_, _ = sum.Write(customer[:])
	return slog.String("customer", hex.EncodeToString(sum.Sum(nil)[:4]))
}
