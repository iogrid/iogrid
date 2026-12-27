package android

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"regexp"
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
	desktop  = -100 // the pages of the home screen
	below    = -101 // the row that stays below them
)

// Grid is how the launcher divides its pages, in its own word. Each has its own list of icons. MEASURED on 27 December 2026: a new phone has 4 by 4
// in each size and keeps that in another one, and a tablet has 6 by 5. One that was a tablet got 4 by 4 when it was small and 5 by 5 when it was
// normal, so again tells the launcher (below). It decides all the same, so we ask it.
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

const (
	ofLauncher = "/data/data/" + launcher
	itsWords   = ofLauncher + "/shared_prefs/" + launcher + ".prefs.xml"
	itsGrid    = "idp_grid_name"
	itsLast    = "migration_src_db_file"
)

// again tells the launcher which list it goes on with, when a phone has become a tablet or a tablet a phone. It reads these words when it begins, so
// this comes before that. Without it the phone opens all the same.
//
//   - How a tablet is divided is not for a phone, and then it takes what fits the glass best: a list that is new, with Android's own icons.
//   - It has written down which list it had the last time. When that is another one it wants to bring the icons from there into this one. But it has
//     this one open already, and then it empties it: "migrateGridIfNeeded - target db is same as current", "resetting launcher database"
//     (ModelDbController and LoaderTask of Android 14). It would write the new name down itself, as soon as it hears that the phone is unlocked.
//     Mostly that comes before it looks, and one time in some it does not.
func (p *Phone) again(ctx context.Context) {
	phone, tablet := grids[usualGrid].list, grids[tabletGrid].list
	words := []string{itsLast, tablet, phone, itsGrid, string(tabletGrid), string(usualGrid)}
	if p.tablet() { // not p.Grid: an opening can have ended before that was known, and the launcher has written its words all the same
		words = []string{itsLast, phone, tablet}
	}
	// Android's own programs cannot run yet: there is no loader for them.
	if _, err := docker(ctx, 20*time.Second, append([]string{"exec", name, insideThere, "word", itsWords}, words...)...); err != nil {
		p.Log("the home screen may not be as its owner has left it: %v", err)
	}
}

// LauncherTakes is how long the launcher may need after Android's start until it says how it divides its pages. Shorter in tests.
var LauncherTakes = 10 * time.Second

