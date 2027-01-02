package direct

import (
	"crypto/ed25519"
	"encoding/binary"
	"encoding/hex"
	"strconv"
	"strings"
)

// receiptMark stands before what is signed, so that no other thing that the same key signs is a receipt.
const receiptMark = "iogrid receipt 1\x00"

// Receipt says that everything that was used under the pass jti up to now is amount: contract, section 6. It is empty for
// what is no pass or no amount, and nobody takes an empty one.
func Receipt(jti string, amount int64, key ed25519.PrivateKey) string {
	if !idRe.MatchString(jti) || amount < 0 || len(key) != ed25519.PrivateKeySize {
		return ""
	}
	return "1." + jti + "." + strconv.FormatInt(amount, 10) + "." + b64.EncodeToString(ed25519.Sign(key, receiptBytes(jti, amount)))
}

func receiptBytes(jti string, amount int64) []byte {
	id, _ := hex.DecodeString(jti) // idRe has looked at it
	return binary.BigEndian.AppendUint64(append([]byte(receiptMark), id...), uint64(amount))
}

// ReadReceipt returns what a receipt says when signs, the key in its pass, has signed it. The error is a Refusal. It does
// not know the pass: whether the amount is more than the pass allows is for the caller.
func ReadReceipt(text string, signs [32]byte) (jti string, amount int64, err error) {
	jti, amount, signature, ok := splitReceipt(text)
	if !ok {
		return "", 0, Form
	}
	if !ed25519.Verify(signs[:], receiptBytes(jti, amount), signature) {
		return "", 0, Signature
	}
	return jti, amount, nil
}

// ReceiptOf returns the pass that a receipt says it is for, before anybody knows with which key to check it.
func ReceiptOf(text string) (jti string, err error) {
	jti, _, _, ok := splitReceipt(text)
	if !ok {
		return "", Form
	}
	return jti, nil
}

func splitReceipt(text string) (jti string, amount int64, signature []byte, ok bool) {
	parts := strings.Split(text, ".")
	if len(parts) != 4 || parts[0] != "1" || !idRe.MatchString(parts[1]) {
		return "", 0, nil, false
	}
	amount, err := strconv.ParseInt(parts[2], 10, 64)
	// One way to write each number: no sign and no zero before it.
	if err != nil || amount < 0 || parts[2] != strconv.FormatInt(amount, 10) {
		return "", 0, nil, false
	}
	signature, err = decode(parts[3])
	return parts[1], amount, signature, err == nil && len(signature) == ed25519.SignatureSize
}
