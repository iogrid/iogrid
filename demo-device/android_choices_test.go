//go:build linux

package main

import (
	"strings"
	"testing"
	"time"

	"github.com/iogrid/iogrid/demo-device/internal/android"
	"github.com/iogrid/iogrid/demo-device/internal/android/madeup"
	depot "github.com/iogrid/iogrid/demo-device/internal/keep/madeup"
)

const (
	writes = "docker exec iogrid-phone /system/bin/sh -c export PATH=/system/bin; cmd appops write-settings && dumpsys usagestats flush"
	unsure = "what Android has only in its memory may not be in this save"
	waited = "s more, for what he has chosen last"
)

// choices are one of each kind that Android writes to its disk at another time. Only when an app was used changes by itself.
var choices = map[string]string{"modes": "files over", "used": "today", "battery": "org.example.notes", "rights": "camera place", "shut": "com.android.gallery3d"}

// quick is a phone in which a second of Android is a tenth of one.
func quick(p *madeup.Phone) { p.Say("times", "100ms") }

// taps is a touch of the owner, which has reached his phone.
func taps(o *opening) {
	o.t.Helper()
	o.send(`{"t":"touch","phase":"down","x":0.5,"y":0.25,"id":0}`, `{"t":"touch","phase":"up","x":0.5,"y":0.25,"id":0}`)
	o.phone.Has("eye: touch down", "eye: touch up")
}

// hasAll wants what he has chosen last in the next opening.
func hasAll(t *testing.T, o *opening, want map[string]string) {
	t.Helper()
	for what, value := range want {
		if is := o.phone.Chosen(what); is != value {
			t.Errorf("%s: %q and not %q", what, is, value)
		}
	}
}

// What the owner allows an app in the settings, or chooses there, Android has only in its memory at first: some of it for half an hour. It is
// in the next opening all the same, also when he closes his phone at once.
func TestChoicesStay(t *testing.T) {
	forms := map[string]func(t *testing.T, service *depot.Service) *opening{
		"locked to one app": func(t *testing.T, service *depot.Service) *opening { return opens(t, service, theApp, quick).opened() },
		"whole":             func(t *testing.T, service *depot.Service) *opening { return home(t, service, apps(theApp), quick) },
		"behind his screen lock": func(t *testing.T, service *depot.Service) *opening {
			o := home(t, service, apps(theApp), quick)
			o.phone.Say("lock", "1234")
			return o
		},
	}
	for name, form := range forms {
		t.Run(name, func(t *testing.T) {
			service := newPhones(t)
			android.AtRest = 1100 * time.Millisecond // newPhones takes it back
			o := form(t, service)
			for what, value := range choices {
				o.phone.Chooses(what, value)
			}
			taps(o)
			o.ends(`{"last_save":1}`)
			o.phone.Has(writes, "docker stop --time 2 iogrid-phone", "sudo -n "+self(t)+" keep take")
			if log := o.log.String(); !strings.Contains(log, waited) || strings.Contains(log, unsure) {
				t.Error("the log says something else")
			}
			next := form(t, service)
			hasAll(t, next, choices)

			// What he takes back stays so: else an app would have it again without having been asked for.
			for what := range choices {
				next.phone.Chooses(what, "")
			}
			taps(next)
			next.ends(`{"last_save":1}`)
			last := form(t, service)
			hasAll(t, last, map[string]string{"modes": "", "used": "", "battery": "", "rights": "", "shut": ""})
			last.ends(`{"last_save":1}`)
		})
	}
}

// The Mac vanishes after a save in between.
func TestChoicesInSaveBetween(t *testing.T) {
	service := newPhones(t)
	service.Every = 1
	android.AtRest = 3300 * time.Millisecond // a second of this Android is 0.3 s: without a rest the save comes long before the last of them
	o := home(t, service, apps(theApp), func(p *madeup.Phone) { p.Say("times", "300ms") })
	for what, value := range choices {
		o.phone.Chooses(what, value)
	}
	taps(o)
	o.phone.Has(writes, "sudo -n "+self(t)+" keep copy", "docker pause iogrid-phone")
	arrives(func() bool { return len(service.Versions()) > 0 })
	o.versions(1)
	address, phoneKey := service.Open() // from here on nothing of the old machine counts
	o.stop()
	_ = o.wait()
	ofOwner = nil
	next := opensAt(t, service, address, phoneKey, theApp, quick, func(p *madeup.Phone) { ofOwner = apps(theApp)(p) }).opened()
	hasAll(t, next, choices)
	next.ends(`{"last_save":1}`)
}

