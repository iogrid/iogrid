//go:build linux

package main

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// WHOLE=1 SHORT=early, on an Android: its owner pauses the phone while his apps are still going onto it. He has removed none of them, so the
// service hears of none, and the next opening has them all.

func (g *green) early(its *owned) error {
	t := g.t
	for _, one := range []struct {
		name string
		all  []wanted
	}{{"with his one app", []wanted{its.first}}, {"with two apps, and the first one is in", []wanted{its.first, its.second}}} {
		t.fresh()
		t.anew()
		fmt.Printf("--- paused while they come: %s\n", one.name)
		if err := t.order(one.all...); err != nil {
			return err
		}
		v, err := t.open(one.all[0].File)
		if err != nil {
			return err
		}
		last := one.all[len(one.all)-1]
		if !v.installs(last.File) {
			return errors.New("the last app does not go onto the phone within two minutes")
		}
		err = v.close()
		t.verdict(v.count("the phone has its apps") == 0, "he has paused it before it had all of them")
		t.verdict(err == nil && t.service.Done() == `{"last_save":1}`, "the service hears of no app that he has removed: %s", t.service.Done())

		fmt.Println("--- and opened again")
		if v, err = its.opens(one.all...); err != nil { // it wants all of them on the phone
			return err
		}
		its.finds(v, "his first app opens", "sign-in", "NEW", "touches", "0", "shared", "NEW")
		t.verdict(v.close() == nil && t.service.Done() == `{"last_save":1}`, "it is saved at the end: %s", t.service.Done())
	}
	return t.newest("phone.data")
}

// installs waits until this file begins to go onto the phone. That takes a second or less, so it looks at the programs that run.
func (v *visit) installs(file string) bool {
	for end := time.Now().Add(2 * time.Minute); time.Now().Before(end); time.Sleep(2 * time.Millisecond) {
		all, _ := filepath.Glob("/proc/[0-9]*/cmdline")
		for _, one := range all {
			line, _ := os.ReadFile(one)
			if bytes.Contains(line, []byte("\x00install\x00")) && bytes.HasSuffix(line, []byte("/"+filepath.Base(file)+"\x00")) {
				return true
			}
		}
	}
	return false
}
