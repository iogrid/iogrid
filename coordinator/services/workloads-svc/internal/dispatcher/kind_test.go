package dispatcher

import (
	"errors"
	"testing"
	"time"

	"github.com/iogrid/iogrid/coordinator/services/workloads-svc/internal/store"
)

// here is a computer as it has asked at m.LastPollAt.
func (e *buildEnv) here(macOS uint32, m store.Mac) {
	e.t.Helper()
	if err := errors.Join(e.st.SetMacOS(bg, m.ProviderID, macOS), e.st.SaveMac(bg, &m)); err != nil {
		e.t.Fatal(err)
	}
}

// Whoever reads that no connected computer can run his order reads what kind of one could, from those that were here before.
func TestKindThatCould(t *testing.T) {
	const tahoe, own = "ghcr.io/cirruslabs/macos-tahoe-xcode:26.5", "registry.example/builder:1"
	mac := func(macOS uint32, change func(*store.Mac)) store.Mac {
		m := newMac("mac-of-somebody")
		m.MacOS, m.Trusted, m.Platforms = macOS, true, []string{store.PlatformIOS}
		if change != nil {
			change(&m)
		}
		return m
	}
	for name, c := range map[string]struct {
		image string
		mac   store.Mac
		away  time.Duration
		want  string
	}{
		"one that sleeps":          {tahoe, mac(26, nil), 3 * time.Hour, "a trusted Mac with macOS 26 or newer"},
		"a newer one":              {tahoe, mac(27, nil), 3 * time.Hour, "a trusted Mac with macOS 26 or newer"},
		"its macOS is too old":     {tahoe, mac(15, nil), 3 * time.Hour, ""},
		"it was not trusted":       {tahoe, mac(26, func(m *store.Mac) { m.Trusted = false }), 3 * time.Hour, ""},
		"it took Android alone":    {tahoe, mac(26, func(m *store.Mac) { m.Platforms = []string{store.PlatformAndroid} }), 3 * time.Hour, ""},
		"it had a problem then":    {tahoe, mac(26, func(m *store.Mac) { m.CannotBuild = "its disk is full" }), 3 * time.Hour, "a trusted Mac with macOS 26 or newer"},
		"here, and with a problem": {tahoe, mac(26, func(m *store.Mac) { m.CannotBuild = "its disk is full" }), 0, "a trusted Mac with macOS 26 or newer"},
		"it starts anew":           {tahoe, mac(26, func(m *store.Mac) { m.Renews = true }), 0, "a trusted Mac with macOS 26 or newer"},
		"it does not come back":    {tahoe, mac(26, nil), 31 * 24 * time.Hour, ""},
		"the image does not say":   {own, mac(26, nil), 3 * time.Hour, "a trusted Mac that takes builds for the iPhone"},
	} {
		t.Run(name, func(t *testing.T) {
			e := newBuildEnv(t)
			d := e.replica()
			c.mac.LastPollAt = d.now().Add(-c.away)
			e.here(c.mac.MacOS, c.mac)
			w := e.submitWith(d, c.image, "demo=true", "needs_vm=true", "needs_trusted_mac=true")
			if none, err := d.NoneCan(bg, w); err != nil || !none {
				t.Fatalf("a connected one can: %v", err)
			}
			if got, err := d.KindThatCould(bg, w); err != nil || got != c.want {
				t.Errorf("%q (%v), want %q", got, err, c.want)
			}
		})
	}
}

// Of several images that would do, the kind is that of the one that asks the least.
func TestKindThatCould_OfSeveral(t *testing.T) {
	e := newBuildEnv(t)
	d := e.replica()
	for id, macOS := range map[string]uint32{"a": 27, "b": 26} {
		m := newMac(id)
		m.LastPollAt, m.Platforms = d.now().Add(-time.Hour), []string{store.PlatformIOS}
		m.Images = []string{map[string]string{"a": "ghcr.io/cirruslabs/macos-golden-gate-xcode:27.0", "b": "ghcr.io/cirruslabs/macos-tahoe-xcode:26.5"}[id]}
		e.here(macOS, m)
	}
	w := e.submitWith(d, "ghcr.io/cirruslabs/macos-golden-gate-xcode:27.0", "needs_vm=true",
		`any_of=[{"version":"27.0","image":"ghcr.io/cirruslabs/macos-golden-gate-xcode:27.0"},{"version":"26.5","image":"ghcr.io/cirruslabs/macos-tahoe-xcode:26.5"}]`)
	if got, err := d.KindThatCould(bg, w); err != nil || got != "a Mac with macOS 26 or newer" {
		t.Errorf("%q (%v)", got, err)
	}
}

func TestKindThatCould_Android(t *testing.T) {
	e := newBuildEnv(t)
	d := e.replica()
	w := e.android(d, 12288, nil)
	if got, err := d.KindThatCould(bg, w); err != nil || got != "" {
		t.Errorf("none was ever here: %q (%v)", got, err)
	}
	m := e.androidMac("mac-1", 1, 12288)
	m.Trusted, m.LastPollAt = true, d.now().Add(-time.Hour)
	e.here(0, m)
	want := "a computer that takes Android"
	if w.NeedsTrustedMac() {
		want = "a trusted computer that takes Android"
	}
	if got, err := d.KindThatCould(bg, w); err != nil || got != want {
		t.Errorf("%q (%v), want %q", got, err, want)
	}
}
