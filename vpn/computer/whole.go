package computer

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
)

// theWhole is the package of the whole ioGrid (installer/macos/Makefile). It brings the next version of a Mac too, and that
// one asks the same of it: daemon/crates/platform-mac/src/update_host.rs.
var theWhole = pack{"iogrid.pkg", 500_000_000, 500 << 20, wholePayload, wholePayload + "/usr/local/iogrid/package/iogridd",
	wholePayload + "/Applications/iogridd.app", "org.iogrid.daemon",
	func(answer string, want release) bool {
		return strings.HasPrefix(answer, "iogridd "+want.String()+" ")
	}}

const wholePayload = "new/iogrid-component.pkg/Payload"

// Why the whole ioGrid does not come. Nothing of this computer has changed then.
var (
	ErrNotSigned = errors.New("there is no package with our signature")
	ErrNoRoom    = errors.New("there is no room for the package")
	ErrOffline   = errors.New("the package does not come")
)

// Whole gets the package of the whole ioGrid for a computer that has the VPN alone (docs/adr/0036), and proves that it is
// ours as it proves each next version of this program. It installs nothing.
type Whole struct {
	updates *updates
	own     string
}

// Fetch returns the package, and the program of ioGrid out of it. Both lie in a folder for the system alone.
func (w *Whole) Fetch(ctx context.Context, tell func(share float64)) (file, program string, err error) {
	u := w.updates
	own, isOne := releaseOf(w.own)
	if !isOne || len(u.keys) == 0 || u.team == "" {
		return "", "", fmt.Errorf("%w: this program was built without our keys", ErrNotSigned)
	}
	want, err := u.newest(ctx)
	if err != nil {
		return "", "", fmt.Errorf("%w: %w", ErrOffline, err)
	}
	// Both have the same app at the top of the screen, and it never goes back to an older one.
	if own.isNewer(want) {
		want = own
	}
	if file, err = u.get(ctx, theWhole, want, tell); err != nil {
		return "", "", fmt.Errorf("%s: %w", want, kindOf(err))
	}
	return file, filepath.Join(u.folder, theWhole.program), nil
}

// Forget takes away what Fetch has brought.
func (w *Whole) Forget() error { return w.updates.remove(w.updates.folder) }

func kindOf(err error) error {
	no, answer := notOurs(""), answered{}
	isAnswered := errors.As(err, &answer)
	switch {
	// A version without its signature is one that we have not released yet, or have taken back.
	case errors.As(err, &no), isAnswered && answer.code == http.StatusNotFound:
		return fmt.Errorf("%w: %w", ErrNotSigned, err)
	case errors.Is(err, errFull):
		return fmt.Errorf("%w: %w", ErrNoRoom, err)
	case isAnswered, errors.Is(err, errNoVersions):
		return fmt.Errorf("%w: %w", ErrOffline, err)
	}
	return err
}
