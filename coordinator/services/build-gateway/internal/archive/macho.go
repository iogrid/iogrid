package archive

import (
	"bytes"
	"cmp"
	"encoding/binary"
	"io"
	"slices"
)

// Programs and libraries for Apple's systems, "Mach-O" files. What stands before the code
// says for which system and processor it is, whether it is signed, and whether the signature
// that an iPhone asks for can still be put into it. Only that part is read.

const (
	// The first four bytes, read from the left.
	severalParts = 0xcafebabe // and a class of Java
	machO64      = 0xcffaedfe // 64 bits, the way an iPhone reads numbers
	machO64Old   = 0xfeedfacf
	machO32      = 0xcefaedfe
	machO32Old   = 0xfeedface

	cpuARM64     = 0x0100000c
	mostParts    = 16
	longestTable = 1 << 20 // of the commands in front of the code
	javaPage     = 16 << 10
	signatureCmd = 16 // the length of the command that names a signature
)

// program is what readProgram finds: whether the file is code at all, whether that is signed,
// and why it cannot be used, one of the words for a Problem or "".
type program struct {
	code, signed bool
	wrong        string
}

// upTo reads on until b has n bytes, or r ends.
func upTo(r io.Reader, b []byte, n int) []byte {
	if n <= len(b) {
		return b
	}
	more, _ := io.ReadAll(io.LimitReader(r, int64(n-len(b))))
	return append(b, more...)
}

func big(b []byte, at int) uint32 { return binary.BigEndian.Uint32(b[at:]) }

// readProgram looks at the first bytes of a file with this length: they decide what is code,
// not the name. If r ends too early, the caller sees that by itself.
func readProgram(r io.Reader, length uint64) program {
	useless := program{code: true, wrong: NotForIPhone}
	start := upTo(r, nil, 32)
	if len(start) < 4 {
		return program{}
	}
	switch big(start, 0) {
	case severalParts:
		// A class of Java begins with the same number, and then has its version where a
		// program has the number of its parts. The first thing it lists never has kind 0.
		if len(start) >= 8 && big(start, 4) >= 45 {
			if len(start) > 10 && start[10] == 0 || namesAProgram(r, start) {
				return useless
			}
			return program{}
		}
	case machO64:
	case machO64Old, machO32, machO32Old, 0xcafebabf, 0xbfbafeca, 0xbebafeca:
		return useless
	default:
		return program{}
	}
	if len(start) < 32 {
		return useless
	}
	if big(start, 0) == machO64 {
		signed, wrong := onePart(r, start, length, cpuARM64)
		return program{true, signed, wrong}
	}

	count := int(big(start, 4))
	if count < 1 || count > mostParts {
		return useless
	}
	if start = upTo(r, start, 8+20*count); len(start) < 8+20*count {
		return useless
	}
	type part struct {
		begin, size    uint64
		cpu, alignment uint32
	}
	parts := make([]part, count)
	for i := range parts {
		e := start[8+20*i:]
		parts[i] = part{uint64(big(e, 8)), uint64(big(e, 12)), big(e, 0), big(e, 16)}
	}
	if !slices.ContainsFunc(parts, func(p part) bool { return p.cpu == cpuARM64 }) {
		return useless
	}
	slices.SortFunc(parts, func(a, b part) int { return cmp.Compare(a.begin, b.begin) })
	read := &counted{r: r, n: uint64(len(start))}
	found := program{code: true}
	for _, p := range parts {
		if p.begin < read.n || p.begin+p.size > length || p.alignment > 15 {
			return useless
		}
		_, _ = io.CopyN(io.Discard, read, int64(p.begin-read.n))
		signed, wrong := onePart(io.LimitReader(read, int64(p.size)), nil, p.size, p.cpu)
		if wrong != "" {
			return program{code: true, wrong: wrong}
		}
		found.signed = found.signed || signed
	}
	return found
}

