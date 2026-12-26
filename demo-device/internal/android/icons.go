package android

import (
	"context"
	"errors"
	"fmt"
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
	desktop  = -100 // the pages of the home screen, and not the row that stays below them
	perRow   = 4
	perPage  = 4 // rows
)

// asInit is the environment that Android's first process gives to all that it starts. docker exec has none of it, and sqlite3 ends without it
// (exit status 134).
const asInit = `while read -r what name value; do [ "$what" = export ] && export "$name=$value"; done < /init.environ.rc
`

type cell struct{ page, x, y int }

// Icons puts these apps onto the home screen, each in the first free place, and adds them to Placed. One that has an icon keeps it where it is.
func (p *Phone) Icons(ctx context.Context, apps []string) error {
	if len(apps) == 0 {
		return nil
	}
	// sqlite3 would make a list that is not there, and the launcher could do nothing with it.
	said, err := p.Root(ctx, time.Minute, asInit+"[ -s "+iconList+" ] && sqlite3 "+iconList+" 'select container, screen, cellX, cellY, spanX, spanY, intent from favorites'")
	if err != nil {
		return fmt.Errorf("the launcher has no list of its icons: %w", err)
	}
	taken, there := map[cell]bool{}, ""
	for x := range perRow { // the search bar of the first page is in no list
		taken[cell{0, x, 0}] = true
	}
	for line := range strings.Lines(said) {
		words := strings.SplitN(strings.TrimSpace(line), "|", 7)
		var is [6]int
		for i := range is {
			if len(words) == 7 {
				is[i], err = strconv.Atoi(words[i])
			}
			if len(words) != 7 || err != nil {
				return fmt.Errorf("the list of icons has a line %.200q", line)
			}
		}
		there += words[6] + "\n"
		for x := is[2]; is[0] == desktop && x < min(is[2]+is[4], perRow); x++ {
			for y := is[3]; y < min(is[3]+is[5], perPage); y++ {
				taken[cell{is[1], x, y}] = true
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
		at := free(taken)
		taken[at] = true
		done = append(done, app)
		entries += fmt.Sprintf("insert into favorites (_id,title,intent,container,screen,cellX,cellY,spanX,spanY,itemType) select coalesce(max(_id),0)+1,'',"+
			"'#Intent;action=android.intent.action.MAIN;category=android.intent.category.LAUNCHER;launchFlags=0x10200000;package=%s;component=%s;end',"+
			"%d,%d,%d,%d,1,1,0 from favorites;", app, starts[0], desktop, at.page, at.x, at.y)
	}
	if entries == "" {
		p.Placed = append(p.Placed, done...)
		return nil
	}
	_, err = p.Root(ctx, time.Minute, asInit+"sqlite3 -cmd '.timeout 5000' "+iconList+" '"+strings.ReplaceAll("begin immediate;"+entries+"commit;", "'", `'\''`)+"' && am force-stop "+launcher)
	if err != nil {
		return errors.Join(errors.New("the icons are not on the home screen"), err)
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
