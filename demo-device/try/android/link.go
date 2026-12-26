//go:build linux

package main

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// ourLinks is what the probe declares in its manifest.
const ourLinks = "iogrid-probe"

// link: what the visitor sends reaches the app as it is, also when the app has ended before. No line of it is read by the shell
// of the phone, and nobody else gets a link.
func (v *visitor) link() error {
	begin := ourLinks + "://connect?to=a&ask="
	mark := "/data/local/tmp/link-was-read"
	for i, one := range []struct {
		name, link string
		ended      bool // the app is not there any more
	}{
		{"a link", begin + "b", false},
		{"marks of a shell", begin + `b;$(touch ` + mark + "1)`touch " + mark + `2` + "`" + `';touch ` + mark + `3;'"*!|&#(end)`, false},
		{"2,048 letters", begin + strings.Repeat("x", 2048-len(begin)), false},
		{"an app that has ended", begin + "c", true},
	} {
		// A space ends a link: that a shell cannot read it has to hold without one too.
		link := strings.ReplaceAll(one.link, "touch ", "touch${IFS}")
		if one.ended {
			_, _ = shell("am force-stop " + probe)
			if !v.until(20*time.Second, func() bool { return v.state() == "app_stopped" }) {
				v.verdict(false, "the device does not say that the app has ended")
			}
		}
		at, is, took := v.opens(i+1, link)
		e, _ := hears(at, 10*time.Second, func(e event) bool { return e.what == "link" })
		v.verdict(is == "opened" && e.more == link, "%s: %q after %.0f ms, in the app after %.0f ms, as it is: %v", one.name, is, took, ms(e.at.Sub(at)), e.more == link)
		v.shot(fmt.Sprintf("link-%d", i+1))
	}
	said, _ := shell("ls " + mark + "* 2>/dev/null; echo end")
	v.verdict(strings.TrimSpace(said) == "end", "no shell has read the link")
	for i, link := range []string{"tel:5550100", "market://details", "nobody-has-this://a", "https://example.org/"} {
		at, is, _ := v.opens(100+i, link)
		time.Sleep(1500 * time.Millisecond)
		_, away := hears(at, 0, func(e event) bool { return e.what == "away" })
		scheme, _, _ := strings.Cut(link, ":")
		v.verdict(is == "not_of_this_app" && !away && strings.Contains(inFront(), probe), "%s does not open: %q, the app was away: %v: %s", scheme, is, away, inFront())
		v.shot(fmt.Sprintf("link-of-another-%d", i+1))
	}
	return nil
}

// opens sends a link and waits for what the device says of it.
func (v *visitor) opens(id int, link string) (at time.Time, is string, took float64) {
	message, _ := json.Marshal(map[string]any{"t": "link", "id": id, "link": link})
	at = v.send("%s", message)
	v.until(25*time.Second, func() bool {
		is = v.linked[id]
		took = ms(time.Since(at))
		return is != ""
	})
	return at, is, took
}
