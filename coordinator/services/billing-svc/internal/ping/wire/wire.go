// Package wire holds the fields that we send to Ping's payment service and read from it, and
// no others. The client and the stand-in of the tests share them. A pointer stands where the
// absence of a field must not be taken for false, 0 or an empty list.
//
// The interface is a draft of Ping's and may change. What changes there changes here and in
// package ping, and nowhere else.
package wire

import (
	"encoding/json"
	"time"
)

// Paths of the calls. {id} is the one of a payment.
const (
	Payments  = "/v1/payments"
	Payment1  = "/v1/payments/{id}"
	Cancel    = "/v1/payments/{id}/cancel"
	EventKeys = "/v1/event-keys"
)

// The headers beside the usual ones. The last three come with a signed message.
const (
	IdempotencyKey = "Idempotency-Key"
	MessageID      = "webhook-id"
	MessageTime    = "webhook-timestamp"
	Signature      = "webhook-signature"
)

// The names in the query of a list.
const (
	ChangedFrom   = "changedFrom"
	ChangedBefore = "changedBefore"
	Cursor        = "cursor"
)

// KeySet says who signs the messages to one merchant: his name at Ping, and the public keys,
// the newest one first.
type KeySet struct {
	EndpointID string   `json:"endpointId"`
	Keys       []string `json:"keys"`
}

// Order asks for a payment.
type Order struct {
	MerchantReference string `json:"merchantReference"`
	Description       string `json:"description"`
	Quantity          int    `json:"quantity"`
	Price             Price  `json:"price"`
	ExpiresInSeconds  int    `json:"expiresInSeconds"`
	ReturnURL         string `json:"returnUrl"`
	BuyerLabel        string `json:"buyerLabel"`
}

// Price is the one price that we name for a unit. How somebody pays it is Ping's business, so
// no way to pay stands anywhere in our code. This field is newer than the others, and its last
// form comes from Ping.
type Price struct {
	Currency      string `json:"currency"`
	ListUnitMinor int64  `json:"listUnitMinor"`
	UnitMinor     int64  `json:"unitMinor"`
}

type Payment struct {
	ID                string       `json:"id"`
	Environment       string       `json:"environment"`
	MerchantReference string       `json:"merchantReference"`
	Status            string       `json:"status"`
	Quantity          int          `json:"quantity"`
	CheckoutURL       string       `json:"checkoutUrl"`
	PayTo             *string      `json:"payTo"`
	ChangedAt         *time.Time   `json:"changedAt"`
	ExpiresAt         *time.Time   `json:"expiresAt"`
	Receipts          *[]Receipt   `json:"receipts"`
	Unmatched         *[]Unmatched `json:"unmatched"`
}

// Money is what a receipt and money that pays for nothing have in common.
type Money struct {
	ID                string     `json:"id"`
	PayerAddress      *string    `json:"payerAddress"`
	PayerCheck        *string    `json:"payerCheck"`
	ReceivedAt        *time.Time `json:"receivedAt"`
	ExternalReference string     `json:"externalReference"`
	Simulated         *bool      `json:"simulated"`
}

type Receipt struct {
	Money
	Kind             string `json:"kind"`
	Method           string `json:"method"`
	Currency         string `json:"currency"`
	Quantity         int    `json:"quantity"`
	UnitMinor        int64  `json:"unitMinor"`
	PaidMinor        int64  `json:"paidMinor"`
	RefundedQuantity *int   `json:"refundedQuantity"`
}

type Unmatched struct {
	Money
	Token         string `json:"token"`
	TokenDecimals *int   `json:"tokenDecimals"`
	TokenAmount   string `json:"tokenAmount"`
}

// Page is one of a list. Each payment is read by itself, so that one that we cannot read
// hides no other. NextCursor is null at the end, which is something else than not there.
type Page struct {
	Payments   *[]json.RawMessage `json:"payments"`
	NextCursor json.RawMessage    `json:"nextCursor"`
}

// Event is a signed message. We read what it is about and nothing else.
type Event struct {
	Payment struct {
		ID string `json:"id"`
	} `json:"payment"`
}

// Failure is the body of a refusal.
type Failure struct {
	Error struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}
