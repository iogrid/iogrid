package phones

import (
	"bytes"
	"crypto/rand"
	"errors"
	"io"
	"strings"
	"testing"
	"testing/iotest"
)

const place = "phones/one/1"

func seal(t *testing.T, key []byte, at string, plain []byte) []byte {
	t.Helper()
	r, err := sealed(key, at, iotest.OneByteReader(bytes.NewReader(plain)))
	if len(plain) > 1000 {
		r, err = sealed(key, at, bytes.NewReader(plain))
	}
	if err != nil {
		t.Fatal(err)
	}
	file, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	return file
}

func unseal(key []byte, at string, file []byte) ([]byte, error) {
	r, err := opened(key, at, bytes.NewReader(file))
	if err != nil {
		return nil, err
	}
	return io.ReadAll(r)
}

func someKey() []byte {
	key := make([]byte, 32)
	_, _ = rand.Read(key)
	return key
}

func TestSeal_ThereAndBack(t *testing.T) {
	key := someKey()
	for _, n := range []int{0, 1, 100, pieceSize - 1, pieceSize, pieceSize + 1, 2 * pieceSize, 3*pieceSize + 17} {
		plain := make([]byte, n)
		_, _ = rand.Read(plain)
		file := seal(t, key, place, plain)
		if int64(len(file)) != sealedSize(int64(n)) {
			t.Errorf("%d bytes become %d, sealedSize says %d", n, len(file), sealedSize(int64(n)))
		}
		if n >= 100 && bytes.Contains(file, plain[:50]) {
			t.Errorf("%d bytes lie there in the clear", n)
		}
		if got, err := unseal(key, place, file); err != nil || !bytes.Equal(got, plain) {
			t.Errorf("%d bytes: %d came back, %v", n, len(got), err)
		}
	}
	if bytes.Equal(seal(t, key, place, []byte("same")), seal(t, key, place, []byte("same"))) {
		t.Error("the same text twice gives the same file")
	}
}

// Whatever somebody does who can write to the store, it is noticed.
func TestSeal_NothingCanBeChanged(t *testing.T) {
	key := someKey()
	plain := bytes.Repeat([]byte("0123456789abcdef"), 3*pieceSize/16) // exactly three pieces
	file := seal(t, key, place, plain)
	const piece = pieceSize + tagSize
	flipped := func(at int) []byte {
		f := bytes.Clone(file)
		f[at] ^= 1
		return f
	}
	swapped := bytes.Clone(file)
	copy(swapped[headBytes:], file[headBytes+piece:headBytes+2*piece])
	copy(swapped[headBytes+piece:], file[headBytes:headBytes+piece])
	for what, f := range map[string][]byte{
		"empty":                      nil,
		"only a part of the head":    file[:headBytes-1],
		"no piece":                   file[:headBytes],
		"another form":               flipped(0),
		"another salt":               flipped(5),
		"a bit in the first piece":   flipped(headBytes + 10),
		"a bit in the last piece":    flipped(len(file) - 1),
		"cut between two pieces":     file[:headBytes+2*piece],
		"cut in a piece":             file[:len(file)-100],
		"without its last byte":      file[:len(file)-1],
		"the first piece twice":      append(append(bytes.Clone(file[:headBytes+piece]), file[headBytes:headBytes+piece]...), file[headBytes+piece:]...),
		"a piece left out":           append(bytes.Clone(file[:headBytes+piece]), file[headBytes+2*piece:]...),
		"two pieces swapped":         swapped,
		"a byte more":                append(bytes.Clone(file), 0),
		"another file behind it":     append(bytes.Clone(file), file[headBytes:]...),
		"a file from another phone":  seal(t, someKey(), place, plain),
		"a file from another place":  seal(t, key, "phones/one/2", plain),
		"the older one of the place": append(bytes.Clone(seal(t, key, place, []byte("old"))[:headBytes]), file[headBytes:]...),
	} {
		if got, err := unseal(key, place, f); !errors.Is(err, errDamaged) {
			t.Errorf("%s: %d bytes, %v", what, len(got), err)
		} else if !bytes.HasPrefix(plain, got) {
			t.Errorf("%s: something else came out", what)
		}
	}
}

