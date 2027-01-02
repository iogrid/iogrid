package computer

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// theWhole is the package of the whole ioGrid (installer/macos/Makefile). It brings the next version of a Mac too, and that
// one asks the same of it, and the signed list as well: daemon/crates/platform-mac/src/update_host.rs.
var theWhole = pack{"iogrid.pkg", 500_000_000, 500 << 20, wholePayload, wholePayload + "/usr/local/iogrid/package/iogridd",
	wholePayload + "/Applications/iogridd.app", wholeName,
	func(answer string, want release) bool {
		return strings.HasPrefix(answer, "iogridd "+want.String()+" ")
	}, isAccepted, hasOurPapers}

const (
	wholeName    = "org.iogrid.daemon"
	wholePayload = "new/iogrid-component.pkg/Payload"
	spctl        = "/usr/sbin/spctl"
)

// Why the whole ioGrid does not come. Nothing of this computer has changed then.
var (
	ErrNotSigned = errors.New("there is no package with our signature")
	ErrNoRoom    = errors.New("there is no room for the package")
	ErrOffline   = errors.New("the package does not come")
)

// Whole gets the package of the whole ioGrid for a computer that has the VPN alone (docs/adr/0036). It installs nothing.
//
// A person has clicked for it, so it asks for no list of ours: macOS has to prove the package, and it has to be the one of
// exactly this version. What comes by itself goes the other way, with the list (updates.get).
type Whole struct {
	updates *updates
	own     string
}

// Fetch returns the package. It lies in a folder for the system alone, and is proven there.
func (w *Whole) Fetch(ctx context.Context, tell func(share float64)) (file string, err error) {
	u := w.updates
	own, isOne := releaseOf(w.own)
	if !isOne || u.team == "" {
		return "", fmt.Errorf("%w: this program was not built for a release", ErrNotSigned)
	}
	if err = u.hasRoom(theWhole); err == nil {
		file, err = u.bring(ctx, theWhole, own, tell)
	}
	if err != nil {
		return "", fmt.Errorf("%s: %w", own, kindOf(err))
	}
	return file, nil
}

// Forget takes away what Fetch has brought.
func (w *Whole) Forget() error { return w.updates.remove(w.updates.folder) }

func kindOf(err error) error {
	no, answer := notOurs(""), answered{}
	switch {
	case errors.As(err, &no):
		return fmt.Errorf("%w: %w", ErrNotSigned, err)
	case errors.Is(err, errFull):
		return fmt.Errorf("%w: %w", ErrNoRoom, err)
	case errors.As(err, &answer), errors.Is(err, errNoVersions):
		return fmt.Errorf("%w: %w", ErrOffline, err)
	}
	return err
}

// isAccepted: macOS would let a person install it. Where its owner has switched that question off, it says yes to everything
// and adds so; then the signature and the yes of Apple count that pkgutil reads next.
//
// It comes before pkgutil, because only this question makes macOS read Apple's ticket in the package. pkgutil asks Apple, and
// where Apple does not answer it says no to ours as well, and macOS remembers that.
func isAccepted(ctx context.Context, u *updates, file string) error {
	words, code := hear(ctx, u.tool(spctl), "--assess", "--type", "install", "-vv", file)
	if code < 0 {
		return errors.New("macOS did not say whether the package may be installed")
	}
	says := func(line string) bool { return strings.Contains("\n"+words+"\n", "\n"+line+"\n") }
	if code != 0 || !says("source=Notarized Developer ID") && !says("override=security disabled") {
		return notOurs("macOS would not install the package: " + whyNot(words))
	}
	return nil
}

// readsTicket asks the same for the sake of the ticket alone. What counts for the package of the VPN is what pkgutil says next, as
// it always was.
func readsTicket(ctx context.Context, u *updates, file string) error {
	hear(ctx, u.tool(spctl), "--assess", "--type", "install", file)
	return nil
}

// hasOurPapers: these names are what macOS installs the parts of it under. The one that we publish is without the VPN, and
// one with it (installer/macos/Makefile) is ours too.
func hasOurPapers(folder string, want release) error {
	all, err := filepath.Glob(filepath.Join(folder, "*.pkg"))
	if err != nil {
		return err
	}
	isThere := false
	for _, one := range all {
		text, err := os.ReadFile(filepath.Join(one, "PackageInfo"))
		if err != nil {
			return notOurs("a part of the package has no papers")
		}
		var is struct {
			XMLName    xml.Name `xml:"pkg-info"`
			Identifier string   `xml:"identifier,attr"`
			Version    string   `xml:"version,attr"`
		}
		if err := xml.Unmarshal(text, &is); err != nil {
			return notOurs("the papers of the package cannot be read")
		}
		if is.Identifier != wholeName && is.Identifier != theVPN.identifier || is.Version != want.String() {
			return notOurs(fmt.Sprintf("there is something else in the package: %q %q", is.Identifier, is.Version))
		}
		isThere = isThere || is.Identifier == wholeName && filepath.Base(one) == "iogrid-component.pkg"
	}
	if !isThere {
		return notOurs("the whole ioGrid is not in the package")
	}
	return nil
}
