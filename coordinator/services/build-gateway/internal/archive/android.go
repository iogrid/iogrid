package archive

import (
	"io"
	"slices"
)

// An .apk or .aab passes the same check as an .ipa, with three differences, all from how
// Android reads it and how its tools write it:
//
//   - Names are compared byte for byte. A shrunk app has files whose names differ only in the
//     size of their letters, and nobody unpacks it onto a disk that takes them for the same.
//   - The signature stands between the last file and the list, with zeros in front of it that
//     bring it to a round place. Android finds it from the list, and no reader takes it for a
//     file.
//   - Google's packer fills a gap between two files with the header of a file that has neither
//     a name nor a content.

const (
	signatureMark = "APK Sig Block 42"
	signatureEnd  = 8 + uint64(len(signatureMark)) // its length once more, and the mark

	emptyPage      = 4096    // the signature begins at a multiple of it
	longestFilling = 1 << 17 // the filling of one gap
)

func checkAndroid(most limits, f io.ReadSeeker, size int64) error {
	c := &checker{f: f, size: uint64(max(size, 0)), android: true, most: most}
	entries, end, err := c.list()
	if err != nil {
		return err
	}
	if err := pathsOn(entries, func(name string) string { return name }); err != nil {
		return err
	}
	if c.signed, err = c.signature(end); err != nil {
		return err
	}
	if c.signed > 0 {
		end = c.signed
	}
	return c.files(entries, end)
}

// signature finds where the signature begins that ends where the list starts, 0 if there is
// none. What it signs is Android's to say: an app that somebody changed does not start.
func (c *checker) signature(listStart uint64) (uint64, error) {
	if listStart < 8+signatureEnd {
		return 0, nil
	}
	r, err := c.at(listStart - signatureEnd)
	if err != nil {
		return 0, err
	}
	b, err := read(r, signatureEnd)
	if err != nil || string(b[8:]) != signatureMark {
		return 0, err
	}
	// The length does not count its own first eight bytes.
	length, broken := u64(b), problem(Ambiguous, "its signature is damaged")
	if length < signatureEnd || length > listStart-8 {
		return 0, broken
	}
	start := listStart - 8 - length
	if r, err = c.at(start); err != nil {
		return 0, err
	}
	if b, err = read(r, 8); err != nil {
		return 0, err
	}
	if u64(b) != length || start == 0 {
		return 0, broken
	}
	return start, nil
}

// unfilled returns what stands behind the file e without the filling. last: the signature
// comes next.
func unfilled(d []byte, e *entry, last bool) []byte {
	described := 0
	if e.flags&flagDescriptor != 0 {
		for _, n := range []int{24, 20, 16, 12} {
			if n <= len(d) && e.described(d[:n]) {
				described = n
				break
			}
		}
	}
	isZero := func(b []byte) bool { return !slices.ContainsFunc(b, func(b byte) bool { return b != 0 }) }
	rest := d[described:]
	for len(rest) >= fileLen && string(rest[:4]) == fileSig {
		n := fileLen + int(u16(rest[28:]))
		// From the checksum on: checksum, two sizes and the length of the name.
		if n > len(rest) || !isZero(rest[14:28]) || !isZero(rest[fileLen:n]) {
			return d
		}
		rest = rest[n:]
	}
	if len(rest) == 0 || last && len(rest) < emptyPage && isZero(rest) {
		return d[:described]
	}
	return d
}