// divides asks the launcher. What it says from before counts only when it can be for this phone: the word is changed when the launcher begins.
func (p *Phone) divides(ctx context.Context) (is Grid, err error) {
	for from := time.Now(); ; wait(ctx, 200*time.Millisecond) {
		said, wrong := p.Root(ctx, time.Minute, `sed -n 's/.*name="`+itsGrid+`">\([^<]*\)<.*/\1/p' `+itsWords)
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

// entry is one line of that list.
type entry struct {
	container, page, x, y, wide, high int

	opens string // an intent
}

var opened = regexp.MustCompile(`;component=([^/;]+)/`)

// app is the name of the app that it opens. A widget and a folder open none.
func (e entry) app() string {
	if is := opened.FindStringSubmatch(e.opens); is != nil {
		return is[1]
	}
	return ""
}

const favorite = "#Intent;action=android.intent.action.MAIN;category=android.intent.category.LAUNCHER;launchFlags=0x10200000;package=%s;component=%s;end"

func intent(start string) string { return fmt.Sprintf(favorite, packageOf(start), start) }

// adds is the order to put an icon there.
func adds(start string, container int, at cell) string {
	return fmt.Sprintf("insert into favorites (_id,title,intent,container,screen,cellX,cellY,spanX,spanY,itemType) select coalesce(max(_id),0)+1,'','%s',"+
		"%d,%d,%d,%d,1,1,0 from favorites;", intent(start), container, at.page, at.x, at.y)
}

// What Android itself puts onto a home screen. There is no camera in this phone, so its icon leads nowhere, and since the phone has a look of its
// own (android/look/home) no new one has it.
const (
	contacts = "com.android.contacts"
	browser  = "org.chromium.webview_shell"
	camera   = "com.android.camera2"
	gallery  = "com.android.gallery3d"
	options  = "com.android.settings"
)

// dock is the row that stays below the pages, as a new phone has it (default_workspace_4x4.xml there). On a tablet the same four stand in the
// middle of six places (default_workspace_6x5.xml).
var dock = []string{browser + "/.WebViewBrowserActivity", gallery + "/.app.GalleryActivity", files + "/.LauncherActivity", options + "/.Settings"}

// renews gives a phone that began with the older look what a new one has. It is one that still has the icon of the camera. When its owner has
// changed nothing in the row below the pages it gets the new one; else only the camera goes, and the settings take its place if they have no icon
// yet. Whatever they have put anywhere stays there. A phone that was a tablet in between has a list for each, and each is
// renewed when it is in use. left is what the list has afterwards.
func renews(all []entry) (script string, left []entry) {
	has := func(app string) func(entry) bool { return func(one entry) bool { return one.app() == app } }
	if !slices.ContainsFunc(all, has(camera)) {
		return "", all
	}
	row := map[int]string{}
	for _, one := range all {
		if one.container == below {
			row[one.x] = one.app()
		}
	}
	if maps.Equal(row, map[int]string{0: contacts, 2: browser, 3: camera}) {
		script = fmt.Sprintf("delete from favorites where container=%d;", below)
		for i, one := range dock {
			script += adds(one, below, cell{i, i, 0})
		}
		// The pictures stood alone at the foot of the first page, and are in that row now.
		script += fmt.Sprintf("delete from favorites where container=%d and screen=0 and cellX=1 and cellY=3 and intent like '%%;component=%s/%%';", desktop, gallery)
		return script, slices.DeleteFunc(all, func(one entry) bool {
			return one.container == below || one.container == desktop && one.page == 0 && one.x == 1 && one.y == 3 && one.app() == gallery
		})
	}
	which := fmt.Sprintf("intent like '%%;component=%s/%%'", camera)
	if !slices.ContainsFunc(all, has(options)) {
		return fmt.Sprintf("update favorites set title='',intent='%s' where _id=(select min(_id) from favorites where %s);delete from favorites where %s;",
			intent(options+"/.Settings"), which, which), all
	}
	return "delete from favorites where " + which + ";", slices.DeleteFunc(all, has(camera))
}

// Icons puts these apps onto the home screen, each in the first free place, and adds them to Placed. One that has got its icon there before is
// left alone: where that is, or that it is gone, its owner has decided. The home screen of another division has none of them.
func (p *Phone) Icons(ctx context.Context, apps []string) error {
	now, err := p.divides(ctx)
	if err != nil {
		return err
	}
	placed := p.Placed
	if now != p.Grid && (now != usualGrid || p.Grid != "") {
		placed = nil
	}
	is := grids[now]
	is.list = ofLauncher + "/databases/" + is.list
	all, err := p.listed(ctx, is.list, now != p.Grid)
	if err != nil {
		return err
	}
	script, all := renews(all)
	taken := map[cell]bool{}
	for x := range is.columns { // the time and the date on the first page are in no list
		taken[cell{0, x, 0}] = true
	}
	for _, one := range all {
		for x := one.x; one.container == desktop && x < min(one.x+one.wide, is.columns); x++ {
			for y := one.y; y < min(one.y+one.high, is.rows); y++ {
				taken[cell{one.page, x, y}] = true
			}
		}
	}
	var done []string
	for _, app := range apps {
		if slices.Contains(placed, app) {
			continue
		}
		if slices.ContainsFunc(all, func(one entry) bool { return one.app() == app }) {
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
		script += adds(starts[0], desktop, at)
	}
	if script != "" {
		_, err = p.Root(ctx, time.Minute, asInit+"sqlite3 -cmd '.timeout 5000' "+is.list+" '"+strings.ReplaceAll("begin immediate;"+script+"commit;", "'", `'\''`)+"' && am force-stop "+launcher)
		if err != nil {
			return errors.Join(errors.New("the icons are not on the home screen"), err)
		}
		p.Log("the home screen of %s was changed for %d apps", now, len(done))
	}
	p.Grid, p.Placed = now, append(placed, done...)
	return nil
}

// listed is what the home screen has. A list that is new is empty until the launcher has put Android's own icons there, and it would throw away
// what is there before that. One that is not new can be empty because its owner wants it so.
func (p *Phone) listed(ctx context.Context, list string, isNew bool) (all []entry, err error) {
	var said string
	for from := time.Now(); ; wait(ctx, 200*time.Millisecond) {
		// sqlite3 would make a list that is not there, and the launcher could do nothing with it.
		said, err = p.Root(ctx, time.Minute, asInit+"[ -s "+list+" ] && sqlite3 "+list+" 'select container, screen, cellX, cellY, spanX, spanY, intent from favorites'")
		if !isNew || err == nil && strings.TrimSpace(said) != "" || ctx.Err() != nil || time.Since(from) > LauncherTakes {
			break
		}
	}
	if err != nil {
		return nil, fmt.Errorf("the launcher has no list of its icons: %w", err)
	}
	for line := range strings.Lines(said) {
		words := strings.SplitN(strings.TrimSpace(line), "|", 7)
		var is [6]int
		for i := range is {
			if len(words) == 7 {
				is[i], err = strconv.Atoi(words[i])
			}
			if len(words) != 7 || err != nil {
				return nil, fmt.Errorf("the list of icons has a line %.200q", line)
			}
		}
		all = append(all, entry{is[0], is[1], is[2], is[3], is[4], is[5], words[6]})
	}
	return all, nil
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
