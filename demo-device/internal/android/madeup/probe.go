package madeup

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// The app of the trial (try/android/probe), so that the trial itself can be tried without a phone. It says what has arrived in it.

const probe = "org.iogrid.probe"

func probeSays(format string, args ...any) error {
	f, err := os.OpenFile(filepath.Join(os.Getenv(folderName), "probe"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	_, err = fmt.Fprintf(f, "%d %s\n", time.Now().UnixMilli(), fmt.Sprintf(format, args...))
	return err
}

// probeOpens reads the link as a shell does, and tells it.
func probeOpens(words string) error {
	link := strings.ReplaceAll(strings.TrimSuffix(strings.TrimPrefix(words, "'"), "' -p '"+probe+"'"), `'\''`, "'")
	if !strings.HasPrefix(link, "iogrid-probe:") {
		return errors.New("Error: Activity not started, unable to resolve Intent { act=android.intent.action.VIEW }")
	}
	return probeSays("link %s", link)
}

// probeDoes is am start --es way WHAT.
func probeDoes(way string, line string) error {
	if err := probeSays("did %s", way); err != nil {
		return err
	}
	switch way {
	case "link", "settings", "dial", "store", "share", "file", "ask", "home":
		// What is over the app goes by itself, as our sign does.
		if err := say("front", "org.iogrid.phone/org.iogrid.phone.Sign"); err != nil {
			return err
		}
		return say("sign until", time.Now().Add(2500*time.Millisecond).Format(time.RFC3339Nano))
	case "wide":
		return say("wide", "yes")
	case "upright":
		return say("wide", "")
	case "moves":
		return say("moves", "yes")
	case "web":
		return probeSays("web a browser")
	case "net":
		_, places, _ := strings.Cut(line, "--es places ")
		for place := range strings.SplitSeq(strings.TrimSpace(places), ",") {
			word := "shut"
			if place == "1.1.1.1:443" {
				word = "open"
			}
			if err := probeSays("%s %s", word, place); err != nil {
				return err
			}
		}
	case "crash":
		return errors.Join(say("runs", ""), say("front", "org.iogrid.phone/org.iogrid.phone.Home"))
	}
	return nil
}

// probeBack ends what is over the app when its time has come.
func probeBack() {
	until, err := time.Parse(time.RFC3339Nano, asks("sign until"))
	if err == nil && time.Now().After(until) {
		_ = say("sign until", "")
		_ = say("front", probe+"/"+probe+".Main")
	}
}
