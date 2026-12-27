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
// the launcher's own list, and it begins anew with that. All of it is measured with the one image that we have: Android 14, Launcher3, 4 by 4.

const (
	launcher = "com.android.launcher3"
	iconList = "/data/data/" + launcher + "/databases/launcher_4_by_4.db"
	desktop  = -100 // the pages of the home screen
	below    = -101 // the row that stays below them
	perRow   = 4
	perPage  = 4 // rows
)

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

// list is what the home screen has. sqlite3 would make a list that is not there, and the launcher could do nothing with it.
func (p *Phone) list(ctx context.Context) (all []entry, err error) {
	said, err := p.Root(ctx, time.Minute, asInit+"[ -s "+iconList+" ] && sqlite3 "+iconList+" 'select container, screen, cellX, cellY, spanX, spanY, intent from favorites'")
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

// What Android itself puts onto a home screen. There is no camera in this phone, so its icon leads nowhere, and since the phone has a look of its
// own (android/look/home) no new one has it.
const (
	contacts = "com.android.contacts"
	browser  = "org.chromium.webview_shell"
	camera   = "com.android.camera2"
	gallery  = "com.android.gallery3d"
	options  = "com.android.settings"
)

// dock is the row that stays below the pages, as a new phone has it (default_workspace_4x4.xml there).
var dock = []string{browser + "/.WebViewBrowserActivity", gallery + "/.app.GalleryActivity", files + "/.LauncherActivity", options + "/.Settings"}

// renews gives a phone that began with the older look what a new one has. It is one that still has the icon of the camera. When its owner has
// changed nothing in the row below the pages it gets the new one; else only the camera goes, and the settings take its place if they have no icon
// yet. Whatever he has put anywhere stays there. left is what the list has afterwards.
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

// Icons puts these apps onto the home screen, each in the first free place, and adds them to Placed. One that has an icon keeps it where it is.
func (p *Phone) Icons(ctx context.Context, apps []string) error {
	all, err := p.list(ctx)
	if err != nil {
		return err
	}
	script, all := renews(all)
	taken := map[cell]bool{}
	for x := range perRow { // the time and the date on the first page are in no list
		taken[cell{0, x, 0}] = true
	}
	for _, is := range all {
		for x := is.x; is.container == desktop && x < min(is.x+is.wide, perRow); x++ {
			for y := is.y; y < min(is.y+is.high, perPage); y++ {
				taken[cell{is.page, x, y}] = true
			}
		}
	}
	var done []string
	for _, app := range apps {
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
		at := free(taken)
		taken[at] = true
		done = append(done, app)
		script += adds(starts[0], desktop, at)
	}
	if script != "" {
		_, err = p.Root(ctx, time.Minute, asInit+"sqlite3 -cmd '.timeout 5000' "+iconList+" '"+strings.ReplaceAll("begin immediate;"+script+"commit;", "'", `'\''`)+"' && am force-stop "+launcher)
		if err != nil {
			return errors.Join(errors.New("the icons are not on the home screen"), err)
		}
	}
	p.Placed = append(p.Placed, done...)
	return nil
}

// free is the first place where nothing is, page after page.
func free(taken map[cell]bool) cell {
	for page := 0; ; page++ {
		for y := range perPage {
			for x := range perRow {
				if one := (cell{page, x, y}); !taken[one] {
					return one
				}
			}
		}
	}
}
