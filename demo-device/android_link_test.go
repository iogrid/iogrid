//go:build linux

package main

import (
	"slices"
	"strings"
	"testing"

	"github.com/iogrid/iogrid/demo-device/internal/android/madeup"
	"github.com/iogrid/iogrid/demo-device/internal/wire"
)

func views(phone *madeup.Phone) (all []string) {
	for _, c := range phone.Calls() {
		if strings.HasPrefix(c, "adb shell am start -a android.intent.action.VIEW ") {
			all = append(all, c)
		}
	}
	return all
}

func TestAndroidLink(t *testing.T) {
	w := newGreen(t, theApp)
	w.inJPEG()
	w.until("the app runs", isState(running))
	w.send(linkMessage(1, badLink))
	w.until("it is opened", isLinked(1, wire.Opened))
	w.phone.Say("link", "there")
	w.send(linkMessage(2, badLink))
	w.until("it is opened in the one that runs", isLinked(2, wire.Opened))
	w.phone.Say("link", "nobody")
	w.send(linkMessage(3, badLink))
	w.until("the app has no such link", isLinked(3, wire.NotOfThisApp))
	w.phone.Say("link", "refused")
	w.send(linkMessage(4, badLink))
	w.until("Android refuses it", isLinked(4, wire.Failed))
	w.send(linkMessage(5, "content://secret/1"))
	w.until("no app has this one", isLinked(5, wire.NotOfThisApp))
	w.send(linkMessage(6, "https://example.com/secret"))
	w.until("a visitor gets no page of the web", isLinked(6, wire.NotOfThisApp))
	if w.demo.device.Browser {
		t.Error("the page hears of a browser")
	}
	must(t, w.end())

	want := `adb shell am start -a android.intent.action.VIEW -d '` + strings.ReplaceAll(badLink, "'", `'\''`) + `' -p '` + shop + `'`
	if got := views(w.phone); !slices.Equal(got, []string{want, want, want, want}) {
		t.Errorf("Android was asked %q", got)
	}
	if said := w.log.String(); strings.Contains(said, "secret") || strings.Contains(said, "shop-app") || !strings.Contains(said, "a link does not open: exit status") {
		t.Errorf("the log: %s", said)
	}
}

// An app that has stopped is started first, and then it gets the link.
func TestAndroidLinkStartsTheApp(t *testing.T) {
	w := newGreen(t, theApp)
	w.inJPEG()
	w.until("the app runs", isState(running))
	w.phone.Crash()
	w.until("the app has stopped", isState(appStopped))
	w.send(linkMessage(1, badLink))
	w.until("the app starts", isState(launching))
	w.until("the app runs again", isState(running))
	w.until("it is opened", isLinked(1, wire.Opened))
	must(t, w.end())
}
