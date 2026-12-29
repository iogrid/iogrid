package main

import (
	"bytes"
	"encoding/binary"
	"io"
	"iter"
)

// inOrder is a sound for a program that reads it from its beginning to its end and cannot go back. ffmpeg gets it
// through a pipe, so that it never lies on a disk.
//
// Three forms may have the list of what is in them behind the sound, as a phone writes them: it knows the list only
// when the recording is over. Here the list comes first, and nothing else changes. A sound in another form, or a
// broken one, stays as it is, and ffmpeg says what it thinks of it.
func inOrder(sound []byte) io.Reader {
	for _, form := range []func([]byte) [][]byte{mp4, caf, aiff} {
		if parts := form(sound); parts != nil {
			all := make([]io.Reader, len(parts))
			for i, part := range parts {
				all[i] = bytes.NewReader(part)
			}
			return io.MultiReader(all...)
		}
	}
	return bytes.NewReader(sound)
}

// piece is a part of a file with a name: what is in it stands from inside to end.
type piece struct {
	name              string
	from, inside, end int
}

// boxes are the pieces of an MP4 or a MOV, up to the first one that is broken.
func boxes(b []byte) iter.Seq[piece] {
	return func(yield func(piece) bool) {
		for at := 0; len(b)-at >= 8; {
			size, head := uint64(binary.BigEndian.Uint32(b[at:])), 8
			switch {
			case size == 0: // it goes to the end
				size = uint64(len(b) - at)
			case size == 1 && len(b)-at >= 16:
				size, head = binary.BigEndian.Uint64(b[at+8:]), 16
			}
			if size < uint64(head) || size > uint64(len(b)-at) {
				return
			}
			end := at + int(size)
			if !yield(piece{string(b[at+4 : at+8]), at, at + head, end}) {
				return
			}
			at = end
		}
	}
}

// mp4 puts the list, moov, before the sound, mdat. nil: it is no such file, or it is there already.
func mp4(b []byte) [][]byte {
	var sound, list piece
	for p := range boxes(b) {
		switch {
		case p.name == "mdat" && sound.end == 0:
			sound = p
		case p.name == "moov":
			list = p
		}
		if list.end > 0 {
			break
		}
	}
	if sound.end == 0 || list.end == 0 {
		return nil
	}
	moved := b[list.from:list.end]
	push(b[list.inside:list.end], []string{"trak", "mdia", "minf", "stbl"}, sound.from, list.from, len(moved))
	return [][]byte{b[:sound.from], moved, b[sound.from:list.from], b[list.end:]}
}

// push corrects the list: it says where in the file each part of the sound begins, and those from from to to now
// begin by later. way names the pieces in which the list of the places lies.
func push(b []byte, way []string, from, to, by int) {
	for p := range boxes(b) {
		in := b[p.inside:p.end]
		if len(way) > 0 {
			if p.name == way[0] {
				push(in, way[1:], from, to, by)
			}
			continue
		}
		size := map[string]int{"stco": 4, "co64": 8}[p.name]
		if size == 0 || len(in) < 8 {
			continue
		}
		count := binary.BigEndian.Uint32(in[4:])
		for in = in[8:]; count > 0 && len(in) >= size; count, in = count-1, in[size:] {
			if size == 4 {
				if at := binary.BigEndian.Uint32(in); uint64(at) >= uint64(from) && uint64(at) < uint64(to) {
					binary.BigEndian.PutUint32(in, at+uint32(by))
				}
			} else if at := binary.BigEndian.Uint64(in); at >= uint64(from) && at < uint64(to) {
				binary.BigEndian.PutUint64(in, at+uint64(by))
			}
		}
	}
}

// caf puts the sound of a Core Audio file, data, behind everything else.
func caf(b []byte) [][]byte {
	if len(b) < 8 || string(b[:4]) != "caff" {
		return nil
	}
	return last(b, 8, 12, "data", func(head []byte) uint64 { return binary.BigEndian.Uint64(head[4:]) })
}

// aiff puts the sound of an AIFF, SSND, behind everything else.
func aiff(b []byte) [][]byte {
	if len(b) < 12 || string(b[:4]) != "FORM" || (string(b[8:12]) != "AIFF" && string(b[8:12]) != "AIFC") {
		return nil
	}
	return last(b, 12, 8, "SSND", func(head []byte) uint64 {
		size := uint64(binary.BigEndian.Uint32(head[4:]))
		return size + size%2
	})
}

// last moves the piece with this name to the end. The pieces begin at at, and each has a head of so many bytes, from
// which size reads how much follows. nil: the piece is the last one already, or the pieces do not go up to the end.
func last(b []byte, at, head int, name string, size func(head []byte) uint64) [][]byte {
	from, to := 0, 0
	for at < len(b) {
		if len(b)-at < head {
			return nil
		}
		follows := size(b[at:])
		if follows > uint64(len(b)-at-head) {
			return nil
		}
		end := at + head + int(follows)
		if string(b[at:at+4]) == name && to == 0 {
			from, to = at, end
		}
		at = end
	}
	if to == 0 || to == len(b) {
		return nil
	}
	return [][]byte{b[:from], b[to:], b[from:to]}
}
