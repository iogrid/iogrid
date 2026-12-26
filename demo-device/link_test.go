package main

import (
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/iogrid/iogrid/demo-device/internal/wire"
)

// An app that has links: its own, one that no app can have for itself, and one of iOS.
const appLinks = `<key>CFBundleURLTypes</key><array><dict><key>CFBundleURLSchemes</key><array>` +
	`<string>Shop-App</string><string>https</string><string>calendar</string></array></dict></array>`

// A link with all that a shell would read. Nothing of it may stand in a log.
const badLink = "shop-app://pay?to='\"$(touch${IFS}secret)`id`;reboot&&x|y>z\\*#~"

func linkMessage(id int, link string) string {
	raw, _ := json.Marshal(map[string]any{"t": "link", "id": id, "link": link})
	return string(raw)
}

func isLinked(id int, is string) func(got) bool {
	return func(g got) bool {
		return g.message["t"] == "link" && g.message["id"] == float64(id) && g.message["is"] == is
	}
}

func opened(calls []string) (links []string) {
	for _, c := range calls {
		if _, link, ok := strings.Cut(c, "xcrun simctl openurl "); ok {
			_, link, _ = strings.Cut(link, " ") // behind the phone
			links = append(links, link)
		}
	}
	return links
}

func TestLink(t *testing.T) {
	t.Setenv("STAND_IN_INFO", appLinks)
	w := newWorld(t)
	w.connected()
	w.until("running", isState(running))
	long := "shop-app:" + strings.Repeat("a", mostOpened-len("shop-app:"))
	for i, link := range []string{badLink, long, "SHOP-APP:x"} {
		w.send(linkMessage(i+1, link))
		w.until("it is opened", isLinked(i+1, wire.Opened))
	}
	for i, link := range []string{"https://example.com/secret", "other://secret", "secret", "-secret:x", "javascript:secret"} {
		w.send(linkMessage(i+11, link))
		w.until("it is not of this app", isLinked(i+11, wire.NotOfThisApp))
	}
	w.send(linkMessage(21, long+"a"))
	w.until("iOS would cut it", isLinked(21, wire.Failed))
	if got := opened(w.calls()); !slices.Equal(got, []string{badLink, long, "SHOP-APP:x"}) {
		t.Errorf("iOS got %q", got)
	}
	must(t, w.end())
	if said := w.log.String(); strings.Contains(said, "secret") || strings.Contains(said, "aaaa") || strings.Contains(said, "shop-app") ||
		!strings.Contains(said, "a link for the app: opened") {
		t.Errorf("the log: %s", said)
	}
}

// An app that has stopped is started first, and then it gets the link.
func TestLinkStartsTheApp(t *testing.T) {
	t.Setenv("STAND_IN_INFO", appLinks)
	w := newWorld(t)
	w.connected()
	w.until("running", isState(running))
	w.demo.mu.Lock()
	pid := w.demo.pid
	w.demo.mu.Unlock()
	must(t, syscall.Kill(pid, syscall.SIGKILL))
	w.until("the app has stopped", isState(appStopped))
	w.send(linkMessage(1, "other:secret")) // for this one nothing starts
	w.until("it is not of this app", isLinked(1, wire.NotOfThisApp))
	w.send(linkMessage(2, badLink))
	w.until("the app starts", isState(launching))
	w.until("the app runs again", isState(running))
	w.until("it is opened", isLinked(2, wire.Opened))
	must(t, w.end())
}

func TestLinkFails(t *testing.T) {
	t.Setenv("STAND_IN_INFO", appLinks)
	t.Setenv("STAND_IN_LINK", "fails") // and says why, with the link
	w := newWorld(t)
	w.connected()
	w.until("running", isState(running))
	w.send(linkMessage(7, badLink))
	w.until("it has failed", isLinked(7, wire.Failed))
	must(t, w.end())
	if said := w.log.String(); strings.Contains(said, "secret") || strings.Contains(said, "shop-app") || !strings.Contains(said, "iOS does not open a link: exit status") {
		t.Errorf("the log: %s", said)
	}
}

// The apps that count are given: one of them has to declare the link, and no program of iOS may.
func TestDeclared(t *testing.T) {
	t.Setenv("STAND_IN_INFO", appLinks)
	folder := standInsFor(t)
	must(t, ditto([]string{"-x", "-k", filepath.Join(folder, "no zip"), folder}))
	app, none := filepath.Join(folder, "Shop.app"), filepath.Join(folder, "None.app")
	p := &phone{others: []program{{}, {info: map[string]any{"CFBundleURLTypes": []any{map[string]any{"CFBundleURLSchemes": []any{"Calendar"}}}}}}}
	for _, c := range []struct {
		scheme string
		apps   []string
		want   bool
	}{
		{"shop-app", []string{app}, true}, {"shop-app", []string{none, app}, true}, {"shop-app", []string{none}, false}, {"shop-app", nil, false},
		{"shop", []string{app}, false}, {"calendar", []string{app}, false},
	} {
		if got := p.declared(t.Context(), c.scheme, c.apps...); got != c.want {
			t.Errorf("%s in %q: %v", c.scheme, c.apps, got)
		}
	}
}
