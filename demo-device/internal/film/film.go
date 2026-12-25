// Package film writes a film: an MP4 file with one stream of H.264 (ISO/IEC 14496-12 and -15). Each picture has its own length, so an
// hour in which nothing moves is one picture.
package film

import (
	"bytes"
	"encoding/binary"
	"errors"
	"os"
	"time"
)

const clock = 90_000 // a second, as the file counts

// Writer writes one. The file is whole after Close.
type Writer struct {
	file          *os.File
	width, height int
	at            int64 // where the next picture goes

	sps, pps []byte
	pictures []picture
	last     time.Duration // when the last one was
}

type picture struct {
	size uint32
	at   int64
	key  bool
	long uint32
}

// Create begins a film of this size.
func Create(name string, width, height int) (*Writer, error) {
	f, err := os.Create(name)
	if err != nil {
		return nil, err
	}
	w := &Writer{file: f, width: width, height: height}
	head := box("ftyp", []byte("isom"), u32(0x200), []byte("isomiso2avc1mp41"))
	// The length of the pictures comes at the end. It is one of eight bytes, for a long film.
	head = append(head, u32(1)...)
	head = append(head, "mdat"...)
	head = append(head, make([]byte, 8)...)
	w.at = int64(len(head))
	if _, err := f.Write(head); err != nil {
		return nil, errors.Join(err, f.Close())
	}
	return w, nil
}

// Add takes the next picture, an access unit in Annex B, and when it was on the glass. The film begins with the first key frame.
func (w *Writer) Add(data []byte, key bool, at time.Duration) error {
	var out bytes.Buffer
	for unit := range units(data) {
		switch unit[0] & 0x1f {
		case 7:
			if w.sps == nil {
				w.sps = bytes.Clone(unit)
			}
		case 8:
			if w.pps == nil {
				w.pps = bytes.Clone(unit)
			}
		default:
			out.Write(u32(uint32(len(unit))))
			out.Write(unit)
		}
	}
	if out.Len() == 0 || len(w.pictures) == 0 && (!key || w.sps == nil || w.pps == nil) {
		return nil
	}
	w.lasts(at)
	if _, err := w.file.Write(out.Bytes()); err != nil {
		return err
	}
	w.pictures = append(w.pictures, picture{size: uint32(out.Len()), at: w.at, key: key})
	w.at += int64(out.Len())
	w.last = at
	return nil
}

// lasts says how long the last picture was there.
func (w *Writer) lasts(until time.Duration) {
	if n := len(w.pictures); n > 0 {
		w.pictures[n-1].long = uint32(max(1, int64(until-w.last)*clock/int64(time.Second)))
	}
}

// Close ends the film at this time.
func (w *Writer) Close(at time.Duration) error {
	if len(w.pictures) == 0 {
		return errors.Join(errors.New("the film has no picture"), w.file.Close(), os.Remove(w.file.Name()))
	}
	w.lasts(at)
	head := int64(len(box("ftyp", make([]byte, 24)))) // where the pictures begin
	size := make([]byte, 8)
	binary.BigEndian.PutUint64(size, uint64(w.at-head))
	_, err := w.file.Write(w.moov())
	_, err2 := w.file.WriteAt(size, head+8)
	return errors.Join(err, err2, w.file.Close())
}

func (w *Writer) moov() []byte {
	var long uint64
	var stts, stss, stsz, co64 bytes.Buffer
	runs, keys := uint32(0), uint32(0)
	for i := 0; i < len(w.pictures); {
		n := i
		for n < len(w.pictures) && w.pictures[n].long == w.pictures[i].long {
			n++
		}
		stts.Write(u32(uint32(n - i)))
		stts.Write(u32(w.pictures[i].long))
		long += uint64(n-i) * uint64(w.pictures[i].long)
		runs, i = runs+1, n
	}
	for i, p := range w.pictures {
		stsz.Write(u32(p.size))
		co64.Write(u64(uint64(p.at)))
		if p.key {
			stss.Write(u32(uint32(i + 1)))
			keys++
		}
	}
	n := u32(uint32(len(w.pictures)))
	matrix := bytes.Join([][]byte{u32(1 << 16), u32(0), u32(0), u32(0), u32(1 << 16), u32(0), u32(0), u32(0), u32(1 << 30)}, nil)
	wide, high := uint32(w.width), uint32(w.height)

	avcC := bytes.Join([][]byte{{1, w.sps[1], w.sps[2], w.sps[3], 0xff, 0xe1}, u16(len(w.sps)), w.sps, {1}, u16(len(w.pps)), w.pps}, nil)
	const bt709 = 1
	entry := box("avc1", make([]byte, 6), u16(1), make([]byte, 16), u16(w.width), u16(w.height), u32(72<<16), u32(72<<16), u32(0), u16(1),
		make([]byte, 32), u16(24), []byte{0xff, 0xff}, box("avcC", avcC), box("colr", []byte("nclx"), u16(bt709), u16(bt709), u16(bt709), []byte{0}))
	table := box("stbl",
		full("stsd", 0, u32(1), entry),
		full("stts", 0, u32(runs), stts.Bytes()),
		full("stss", 0, u32(keys), stss.Bytes()),
		full("stsc", 0, u32(1), u32(1), u32(1), u32(1)), // each picture is a part of its own
		full("stsz", 0, u32(0), n, stsz.Bytes()),
		full("co64", 0, n, co64.Bytes()))
	media := box("mdia",
		full("mdhd", 1<<24, u64(0), u64(0), u32(clock), u64(long), u16(0x55c4), u16(0)), // no language
		full("hdlr", 0, u32(0), []byte("vide"), make([]byte, 12), []byte("ioGrid\x00")),
		box("minf", full("vmhd", 1, make([]byte, 8)), box("dinf", full("dref", 0, u32(1), full("url ", 1))), table))
	track := box("trak",
		full("tkhd", 1<<24|3, u64(0), u64(0), u32(1), u32(0), u64(long), make([]byte, 16), matrix, u32(wide<<16), u32(high<<16)),
		media)
	return box("moov",
		full("mvhd", 1<<24, u64(0), u64(0), u32(clock), u64(long), u32(1<<16), u16(1<<8), make([]byte, 10), matrix, make([]byte, 24), u32(2)),
		track)
}

func box(kind string, parts ...[]byte) []byte {
	b := append(u32(0), kind...)
	for _, p := range parts {
		b = append(b, p...)
	}
	binary.BigEndian.PutUint32(b, uint32(len(b)))
	return b
}

// full is a box that begins with a version and flags.
func full(kind string, flags uint32, parts ...[]byte) []byte {
	return box(kind, append([][]byte{u32(flags)}, parts...)...)
}

func u16(n int) []byte    { return binary.BigEndian.AppendUint16(nil, uint16(n)) }
func u32(n uint32) []byte { return binary.BigEndian.AppendUint32(nil, n) }
func u64(n uint64) []byte { return binary.BigEndian.AppendUint64(nil, n) }

// units gives the units between the start codes.
func units(data []byte) func(yield func([]byte) bool) {
	return func(yield func([]byte) bool) {
		start := []byte{0, 0, 1}
		i := bytes.Index(data, start)
		for i >= 0 {
			data = data[i+3:]
			unit := data
			if i = bytes.Index(data, start); i >= 0 {
				unit = data[:i]
			}
			if unit = bytes.TrimRight(unit, "\x00"); len(unit) > 0 && !yield(unit) {
				return
			}
		}
	}
}
