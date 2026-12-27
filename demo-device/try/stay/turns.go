//go:build linux

package main

import (
	"cmp"
	"compress/gzip"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/iogrid/iogrid/demo-device/internal/android"
)

// WHOLE=1 SHORT=turns, on an Android: only what can go wrong when a phone becomes a tablet and a phone again, many times in one order, so that it is
// known how often it does. Its owner moves an icon in each opening as a phone, and it has to be there in the next one. Of each opening that is bad,
// and of the first good one of each kind, the results have what Android and its launcher say themselves. TURNS are the sizes, a word "new" begins
// with another phone, and "held-tablet" is one whose home screen gets no picture by itself.

const usualTurns = "new small tablet normal tablet normal tablet new small tablet normal tablet small tablet new small tablet large tablet normal tablet"

func (g *green) byTurns(its *owned) error {
	t := g.t
	defer func() { t.env, g.form = nil, android.Form{} }()
	keeper, _ := g.names()
	spots := []string{"3|2", "2|3", "1|2", "0|3"}
	const first = "-100|0|0|1"
	black, healed, tablets, lost, moves, n, at, kept := 0, 0, 0, 0, 0, 0, first, map[string]bool{}
	for _, size := range strings.Fields(cmp.Or(os.Getenv("TURNS"), usualTurns)) {
		if size == "new" {
			t.fresh()
			at = first
			continue
		}
		n++
		size, isHeld := strings.CutPrefix(size, "held-")
		fmt.Printf("--- %d. as %q, held back: %v\n", n, size, isHeld)
		if isHeld {
			go holds()
		}
		g.form, t.env = android.Sized(size), []string{"DEMO_SIZE=" + size}
		v, err := its.opens(its.first, its.second)
		if err != nil {
			return err
		}
		bad, name := false, fmt.Sprintf("%02d-%s", n, size)
		if size == "tablet" {
			tablets++
		}
		switch anew := v.count("its launcher begins anew"); {
		case isHeld:
			t.verdict(anew == 1, "the home screen was held back, and has begun anew %d times", anew)
		case anew > 0:
			healed++
			g.tells(name + "-healed")
		}
		if len(g.inView()) != 2 {
			bad = true
			black++
			g.tells(name + "-black")
			said, _ := inRoot("p=$(pidof com.android.launcher3); echo \"the launcher is $p\"; logcat -d -b main,system,crash,events -v threadtime | grep -E \" ($(echo $p | tr ' ' '|')) |com.android.launcher3\" | grep -v 'I sm_\\|D EGL\\|Gralloc' | cut -c1-330 | tail -170; " +
				"dumpsys window | grep -E 'mCurrentFocus|mFocusedApp|WallpaperTarget|launcher3.*(Window|Surface)|mDrawState|mHasSurface' | cut -c1-200 | head -40; debuggerd -j $(echo $p | cut -d' ' -f1) | grep -A22 -E '\"(main|launcher-loader|.*[Ll]oader.*|UiThreadHelper)\"' | cut -c1-200 | head -90")
			fmt.Println(said)
			_, _ = on("am start -a android.settings.SETTINGS")
			g.shot("black-then-settings")
			v.goesHome(g)
			time.Sleep(2 * time.Second)
			t.say("after an app and Home it has %q", g.inView())
			g.shot("black-then-home")
			_, err := inRoot("am force-stop com.android.launcher3")
			time.Sleep(4 * time.Second)
			t.say("when the launcher has begun anew (%v) it has %q", err, g.inView())
			g.shot("black-then-anew")
		}
		g.copies(name + "-1") // before anybody opens its list from outside
		has := g.icons()
		if size != "tablet" {
			if has[keeper] != at {
				bad = true
				lost++
			}
			t.verdict(has[keeper] == at, "the icon is where its owner has put it: %s, and not %s", has[keeper], at)
			x, y, _ := strings.Cut(spots[moves%len(spots)], "|")
			moves++
			at = "-100|0|" + x + "|" + y
			said, err := inRoot(fmt.Sprintf(itsList+`"update favorites set screen=0,cellX=%s,cellY=%s where intent like '%%;component=org.iogrid.keeper/%%'; select changes();" && am force-stop com.android.launcher3`, x, y))
			t.say("moved to %s: %q, %v; the list says %s", at, strings.TrimSpace(said), err, g.icons()[keeper])
			t.verdict(soon(15*time.Second, g.atHome), "the home screen is back")
			t.say("with the home screen it says %s", g.icons()[keeper])
			time.Sleep(3 * time.Second)
			t.verdict(g.icons()[keeper] == at, "before the phone closes it says %s", g.icons()[keeper])
		}
		if kind := size == "tablet"; bad || !kept[fmt.Sprint(kind, n > 2)] {
			kept[fmt.Sprint(kind, n > 2)] = true
			g.tells(name)
		}
		if err := v.close(); err != nil {
			return err
		}
		g.copies(name + "-2-off")
	}
	t.verdict(black == 0, "%d of %d openings have no home screen, %d of them as a tablet", black, n, tablets)
	t.say("%d home screens had no picture by themselves, and have begun anew", healed)
	t.verdict(lost == 0, "%d of %d icons were not where their owner has put them", lost, moves)
	return nil
}