// namesAProgram reports whether a file that begins like a class of Java is also a table with
// the places of programs. A table can say that it has more parts than it has, and who runs a
// program passes over the wrong ones. So every place counts that the first page could name.
func namesAProgram(r io.Reader, start []byte) bool {
	start = upTo(r, start, javaPage)
	var places []uint64
	for e := start[8:]; len(e) >= 20; e = e[20:] {
		places = append(places, uint64(big(e, 8)))
	}
	slices.Sort(places)
	read := &counted{r: io.MultiReader(bytes.NewReader(start), r)}
	var word []byte
	at := uint64(0) // where word begins
	for _, place := range slices.Compact(places) {
		// Two places can lie closer together than a word is long.
		word = word[min(uint64(len(word)), place-at):]
		if at = place; len(word) == 0 {
			if _, err := io.CopyN(io.Discard, read, int64(place-read.n)); err != nil {
				return false
			}
		}
		if word = upTo(read, word, 4); len(word) < 4 {
			return false
		}
		switch big(word, 0) {
		case machO64, machO64Old, machO32, machO32Old:
			return true
		}
	}
	return false
}

// onePart looks at the program for one kind of processor. start has its first bytes, as far
// as they were read already.
func onePart(r io.Reader, start []byte, length uint64, cpu uint32) (signed bool, wrong string) {
	if start = upTo(r, start, 28); len(start) < 28 {
		return false, NotForIPhone
	}
	header := 32
	switch kind := big(start, 0); {
	case kind == machO64:
	case kind == machO32 && cpu != cpuARM64:
		header = 28 // for old iPhones, beside the one for those of today
	default:
		return false, NotForIPhone
	}
	size := u32(start[20:])
	if size > longestTable {
		return false, TooLarge
	}
	if u32(start[4:]) != cpu {
		return false, NotForIPhone
	}
	all := header + int(size)
	if start = upTo(r, start, all); len(start) < all {
		return false, NotForIPhone
	}
	behind := upTo(r, nil, signatureCmd)
	free := len(behind) == signatureCmd && bytes.Count(behind, []byte{0}) == signatureCmd
	return commands(start, header, free, length, cpu == cpuARM64)
}

// numbers reads the commands. short is set once a number would lie behind their end.
type numbers struct {
	b     []byte
	short bool
}

func (n *numbers) at(i int) uint64 {
	if i+4 > len(n.b) {
		n.short = true
		return 0
	}
	return uint64(u32(n.b[i:]))
}

func (n *numbers) long(i int) uint64 { return n.at(i) | n.at(i+4)<<32 }

