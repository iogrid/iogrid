package computer

import (
	"crypto/ecdh"
	"crypto/rand"
	"crypto/sha1"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/iogrid/iogrid/vpn/secret"
)

// who is this computer for our server: a number that it has made up itself, and its key. No name, no mail. The same as on
// an iPhone (mobile/iphone/App/Identity.swift).
type who struct {
	Number string `json:"number"`        // 16 digits
	Key    []byte `json:"key,omitempty"` // of WireGuard
	owner  string // of the account, where Number is the key of a device in one (account.go)
}

func newWho() (who, error) {
	var b [8]byte
	_, _ = rand.Read(b[:])
	key, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return who{}, err
	}
	return who{Number: number(b), Key: key.Bytes()}, nil
}

func number(b [8]byte) string {
	return fmt.Sprintf("%016d", binary.BigEndian.Uint64(b[:])%10_000_000_000_000_000)
}

func (w who) public() []byte {
	key, err := ecdh.X25519().NewPrivateKey(w.Key)
	if err != nil {
		return nil
	}
	return key.PublicKey().Bytes()
}

// customer follows from the number, as our server makes it (billing-svc, deriveConsumerWorkspaceID): a UUID of version 5.
func (w who) customer() string {
	if w.owner != "" {
		return w.owner
	}
	space := [16]byte{0x6f, 0x3b, 0x27, 0xaa, 0x9b, 0x41, 0x5f, 0x10, 0x8d, 0x6e, 0x1c, 0x2a, 0x90, 0xb4, 0xe8, 0xd3}
	sum := sha1.Sum(append(space[:], w.Number...))
	b := sum[:16]
	b[6] = b[6]&0x0f | 0x50
	b[8] = b[8]&0x3f | 0x80
	h := hex.EncodeToString(b)
	return h[:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:]
}

// memory is what the service knows after its next start. The number and the key are in it, so it is for the system alone.
type memory struct {
	who
	// Place is the one of last time.
	Place string `json:"place,omitempty"`
	// On: somebody has switched it on and not off again. Boot is the run of the system in which that was: after a restart
	// of the computer the VPN is off, as on an iPhone.
	On   bool   `json:"on,omitempty"`
	Boot string `json:"boot,omitempty"`
	// For is who sat at the computer then.
	For string `json:"for,omitempty"`
	// Resumed is when the service last went on by itself after it had ended without being asked.
	Resumed time.Time `json:"resumed,omitzero"`
	// Month is the code of the paid month in use, Before are codes that may still have something paid, and MonthReason is
	// why there is no month any more.
	Month       string   `json:"month,omitempty"`
	Before      []string `json:"months_before,omitempty"`
	MonthReason Problem  `json:"month_reason,omitempty"`
	// Account is the person's, where one has to sign in (account.go). Left: nobody has signed in yet, or they have signed out
	// themselves. Without an account and without that, this computer was signed out, and says so.
	Account *account `json:"account,omitempty"`
	Left    bool     `json:"left,omitempty"`
	// Sealed is the account where the system can seal it (vpn/secret). In memory it is there only when it could not be opened.
	Sealed []byte `json:"sealed,omitempty"`
	// Paid is what is known about a month on the number (number.go). A version that knew only the number has not written it.
	Paid string `json:"paid,omitempty"`
	// WasOn: see Status. It stays until somebody signs in.
	WasOn bool `json:"was_on,omitempty"`
	// Look is when it asks for a new version again.
	Look time.Time `json:"look,omitzero"`
	// Told is the place in the command that has made the container, and File stands for the code that came with it.
	Told string `json:"told,omitempty"`
	File string `json:"file,omitempty"`
	file string
	// aside is where a file is now that could not be read. A paid month belongs to the number in it, so it is kept.
	aside string
	// isNew: the key of WireGuard was made just now, and the number too unless it isBack.
	isNew, isBack bool
}

// memoryOf is the file in the folder of the service.
func memoryOf(folder string) string { return filepath.Join(folder, "state.json") }

// rest is what stays when the service is taken away: the number alone, where a month was ever paid on it or may be. With an
// account it has had its time.
func rest(folder string) error {
	if _, err := os.Stat(memoryOf(folder)); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	m, err := remember(memoryOf(folder))
	if err != nil {
		return err
	}
	if m.Paid == useless {
		err = os.Remove(m.file)
	} else {
		err = (&memory{who: who{Number: m.Number}, file: m.file}).save()
	}
	old, _ := filepath.Glob(m.file + ".*") // what could not be read at some time
	for _, file := range old {
		err = errors.Join(err, os.Remove(file))
	}
	return err
}

// switchedOff: the service stays, and is off when it starts.
func switchedOff(folder string) error {
	m, err := remember(memoryOf(folder))
	if err != nil {
		return err
	}
	m.On = false
	return m.save()
}

func remember(file string) (*memory, error) {
	m := &memory{file: file}
	b, err := os.ReadFile(file)
	number := ""
	switch {
	case errors.Is(err, os.ErrNotExist):
	case err != nil:
		return nil, err
	default:
		// Half a file is none: then it is a new computer, and the VPN works.
		isWhole := json.Unmarshal(b, m) == nil && len(m.Number) == 16
		if isWhole && m.public() != nil {
			m.open()
			return m, nil
		}
		if isWhole && len(m.Key) == 0 { // the VPN was taken away, and is here again
			number = m.Number
			break
		}
		*m = memory{file: file, aside: file + "." + time.Now().UTC().Format("20060102T150405")}
		if err := os.Rename(file, m.aside); err != nil {
			return nil, err
		}
	}
	if m.who, err = newWho(); err != nil {
		return nil, err
	}
	if m.isNew = true; number != "" {
		m.Number, m.isBack = number, true
	}
	return m, m.save()
}

func (m *memory) save() error {
	out := *m
	if secret.Seals && m.Account != nil {
		b, err := json.Marshal(m.Account)
		if err == nil {
			out.Account = nil
			out.Sealed, err = secret.Seal(b)
		}
		if err != nil {
			return err
		}
	}
	b, err := json.Marshal(out)
	if err != nil {
		return err
	}
	return write(m.file, b)
}

// open: only the service can. An administrator who takes the VPN away finds the account shut, and leaves it as it is.
func (m *memory) open() {
	if len(m.Sealed) == 0 {
		return
	}
	var a account
	if b, err := secret.Open(m.Sealed); err == nil && json.Unmarshal(b, &a) == nil {
		m.Account, m.Sealed = &a, nil
	}
}

// write puts a file there in one step, for the system alone.
func write(file string, b []byte) error { return writeAs(file, b, 0o600) }

func writeAs(file string, b []byte, mode os.FileMode) error {
	folder := filepath.Dir(file)
	if err := private(folder); err != nil {
		return err
	}
	f, err := os.CreateTemp(folder, ".new-*") // for its owner only
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	if err = errors.Join(err, f.Chmod(mode), f.Sync(), f.Close()); err == nil {
		err = os.Rename(f.Name(), file)
	}
	if err != nil {
		return errors.Join(err, os.Remove(f.Name()))
	}
	return nil
}