// Neither side takes a transfer that broke off for the end of the file.
func TestSeal_AnEndIsNoBreak(t *testing.T) {
	key, broke := someKey(), errors.New("it broke off")
	for _, n := range []int{0, 10, pieceSize, pieceSize + 10} {
		half := io.MultiReader(strings.NewReader(strings.Repeat("x", n)), iotest.ErrReader(broke))
		r, err := sealed(key, place, half)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.ReadAll(r); !errors.Is(err, broke) {
			t.Errorf("sealing after %d bytes: %v", n, err)
		}
		file := seal(t, key, place, bytes.Repeat([]byte("y"), 2*pieceSize))
		r, err = opened(key, place, io.MultiReader(bytes.NewReader(file[:headBytes+n]), iotest.ErrReader(broke)))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.ReadAll(r); !errors.Is(err, broke) || errors.Is(err, errDamaged) {
			t.Errorf("opening after %d bytes: %v", n, err)
		}
	}
	if _, err := opened(key, place, iotest.ErrReader(broke)); !errors.Is(err, broke) || errors.Is(err, errDamaged) {
		t.Errorf("the store broke off in the head: %v", err)
	}
}

func TestWrapping(t *testing.T) {
	const setting = "a text for the keys of the phones, long enough"
	w, err := newWrapping(setting)
	if err != nil {
		t.Fatal(err)
	}
	key, wrapped := w.newKey("one")
	if len(key) != 32 || bytes.Contains(wrapped, key) {
		t.Fatal("the key lies in the clear")
	}
	again, _ := newWrapping(setting)
	if got, err := again.open("one", wrapped); err != nil || !bytes.Equal(got, key) {
		t.Errorf("after a restart: %v", err)
	}
	if _, err := w.open("two", wrapped); err == nil {
		t.Error("the key of one phone opens as that of another")
	}
	other, _ := newWrapping(setting + ".")
	if _, err := other.open("one", wrapped); err == nil {
		t.Error("another setting opens the key")
	}
	// `openssl rand -hex 32 > file` ends with a line feed, and a password store drops it.
	written, _ := newWrapping(setting + "\n")
	if got, err := written.open("one", wrapped); err != nil || !bytes.Equal(got, key) || written.mark != w.mark {
		t.Errorf("the same text with the end of its line: %v", err)
	}
	if _, err := newWrapping(strings.Repeat("x", 31) + "\n"); err == nil || other.mark == w.mark {
		t.Error("white space counts as key, or two keys have the same mark")
	}
	if _, err := w.open("one", nil); err == nil {
		t.Error("nothing opens")
	}
	if other, _ := w.newKey("one"); bytes.Equal(other, key) {
		t.Error("two keys are the same")
	}
	if _, err := newWrapping("short"); err == nil {
		t.Error("a short setting is taken")
	}
}

// How much there is for all, does not change what one customer has, unless there is little.
func TestData_Shares(t *testing.T) {
	const mb = 1 << 20
	for in, want := range map[[2]int64][3]int64{
		{0, 0}:                  {1000 * mb, 500 * mb, 250 * mb},
		{4000 * mb, 0}:          {4000 * mb, 500 * mb, 250 * mb},
		{600 * mb, 0}:           {600 * mb, 300 * mb, 150 * mb},
		{4000 * mb, 1200 * mb}:  {4000 * mb, 1200 * mb, 600 * mb},
		{4000 * mb, 3000 * mb}:  {4000 * mb, 2000 * mb, 1000 * mb},
		{90000 * mb, 9000 * mb}: {90000 * mb, 9000 * mb, 1024 * mb},
	} {
		all, workspace, one := (&Data{Most: in[0], Share: in[1]}).shares()
		if got := [3]int64{all, workspace, one}; got != want {
			t.Errorf("%v: %v, want %v", in, got, want)
		}
	}
}