// holds takes the picture away from the launcher that begins next: it is stopped as soon as it has its window.
func holds() {
	for end := time.Now().Add(time.Minute); time.Now().Before(end); time.Sleep(100 * time.Millisecond) { // the phone is there a few seconds later
		if _, err := inRoot("until logcat -d -b events | grep -q 'wm_on_create_called.*QuickstepLauncher'; do sleep 0.02; done; kill -STOP $(pidof com.android.launcher3)"); err == nil {
			return
		}
	}
}

// What the launcher says when it takes another list, or empties one.
var ofList = regexp.MustCompile(`GridSizeMigrationUtil: (Migration is|Error)|migrateGridIfNeeded|resetting launcher database|LauncherProvider: loading default|am_crash|am_anr|am_proc_died.*launcher|SQLite.*Exception`)

// tells keeps what Android says of its home screen.
func (g *green) tells(name string) {
	folder := filepath.Join(g.t.results, "tells")
	if err := os.MkdirAll(folder, 0o755); err != nil {
		g.t.say("%v", err)
	}
	for what, order := range map[string]string{
		"logcat":   "logcat -d -b main,system,crash,events -v threadtime",
		"window":   "dumpsys window",
		"glass":    "dumpsys SurfaceFlinger",
		"activity": "dumpsys activity activities; dumpsys activity com.android.launcher3; dumpsys activity processes com.android.launcher3",
		"stacks":   "debuggerd -j $(pidof com.android.launcher3); ps -A -o PID,PPID,STIME,NAME | grep -E 'launcher|systemui|system_server'",
	} {
		said, err := inRoot(order)
		if err != nil {
			said += "\n" + err.Error()
		}
		if err := zipped(filepath.Join(folder, name+"-"+what+".gz"), said); err != nil {
			g.t.say("%v", err)
		}
	}
	g.shot("tells-" + name)
}

// copies keeps the launcher's lists and words as they lie there. A list that somebody opens from outside is another one afterwards, or is made.
func (g *green) copies(name string) {
	folder := filepath.Join(g.t.results, "tells", name)
	if err := os.MkdirAll(folder, 0o755); err != nil {
		g.t.say("%v", err)
	}
	for _, part := range []string{"databases", "shared_prefs", "files"} {
		if _, err := root("cp", "-r", "--preserve=mode,ownership,timestamps", filepath.Join(android.Data, "data/com.android.launcher3", part), folder); err != nil {
			g.t.say("%v", err)
		}
	}
	said, _ := root("ls", "-lanR", "--time-style=full-iso", folder)
	_ = os.WriteFile(folder+"-list.txt", []byte(said), 0o644)
	if _, err := root("chmod", "-R", "a+rX", folder); err != nil {
		g.t.say("%v", err)
	}
	said, _ = inRoot("logcat -d -b main,system,crash,events -v threadtime | grep -iE 'launcher|sqlite|am_proc|am_kill|am_crash|am_anr|wm_restart|wm_relaunch|wallpaper'")
	if err := zipped(folder+"-logcat.gz", said); err != nil {
		g.t.say("%v", err)
	}
	for line := range strings.Lines(said) {
		if ofList.MatchString(line) {
			fmt.Printf("  %.300s\n", strings.TrimSpace(line))
		}
	}
}

func zipped(file, text string) error {
	out, err := os.Create(file)
	if err != nil {
		return err
	}
	zip := gzip.NewWriter(out)
	_, err = zip.Write([]byte(text))
	return cmp.Or(err, zip.Close(), out.Close())
}
