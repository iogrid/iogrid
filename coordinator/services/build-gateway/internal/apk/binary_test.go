package apk

import (
	"encoding/binary"
	"runtime"
	"testing"
	"time"
)

// longText is a manifest of about 1 MB with one long text, and one element whose attributes all have it. As a
// compressed file it is some KB.
func longText(attributes, each, count int) []byte {
	le := binary.LittleEndian
	chunk := func(kind uint16, head, body []byte) []byte {
		b := le.AppendUint16(nil, kind)
		b = le.AppendUint16(b, uint16(8+len(head)))
		b = le.AppendUint32(b, uint32(8+len(head)+len(body)))
		return append(append(b, head...), body...)
	}
	words := func(all ...uint32) (b []byte) {
		for _, w := range all {
			b = le.AppendUint32(b, w)
		}
		return b
	}
	const units = 512 << 10
	text := le.AppendUint16(le.AppendUint16(nil, 0x8000|units>>16), units&0xffff)
	for range units {
		text = le.AppendUint16(text, 0x4e00) // three bytes for Go
	}
	strings := chunk(kindStrings, words(1, 0, 0, 28+4, 0), append(words(0), text...))
	var ids []byte
	e := append(words(nothing, nothing), 20, 0)
	e = le.AppendUint16(e, uint16(each))
	e = append(le.AppendUint16(e, uint16(count)), 0, 0, 0, 0, 0, 0)
	for i := range attributes {
		ids = le.AppendUint32(ids, uint32(0x01010000+i))
		e = append(append(e, words(nothing, uint32(i), 0)...), 8, 0, 0, valueString, 0, 0, 0, 0)
	}
	all := append(strings, chunk(kindIDs, nil, ids)...)
	all = append(all, chunk(kindStart, words(1, nothing), e)...)
	return chunk(kindXML, nil, append(all, chunk(kindEnd, words(1, nothing), words(nothing, nothing))...))
}

// One text can be named any number of times, and one attribute counted 65,535 times. That is no reason to hold it as
// often, or to work on it for minutes: whoever does that takes the service from everybody else.
func TestElementsOfAFileThatNamesOneTextAgainAndAgain(t *testing.T) {
	for name, b := range map[string][]byte{
		"many attributes with one text": longText(100, 20, 100),
		"one attribute counted often":   longText(1, 0, 100),
	} {
		t.Run(name, func(t *testing.T) {
			var before, after runtime.MemStats
			runtime.ReadMemStats(&before)
			from := time.Now()
			err := elements(b, func([]string, string, attributes) {})
			took := time.Since(from)
			runtime.ReadMemStats(&after)
			if used := (after.TotalAlloc - before.TotalAlloc) >> 20; err == nil || used > 150 {
				t.Errorf("a manifest of %d KB used %d MB in %v, and the answer is %v", len(b)>>10, used, took, err)
			}
		})
	}
}