// Somebody ends the program, and there may be only seconds: nobody waits, but Android writes what it would keep for half an hour.
func TestChoicesWhenProgramEnds(t *testing.T) {
	service := newPhones(t)
	android.AtRest, service.Ends = 6*time.Second, 60 // there would be time enough to wait
	o := home(t, service, apps(theApp), quick)
	for what, value := range choices {
		o.phone.Chooses(what, value)
	}
	taps(o)
	begun := time.Now()
	o.stop()
	_ = o.wait()
	if long := time.Since(begun); long > 5*time.Second || service.Done() != `{"last_save":2}` {
		t.Errorf("the end takes %v, and the last word is %s", long, service.Done())
	}
	o.phone.Has(writes, "docker pause iogrid-phone", writes, "docker stop --time 2 iogrid-phone")
	next := home(t, service, apps(theApp), quick)
	hasAll(t, next, map[string]string{"modes": choices["modes"], "used": choices["used"]})
	next.ends(`{"last_save":1}`)
}

// Android does not write: the log says it, and the phone is saved all the same.
func TestAndroidDoesNotWrite(t *testing.T) {
	for _, says := range []string{"no", "says nothing"} {
		t.Run(says, func(t *testing.T) {
			service := newPhones(t)
			o := home(t, service, apps(theApp), func(p *madeup.Phone) { p.Say("writes", says) })
			o.ends(`{"last_save":1}`)
			if !strings.Contains(o.log.String(), unsure) {
				t.Error("the log does not say it")
			}
		})
	}
}

// Somebody ends the program while Android does not answer. The save at once is for the few seconds that there may be, so it gives up soon.
func TestProgramEndsWhileAndroidHangs(t *testing.T) {
	service := newPhones(t)
	service.Ends = 60
	o := home(t, service, apps(theApp), func(p *madeup.Phone) { p.Say("writes", "hangs") })
	begun := time.Now()
	o.stop()
	arrives(func() bool { return len(service.Versions()) > 0 })
	if long := time.Since(begun); long > android.ToOrder-time.Second {
		t.Errorf("the save at once comes after %v", long)
	}
	_ = o.wait()
	if service.Done() != `{"last_save":2}` || !strings.Contains(o.log.String(), unsure) {
		t.Errorf("the last word is %s", service.Done())
	}
}

// Nobody waits for a phone that was not touched, or not for a while, and the wait never takes the time that the save needs.
func TestRestAtTheEnd(t *testing.T) {
	if android.AtRest <= 10*time.Second {
		t.Errorf("Android writes some things 10 s after the choice, and the phone rests for %v", android.AtRest)
	}
	for name, one := range map[string]struct {
		rest  time.Duration
		ends  int
		touch bool
		since time.Duration
		waits bool
		most  time.Duration
	}{
		"not touched":      {5 * time.Second, 30, false, 0, false, 4 * time.Second},
		"a while ago":      {700 * time.Millisecond, 30, true, time.Second, false, 4 * time.Second},
		"touched just now": {time.Second, 30, true, 0, true, 5 * time.Second},
		"little time":      {time.Minute, 8, true, 0, true, 5 * time.Second},
	} {
		t.Run(name, func(t *testing.T) {
			service := newPhones(t)
			android.AtRest, service.Ends = one.rest, one.ends
			o := home(t, service, apps(theApp))
			if one.touch {
				taps(o)
			}
			time.Sleep(one.since)
			begun := time.Now()
			o.ends(`{"last_save":1}`)
			if long := time.Since(begun); long > one.most || one.waits && long < min(one.rest, time.Second)-200*time.Millisecond {
				t.Errorf("the end takes %v", long)
			}
			if strings.Contains(o.log.String(), waited) != one.waits {
				t.Errorf("it waits, or not: %v is expected", one.waits)
			}
		})
	}
}
