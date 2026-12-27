package main

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"time"
)

// anew makes the machine a new one.
func (t *trial) anew() {
	if err := t.gone(); err != nil {
		t.verdict(false, "the machine is not as new: %v", err)
	}
}

func (t *trial) run() error {
	app, next, unsigned := t.app("keeper"), t.app("keeper-2"), t.app("keeper-unsigned")
	if err := t.prepare(); err != nil {
		return err
	}
	defer t.anew()
	if os.Getenv("SHORT") == "zone" {
		return t.zone(app)
	}
	short := os.Getenv("SHORT") != ""
	same := func(more ...string) map[string]string {
		want := map[string]string{"sign-in": "SAME", "database": "ok", "shared": "SAME"}
		for i := 0; i < len(more); i += 2 {
			want[more[i]] = more[i+1]
		}
		maps.Copy(want, t.wants(want["touches"]))
		return want
	}

	if short {
		fmt.Println("--- a short run: without 3, 6, 7 and 8")
	}
	if there, err := t.brought(filepath.Join(t.apps, "phone.data")); err != nil {
		t.verdict(false, "the phone of another machine: %v", err)
	} else if there {
		fmt.Println("--- the phone of another machine goes on in this one")
		t.anew()
		v, err := t.open(app)
		if err != nil {
			return err
		}
		if err := v.ready(); err != nil {
			t.verdict(false, "the phone of another machine: %v", err)
		} else {
			v.finds("on another machine the app finds all again", same())
			time.Sleep(5 * time.Second)
			before := v.gap(time.Now().Add(-4 * time.Second))
			v.tap(1)
			v.used(before)
		}
		t.verdict(v.close() == nil, "it is saved here, too")
		t.anew()
		t.fresh()
	}

	fmt.Println("--- 1. a new phone, saved while it is used and at its end")
	v, err := t.open(app)
	if err != nil {
		return err
	}
	if err := v.ready(); err != nil {
		return err
	}
	first := v.finds("a new phone is empty", map[string]string{"sign-in": "NEW", "touches": "0", "database": "ok", "shared": "NEW", "version": "1"})
	time.Sleep(5 * time.Second)
	before := v.gap(time.Now().Add(-4 * time.Second))
	v.tap(3)
	v.used(before)
	v.tap(2)
	t.verdict(v.close() == nil && t.service.Done() == `{"last_save":2}`, "it is saved at the end: %s", t.service.Done())
	if err := t.newest("phone.data"); err != nil {
		return err
	}
	t.compare()

	fmt.Println("--- 2. in a machine that is new")
	t.anew()
	if v, err = t.open(app); err != nil {
		return err
	}
	if err := v.ready(); err != nil {
		return err
	}
	v.finds("the app finds all again, also what it wrote when it left the glass", same("touches", "5", "note", "5", "left", "5", "phone", first["phone"]))
	time.Sleep(5 * time.Second)
	before = v.gap(time.Now().Add(-4 * time.Second))
	v.tap(2)
	v.used(before)
	saves := 3 // in this opening, the last two with it
	if !short {
		saves = 2
		v.tap(1)
		fmt.Println("--- 3. the Mac vanishes, one touch after that save")
		v.vanish()
		t.anew()
		if v, err = t.open(app); err != nil {
			return err
		}
		if err := v.ready(); err != nil {
			return err
		}
		v.finds("the state is that of the last save, and whole", same("touches", "7", "note", "7", "phone", first["phone"]))
	}

	fmt.Println("--- 4. somebody ends the program")
	v.tap(1)
	from := time.Now()
	n := len(t.service.Versions())
	_ = v.term()
	t.verdict(len(t.service.Versions()) == n+2 && t.service.Done() == fmt.Sprintf(`{"last_save":%d}`, saves), "it saves at once, and then in order: %.1f s, %s", time.Since(from).Seconds(), t.service.Done())

	fmt.Println("--- 5. the next version of the app")
	t.anew()
	if v, err = t.open(next); err != nil {
		return err
	}
	if err := v.ready(); err != nil {
		return err
	}
	v.finds("it finds what the one before has left", same("touches", "8", "left", "8", "version", "2", "phone", first["phone"]))
	v.tap(1) // as before the other ends: what is done last has to be there the next time
	t.verdict(v.close() == nil, "it is saved")
	if short {
		return nil
	}
	fmt.Println("--- 6. and back to the version before it")
	t.anew()
	if v, err = t.open(app); err != nil {
		return err
	}
	if err := v.ready(); err != nil {
		t.verdict(false, "%v", err)
	} else {
		v.finds("the phone takes an older version on this phone, with the data", same("touches", "9", "left", "9", "version", "1"))
		v.tap(1)
	}
	_ = v.close()

	fmt.Println("--- 7. data that is no good")
	t.anew()
	versions := t.service.Versions()
	broken := versions[len(versions)-1]
	broken.Package = append([]byte(nil), broken.Package...)
	broken.Package[len(broken.Package)/2] ^= 1
	t.service.Keep(broken)
	if v, err = t.open(app); err != nil {
		return err
	}
	err = v.over(v.from)
	t.verdict(err != nil && t.service.Done() == `{"last_save":0,"why":"unreadable"}` && t.off(), "no phone starts with it: %s", t.service.Done())
	address, key := t.service.OpenWith(len(versions))
	if v, err = t.openAt(app, address, key); err != nil {
		return err
	}
	if err := v.ready(); err != nil {
		return err
	}
	v.finds("the owner opens it with the version before", same("touches", "10", "left", "10"))
	_ = v.close()

	fmt.Println("--- 8. an app that nobody has signed")
	t.fresh()
	for i, want := range []map[string]string{{"sign-in": "NEW"}, {"sign-in": "SAME", "database": "ok"}} {
		t.anew()
		if v, err = t.open(unsigned); err != nil {
			return err
		}
		if err := v.ready(); err != nil {
			t.verdict(false, "opening %d of an app without a signature: %v", i+1, err)
			break
		}
		v.finds(fmt.Sprintf("opening %d of an app without a signature", i+1), want)
		_ = v.close()
	}
	return nil
}
