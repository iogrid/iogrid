//go:build linux

package main

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/iogrid/iogrid/demo-device/internal/android"
)

// WHOLE=1 SHORT=sizes, on an Android: a new phone of the size that a customer gets when he says none, and then the same phone in each other
// size. The page hears the new form, his apps are on the first page of the home screen, a finger finds them there, and what they saved is there.

func (g *green) sizes(its *owned) error {
	t := g.t
	defer func() { t.env, g.form = nil, android.Form{} }()
	more := []string{"sign-in", "NEW", "touches", "0", "shared", "NEW"}
	for _, size := range []string{"normal", "tablet", "small", "large", "tablet"} {
		fmt.Printf("--- as %q\n", size)
		g.form = android.Sized(size)
		t.env = []string{"DEMO_SIZE=" + size}
		v, err := its.opens(its.first, its.second)
		if err != nil {
			return err
		}
		var hello struct {
			Width, Height int
			Scale         float64
		}
		v.mu.Lock()
		err = json.Unmarshal(v.hello, &hello)
		v.mu.Unlock()
		t.verdict(err == nil && hello.Width == g.form.Width && hello.Height == g.form.Height && hello.Scale == float64(g.form.DPI)/160, "the page hears of the form: %+v", hello)
		division, _ := root("docker", "exec", "iogrid-phone", "/system/bin/sed", "-n", "/idp_grid_name/p", "/data/data/com.android.launcher3/shared_prefs/com.android.launcher3.prefs.xml")
		t.say("the launcher divides its pages: %s", division)
		its.finds(v, "his first app opens", more...)
		g.shot("his-app-as-" + size)
		time.Sleep(3 * time.Second)
		t.verdict(v.close() == nil && t.service.Done() == `{"last_save":1}`, "it is saved at the end: %s", t.service.Done())
		more = []string{"touches", "0"}
	}
	return nil
}
