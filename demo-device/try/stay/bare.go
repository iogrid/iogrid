package main

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"
)

// SHORT=bare: the phone of an owner who has brought no app. It opens at its home screen, is saved and comes back; his first app comes later, and
// when he takes it off again the phone stays. With WEB=1 he also uses its browser.

// withoutApps is one opening in a machine as new, with a list that has no app. The word for the first one says only which kind of phone it is.
func (t *trial) withoutApps(o ofOwner, name string) (*visit, error) {
	t.anew()
	t.list = filepath.Join(t.results, "apps.json")
	if err := os.WriteFile(t.list, []byte("[]"), 0o644); err != nil {
		return nil, err
	}
	v, err := t.open(t.app("there-is-none"))
	if err != nil {
		return nil, err
	}
	if err := v.ready(); err != nil {
		return nil, err
	}
	home := soon(10*time.Second, o.atHome)
	t.verdict(home, "%s: it begins at its home screen", name)
	if !home {
		v.looks("not-at-home")
	}
	t.verdict(len(o.has()) == 0, "it has no app but those of the system: %q", o.has())
	t.verdict(slices.Equal(v.buttons(), o.buttons()), "the page hears of the buttons %q", v.buttons())
	time.Sleep(3 * time.Second) // for its icons
	o.shot("without-any-app")
	return v, nil
}

func (t *trial) bare(o ofOwner, its *owned) error {
	saved := func(v *visit, want string) {
		t.verdict(v.close() == nil && t.service.Done() == want, "it is saved at the end: %s", t.service.Done())
	}
	fmt.Println("--- 1. a new phone without any app")
	v, err := t.withoutApps(o, "a new one")
	if err != nil {
		return err
	}
	if os.Getenv("WEB") != "" {
		if err := v.browses(o); err != nil {
			return err
		}
	}
	if err := o.lays("changed"); err != nil {
		t.verdict(false, "the owner changes a setting: %v", err)
	}
	time.Sleep(3 * time.Second)
	saved(v, `{"last_save":1}`)

	fmt.Println("--- 2. in a machine that is new")
	if v, err = t.withoutApps(o, "with what was saved"); err != nil {
		return err
	}
	t.verdict(o.lies() == "changed", "the setting of the phone itself is as he left it: %q", o.lies())
	saved(v, `{"last_save":1}`)

	fmt.Println("--- 3. his first app comes")
	if v, err = its.opens(its.first); err != nil {
		return err
	}
	t.verdict(o.lies() == "changed", "the setting of the phone itself is still there: %q", o.lies())
	its.finds(v, "a new app is empty", "sign-in", "NEW", "touches", "0", "shared", "NEW")
	time.Sleep(3 * time.Second)
	v.tap(3)
	saved(v, `{"last_save":1}`)

	fmt.Println("--- 4. and goes, with its data")
	if v, err = t.withoutApps(o, "without his last app"); err != nil {
		return err
	}
	t.verdict(o.lies() == "changed", "the setting of the phone itself is still there: %q", o.lies())
	saved(v, `{"last_save":1}`)

	fmt.Println("--- 5. the same app once more")
	if v, err = its.opens(its.first); err != nil {
		return err
	}
	sign := "NEW"
	if _, is := o.(*iPhone); is { // there the keychain keeps what an app had in it, also when the app is deleted, and it finds that again
		sign = "LOST-another-file"
	}
	its.finds(v, "it begins anew", "sign-in", sign, "touches", "0", "shared", "NEW")
	saved(v, `{"last_save":1}`)
	return t.newest("phone.data")
}
