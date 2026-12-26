package builds

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"time"
)

// Checked is a file on its way in, for a package that stores it itself. It ends with io.EOF only
// if size, speed and checksum are right: any other error makes the store drop the upload.
type Checked struct{ r checkedReader }

// Places are for the files that are on their way through this process at the same time. Each holds a part of 8 MiB in memory.
type Places struct{ s slots }

// NewPlaces has so many in all, and so many of them for each owner.
func NewPlaces(most, each int) *Places { return &Places{slots{most: most, each: each}} }

// Take returns false if there is no place for owner. After a true comes a Release.
func (p *Places) Take(owner string) bool {
	ok, _ := p.s.take(owner)
	return ok
}

// Release gives a place back.
func (p *Places) Release(owner string) { p.s.release(owner) }

// Check returns body with a limit in bytes and the SHA-256 that its sender says, in hex.
func Check(body io.Reader, sum string, limit int64) (*Checked, error) {
	want, err := hex.DecodeString(sum)
	if err != nil || len(want) != sha256.Size {
		return nil, &ErrValidation{Field: "X-Iogrid-Sha256", Message: "must be the SHA-256 of the file in 64 hexadecimal digits"}
	}
	return &Checked{checkedReader{r: body, now: time.Now, hash: sha256.New(), want: want, limit: limit}}, nil
}

func (c *Checked) Read(p []byte) (int, error) { return c.r.Read(p) }

// Refused is why the file is not taken: ErrTooLarge, ErrChecksum or ErrBrokenOff. It is nil if
// nothing was wrong with it so far.
func (c *Checked) Refused() error {
	if c.Whole() {
		return nil
	}
	return c.r.end
}

// Whole: it was read to its end, and is what its sender says.
func (c *Checked) Whole() bool { return errors.Is(c.r.end, io.EOF) }

// Size is how many bytes were read.
func (c *Checked) Size() int64 { return c.r.n }

// SHA256 is the checksum of a file that is Whole, in small hexadecimal digits.
func (c *Checked) SHA256() string { return hex.EncodeToString(c.r.want) }
