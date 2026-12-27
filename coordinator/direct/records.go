package direct

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
)

// Both ways over our service carry records: one byte that says what it is, two bytes with its length, and the
// record itself. In a binary message of the WebSocket the first byte is the slot of the home, and each record
// is a packet of QUIC. On the line to a home it is one of these two.
const (
	RecordText   byte = 0
	RecordPacket byte = 1
)

const recordHead = 3

var errRecord = errors.New("direct: a record that is broken")

// AppendRecord puts a record behind what is there.
func AppendRecord(to []byte, first byte, record []byte) []byte {
	to = append(to, first)
	to = binary.BigEndian.AppendUint16(to, uint16(len(record))) //nolint:gosec // both callers keep it below 64 KiB
	return append(to, record...)
}

// CutRecord takes the first record off.
func CutRecord(from []byte) (first byte, record, rest []byte, err error) {
	if len(from) < recordHead {
		return 0, nil, nil, errRecord
	}
	end := recordHead + int(binary.BigEndian.Uint16(from[1:]))
	if len(from) < end {
		return 0, nil, nil, errRecord
	}
	return from[0], from[recordHead:end:end], from[end:], nil
}

// ReadRecord reads one record of the line from a stream into buf, which has to have room for the largest.
func ReadRecord(from io.Reader, buf []byte) (first byte, record []byte, err error) {
	head := buf[:recordHead]
	if _, err := io.ReadFull(from, head); err != nil {
		return 0, nil, err
	}
	first, length := head[0], int(binary.BigEndian.Uint16(head[1:]))
	if first > RecordPacket || length > len(buf) {
		return 0, nil, fmt.Errorf("%w: kind %d, %d bytes", errRecord, first, length)
	}
	if _, err := io.ReadFull(from, buf[:length]); err != nil {
		return 0, nil, err
	}
	return first, buf[:length], nil
}

// Waiting are packets, each as a record, that wait for their turn over our service. What does not fit is
// dropped, as a router does: QUIC sends it again and sends slower. So a slow way never holds up the others.
type Waiting chan []byte

// packetsWaiting is a third of a megabyte: 30 ms at 100 Mbit/s.
const packetsWaiting = 256

// NewWaiting makes room for them.
func NewWaiting() Waiting { return make(Waiting, packetsWaiting) }

// Put leaves a record, which nobody may change afterwards, or drops it.
func (w Waiting) Put(record []byte) {
	select {
	case w <- record:
	default:
	}
}

// batch is how much goes into one write when much is waiting.
const batch = 32 << 10

// Drain puts the first record and what else is waiting behind buf.
func (w Waiting) Drain(buf, first []byte) []byte {
	buf = append(buf, first...)
	for len(buf) < batch {
		select {
		case more := <-w:
			buf = append(buf, more...)
		default:
			return buf
		}
	}
	return buf
}