// commands reads what stands in front of the code: start is the header and the commands.
// free says that the bytes behind them are empty and a further command fits there.
func commands(start []byte, header int, free bool, length uint64, forPhone bool) (signed bool, wrong string) {
	const (
		segment32    = 0x01
		segment64    = 0x19
		signature    = 0x1d
		minimumPhone = 0x25
		encryption64 = 0x2c
		buildVersion = 0x32

		phone     = 2
		simulator = 7
	)
	n := &numbers{b: start}
	end := uint64(len(start))
	var (
		forDevice, hasSignature bool
		sigBegin, sigSize       uint64
		last                    *segment // where the signature goes
		content                 = length // where the first content of a segment begins
		segmentsEnd             uint64
		othersEnd               = end
	)
	at := header
	for range n.at(16) {
		size := n.at(at + 4)
		if n.short || size < 8 || size > uint64(len(start)-at) {
			return false, NotForIPhone
		}
		cmd := &numbers{b: start[at : at+int(size)]}
		switch kind := cmd.at(0); {
		case kind == buildVersion && forPhone:
			switch cmd.at(8) {
			case phone:
				forDevice = true
			case simulator:
				return false, ForSimulator
			default:
				return false, NotForIPhone
			}
		case kind == minimumPhone:
			forDevice = true
		case kind == encryption64 && cmd.at(16) != 0:
			return false, StoreCopy
		case kind == signature:
			if hasSignature || size < signatureCmd {
				return false, CannotBeSigned
			}
			hasSignature, sigBegin, sigSize = true, cmd.at(8), cmd.at(12)
		case kind == segment32 || kind == segment64:
			s, ok := readSegment(cmd, kind == segment64)
			if !ok {
				return false, CannotBeSigned
			}
			if s.content != 0 {
				content = min(content, s.content)
			}
			segmentsEnd = max(segmentsEnd, s.end)
			if !bytes.HasPrefix(cmd.b[8:], []byte("__LINKEDIT\x00")) {
				othersEnd = max(othersEnd, s.end)
				break
			}
			if last != nil {
				return false, CannotBeSigned
			}
			last = &s
		default:
			othersEnd = max(othersEnd, endOfPart(cmd, kind, header == 32))
		}
		if cmd.short {
			return false, NotForIPhone
		}
		at += int(size)
	}
	switch {
	case n.short, forPhone && !forDevice:
		return false, NotForIPhone
	case last == nil:
		return false, CannotBeSigned
	}

	// The new signature takes the place of the old one, or comes behind the last segment.
	// Nothing else may lie there, and nothing behind it.
	signed = hasSignature && sigSize != 0
	begin := last.begin + last.size
	if begin < segmentsEnd || begin > length {
		return false, CannotBeSigned
	}
	if signed {
		if begin = sigBegin; sigBegin+sigSize != length {
			return false, CannotBeSigned
		}
	}
	hasRoom := hasSignature || free && end+signatureCmd <= min(content, begin)
	if begin < othersEnd || !hasRoom {
		return false, CannotBeSigned
	}
	return signed, ""
}

// segment is a part of the file that comes into memory as one.
type segment struct {
	begin, size, end uint64
	content          uint64 // where its first content begins, 0 without any
}

// readSegment returns false if the command contradicts itself.
func readSegment(cmd *numbers, is64 bool) (s segment, ok bool) {
	number, head, section, count := cmd.at, 56, 68, cmd.at(48)
	fields := [5]int{32, 36, 36, 40, 56} // begin and size; size, begin and flags of a section
	if is64 {
		number, head, section, count = cmd.long, 72, 80, cmd.at(64)
		fields = [5]int{40, 48, 40, 48, 64}
	}
	s.begin, s.size = number(fields[0]), number(fields[1])
	if s.begin+s.size < s.begin || uint64(len(cmd.b)) < uint64(head)+count*uint64(section) {
		return s, false
	}
	if s.size != 0 {
		s.end = s.begin + s.size
		if count == 0 {
			s.content = s.begin
		}
	}
	for i := range int(count) {
		at := head + i*section
		kind := cmd.at(at+fields[4]) & 0xff
		begin := cmd.at(at + fields[3])
		// Two kinds are only room full of zeros, and lie nowhere in the file.
		if number(at+fields[2]) != 0 && kind != 0x01 && kind != 0x12 && begin != 0 && (s.content == 0 || begin < s.content) {
			s.content = begin
		}
	}
	return s, !cmd.short
}

// endOfPart returns where the names end, or what else a command says lies in the last
// segment, or 0.
func endOfPart(cmd *numbers, kind uint64, is64 bool) uint64 {
	end := func(at int, each uint64) uint64 {
		if begin, count := cmd.at(at), cmd.at(at+4); count != 0 {
			return begin + count*each
		}
		return 0
	}
	switch kind &^ (1 << 31) { // the highest bit says that it is needed for the start
	case 0x02: // names
		symbol := uint64(12)
		if is64 {
			symbol = 16
		}
		return max(end(8, symbol), end(16, 1))
	case 0x0b: // more of them
		return end(56, 4)
	case 0x22: // what the start needs, in five parts
		return max(end(8, 1), end(16, 1), end(24, 1), end(32, 1), end(40, 1))
	case 0x1e, 0x26, 0x29, 0x2b, 0x2e, 0x33, 0x34:
		return end(8, 1)
	}
	return 0
}
