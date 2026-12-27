package android

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
)

// The home screen of the owner shows his apps on its first page. An app that comes over adb gets no icon from the launcher at all, only a place
// in the list of all apps, and one that comes "by its user" (install reason 4) gets it on the second page. So the icons go into
// the launcher's own list, and it begins anew with that. All of it is measured with the one image that we have: Android 14, Launcher3.

const (
	launcher = "com.android.launcher3"
	desktop  = -100 // the pages of the home screen, and not the row that stays below them
)

// Grid is how the launcher divides its pages, in its own word. Each has its own list of icons. MEASURED on 27 December 2026: a phone that began
// small or normal has 4 by 4 in each size, and a tablet 6 by 5. The launcher decides that itself and has 5 by 5 in its table, too, so we ask it.
type Grid string

const (
	usualGrid  Grid = "4_by_4" // of each phone from the time when all had one size
	tabletGrid Grid = "6_by_5"
)

type division struct {
	list          string
	columns, rows int
}

var grids = map[Grid]division{ // READ in its device_profiles.xml
	usualGrid:  {"launcher_4_by_4.db", 4, 4},
	"5_by_5":   {"launcher.db", 5, 5},
	tabletGrid: {"launcher_6_by_5.db", 6, 5},
}

// tablet is where Android begins to call it one.
func (f Form) tablet() bool { return min(f.Width, f.Height)*160/f.DPI >= 600 }

const ofLauncher = "/data/data/" + launcher

// LauncherTakes is how long the launcher may need after Android's start until it says how it divides its pages. Shorter in tests.
var LauncherTakes = 10 * time.Second

// divides asks the launcher. What it says from before counts only when it can be for this phone: the word is changed when the launcher begins.
func (p *Phone) divides(ctx context.Context) (is Grid, err error) {
	for from := time.Now(); ; wait(ctx, 200*time.Millisecond) {
		said, wrong := p.Root(ctx, time.Minute, `sed -n 's/.*name="idp_grid_name">\([^<]*\)<.*/\1/p' `+ofLauncher+"/shared_prefs/"+launcher+".prefs.xml")
		is = Grid(strings.TrimSpace(said))
		if _, known := grids[is]; wrong == nil && known && (is == tabletGrid) == p.tablet() {
			return is, nil
		}
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		if time.Since(from) > LauncherTakes {
			return "", errors.Join(fmt.Errorf("the launcher does not say how it divides its pages: %.80q", said), wrong)
		}
	}
}

// asInit is the environment that Android's first process gives to all that it starts. docker exec has none of it, and sqlite3 ends without it
// (exit status 134).
const asInit = `while read -r what name value; do [ "$what" = export ] && export "$name=$value"; done < /init.environ.rc
`

type cell struct{ page, x, y int }

// Icons puts these apps onto the home screen, each in the first free place, and adds them to Placed. One that has got its icon there before is
// left alone: where that is, or that he has taken it away, he has decided himself. The home screen of another division has none of them.
func (p *Phone) Icons(ctx context.Context, apps []string) error {
	if len(apps) == 0 {
		return nil
	}
	now, err := p.divides(ctx)
	if err != nil {
		return err
	}
	placed := p.Placed
	if now != p.Grid && (now != usualGrid || p.Grid != "") {
		placed = nil
	}
	apps = slices.DeleteFunc(slices.Clone(apps), func(app string) bool { return slices.Contains(placed, app) })
	if len(apps) == 0 {
		return nil
	}
	is := grids[now]
	is.list = ofLauncher + "/databases/" + is.list
	said, err := p.listed(ctx, is.list)
	if err != nil {
		return fmt.Errorf("the launcher has no list of its icons: %w", err)
	}
	taken, there := map[cell]bool{}, ""
	for x := range is.columns { // the search bar of the first page is in no list
		taken[cell{0, x, 0}] = true
	}
	for line := range strings.Lines(said) {
		words := strings.SplitN(strings.TrimSpace(line), "|", 7)
		var at [6]int
		for i := range at {
			if len(words) == 7 {
				at[i], err = strconv.Atoi(words[i])
			}
			if len(words) != 7 || err != nil {
				return fmt.Errorf("the list of icons has a line %.200q", line)
			}
		}
		there += words[6] + "\n"
		for x := at[2]; at[0] == desktop && x < min(at[2]+at[4], is.columns); x++ {
			for y := at[3]; y < min(at[3]+at[5], is.rows); y++ {
				taken[cell{at[1], x, y}] = true
			}
		}
	}
	entries, done := "", []string(nil)
	for _, app := range apps {
		if strings.Contains(there, ";component="+app+"/") {
			done = append(done, app)
			continue
		}
		starts, err := p.who(ctx, icons+" -p "+app)
		if err != nil {
			return err
		}
		if len(starts) == 0 || packageOf(starts[0]) != app { // it is not in the phone
			continue
		}
		at := is.free(taken)
		taken[at] = true
		done = append(done, app)
		entries += fmt.Sprintf("insert into favorites (_id,title,intent,container,screen,cellX,cellY,spanX,spanY,itemType) select coalesce(max(_id),0)+1,'',"+
			"'#Intent;action=android.intent.action.MAIN;category=android.intent.category.LAUNCHER;launchFlags=0x10200000;package=%s;component=%s;end',"+
			"%d,%d,%d,%d,1,1,0 from favorites;", app, starts[0], desktop, at.page, at.x, at.y)
	}
	if entries == "" {
		p.Grid, p.Placed = now, append(placed, done...)
		return nil
	}
	_, err = p.Root(ctx, time.Minute, asInit+"sqlite3 -cmd '.timeout 5000' "+is.list+" '"+strings.ReplaceAll("begin immediate;"+entries+"commit;", "'", `'\''`)+"' && am force-stop "+launcher)
	if err != nil {
		return errors.Join(errors.New("the icons are not on the home screen"), err)
	}
	p.Grid, p.Placed = now, append(placed, done...)
	return nil
}

// listed reads the list. A new one is empty until the launcher has put Android's own icons there, and it would throw away what is there
// before that.
func (p *Phone) listed(ctx context.Context, list string) (said string, err error) {
	for from := time.Now(); ; wait(ctx, 200*time.Millisecond) {
		// sqlite3 would make a list that is not there, and the launcher could do nothing with it.
		said, err = p.Root(ctx, time.Minute, asInit+"[ -s "+list+" ] && sqlite3 "+list+" 'select container, screen, cellX, cellY, spanX, spanY, intent from favorites'")
		if strings.TrimSpace(said) != "" && err == nil || ctx.Err() != nil || time.Since(from) > LauncherTakes {
			return said, err
		}
	}
}

// free is the first place where nothing is, page after page.
func (g division) free(taken map[cell]bool) cell {
	for page := 0; ; page++ {
		for y := range g.rows {
			for x := range g.columns {
				if one := (cell{page, x, y}); !taken[one] {
					return one
				}
			}
		}
	}
}
