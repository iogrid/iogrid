package android

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"time"
)

// Undrawn is how long the home screen may be in front without a picture until it has to begin anew. Another one in tests.
var Undrawn = 5 * time.Second

// An activity in Android's list of them, its state, and whether its window has ever had a picture.
var picture = regexp.MustCompile(`Hist +#\d+: ActivityRecord\{\S+ \S+ (\S+/\S+) [^}]*\}\s+state=(\w+).*\s+.*reportedDrawn=(\w+)`)

// Drawn returns when the home screen has its first picture. Without it its owner would get a phone that is black between its two bars, and
// Home does not help them: SEEN on a Mac on 27 December 2026, twice in nine openings of a phone as a tablet, for as long as it was open.
//
// READ, not proven: the launcher holds that back itself. When it begins it lets nothing be drawn (mOnInitialBindListener in Launcher.java of
// Android 14, r29) until its loader has read the icons and has given them to it (onInitialBindComplete). When that does not come it waits for ever,
// and says nothing. Of those two times no log was kept, so WHY it was black is not known; a launcher without a list was black in just this way.
// It was never seen in an opening that ended the launcher once, as each one does that puts an icon there.
func (p *Phone) Drawn(ctx context.Context) error {
	from, again := time.Now(), false
	var black time.Time
	for ; ctx.Err() == nil; wait(ctx, 100*time.Millisecond) {
		said, err := adb(ctx, time.Minute, "shell", "dumpsys activity activities | grep -E ' Hist |^ *state=|reportedDrawn='")
		if err != nil {
			return err
		}
		inFront, drawn := false, false
		for _, one := range picture.FindAllStringSubmatch(said, -1) {
			if one[1] == p.home && one[2] == "RESUMED" {
				inFront, drawn = true, one[3] == "true"
			}
		}
		switch {
		case drawn:
			p.Log("the home screen has its picture: %.1f s", time.Since(from).Seconds())
			return nil
		case !inFront: // it is on its way, or something else has the glass
			if black = (time.Time{}); time.Since(from) > 3*Undrawn {
				return errors.New("the home screen is not in front")
			}
		case black.IsZero():
			black = time.Now()
		case time.Since(black) < Undrawn:
		case again:
			return errors.New("the home screen has no picture, also after it has begun anew")
		default:
			p.Log("the home screen has no picture after %.1f s, so its launcher begins anew", time.Since(black).Seconds())
			again, black = true, time.Time{}
			app, _, _ := strings.Cut(p.home, "/")
			if _, err := p.Root(ctx, time.Minute, "am force-stop "+app); err != nil {
				return err
			}
			if err := p.Home(ctx); err != nil {
				return err
			}
		}
	}
	return ctx.Err()
}
