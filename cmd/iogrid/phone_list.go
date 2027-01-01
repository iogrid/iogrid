package main

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
)

// phoneView is what the service says of a phone.
type phoneView struct {
	ID       string     `json:"id"`
	Name     string     `json:"name"`
	Platform string     `json:"platform"`
	Size     string     `json:"size"`  // for its next opening, where there is a choice
	State    string     `json:"state"` // paused, running, saving, deleted
	Apps     []phoneApp `json:"apps"`
	Cost     *phoneCost `json:"cost"` // when it was asked for, and there is a price
	Trouble  string     `json:"trouble"`
	Data     *struct {
		SavedAt time.Time `json:"saved_at"`
	} `json:"data"` // what it opens with. None: nothing is saved of it
}

// lost says that the last save did not work and what the phone opens with instead. "": nothing is lost.
func (v *phoneView) lost() string {
	switch v.Trouble {
	case "", "other_system", "unreadable": // with the last two all is still there
		return ""
	}
	if v.Data == nil {
		return fmt.Sprintf("%s could not be saved the last time, and nothing is saved from before: what was done on it is lost", quote(v.Name))
	}
	return fmt.Sprintf("%s could not be saved the last time. It opens as it was at %s: what was done on it after that is lost",
		quote(v.Name), v.Data.SavedAt.UTC().Format("2006-01-02 15:04:05 UTC"))
}

// phoneApp is an app that somebody has put on a phone.
type phoneApp struct {
	App          string `json:"app"`    // the name that people see
	AppID        string `json:"app_id"` // the one that the phone opens it by
	Waits        bool   `json:"waits"`
	NotInstalled bool   `json:"not_installed"`
	Why          string `json:"why"` // it is not installed: in the words of the phone

	appBuild           // the one that was sent last
	Runs     *appBuild `json:"runs"` // an older one, which is on the open phone while the other one waits
}

// appBuild is a build of an app. Often all of them have the same name, and then only the time tells them apart.
type appBuild struct {
	Artifact string     `json:"artifact"`
	At       *time.Time `json:"at"`
}

func (b *appBuild) String() string {
	text := printable(b.Artifact)
	if b.At != nil {
		text += " of " + b.At.UTC().Format("2006-01-02 15:04:05 UTC")
	}
	return text
}

// older says of an app that is on the open phone, but not as the build that was sent last, which of them runs and how to get the other one.
func (a phoneApp) older(phone string) string {
	runs := "an older build"
	if a.Runs != nil {
		runs += ", " + a.Runs.String()
	}
	return fmt.Sprintf("%s is on the open phone as %s. The newer one, %s, waits: \"iogrid phone pause %s\", then \"iogrid phone open %s\" gets it",
		quote(a.App), runs, &a.appBuild, phone, phone)
}

// refused says of an app that it is not on the phone, and why. The words are those of the phone, about a file that can be anybody's.
func (a phoneApp) refused() string {
	text := quote(a.App) + " did not get onto the phone"
	if a.Why != "" {
		text += ": " + quote(a.Why)
	}
	return text
}

// notes are the lines for the apps of a phone that are not there as they were sent.
func (v *phoneView) notes() (lines []string) {
	for _, a := range v.Apps {
		switch {
		case a.NotInstalled:
			lines = append(lines, a.refused())
		case a.Runs != nil:
			lines = append(lines, a.older(printable(v.ID)))
		}
	}
	return lines
}

func (a phoneApp) String() string {
	var more []string
	if a.AppID != "" {
		more = append(more, printable(a.AppID))
	}
	switch {
	case a.NotInstalled:
		more = append(more, "did not get onto the phone")
	case a.Runs != nil:
		more = append(more, "a newer build waits")
	case a.Waits:
		more = append(more, "comes with the next opening")
	}
	if len(more) == 0 {
		return printable(a.App)
	}
	return printable(a.App) + " (" + strings.Join(more, ", ") + ")"
}

func (v *phoneView) apps() string {
	var all []string
	for _, a := range v.Apps {
		all = append(all, a.String())
	}
	return strings.Join(all, ", ")
}

// phoneCost has its amounts in 0.000000001 GRID.
type phoneCost struct {
	Price   int64      `json:"price_per_minute,string"` // of the first minutes of its day
	Low     int64      `json:"low_price_per_minute,string"`
	First   int        `json:"first_minutes"`
	Left    int        `json:"first_minutes_left"`
	DayEnds *time.Time `json:"day_ends_at"` // the day begins with the first minute that is paid
	Free    bool       `json:"free"`
	Storage int64      `json:"storage_per_day,string"`
	GB      int64      `json:"storage_gb"`

	DayMinutes int   `json:"day_minutes"`
	Day        int64 `json:"day,string"`
}

func (c *phoneCost) String() string {
	const clock = "2006-01-02 15:04 UTC"
	var text string
	switch {
	case c.Free:
		text = "it runs on a machine of your own, so its minutes cost nothing"
	case c.Price == c.Low:
		text = fmt.Sprintf("a minute costs %s", grid(c.Price))
	case c.DayEnds == nil:
		text = fmt.Sprintf("a minute costs %s, and %s after the first %d of a day", grid(c.Price), grid(c.Low), c.First)
	case c.Left > 0:
		text = fmt.Sprintf("a minute costs %s now, and %s after %d more", grid(c.Price), grid(c.Low), c.Left)
	default:
		text = fmt.Sprintf("a minute costs %s now, and %s again from %s on", grid(c.Low), grid(c.Price), c.DayEnds.UTC().Format(clock))
	}
	if c.DayEnds == nil {
		text += "; today nothing yet"
	} else {
		text += fmt.Sprintf("; today, since %s: %d minutes, %s", c.DayEnds.Add(-24*time.Hour).UTC().Format(clock), c.DayMinutes, grid(c.Day))
	}
	if c.Storage > 0 {
		text += fmt.Sprintf("; its saved files cost %s a day (%d GB)", grid(c.Storage), c.GB)
	}
	return text
}

func grid(amount int64) string {
	text := fmt.Sprintf("%d.%09d", amount/1e9, amount%1e9)
	return strings.TrimSuffix(strings.TrimRight(text, "0"), ".") + " GRID"
}

func phonePath(id string) string { return "/v1/phones/" + url.PathEscape(id) }

type phonesView struct {
	Phones []phoneView         `json:"phones"`
	Sizes  map[string][]string `json:"sizes"` // for each platform where there is a choice
}

func (p *phoneTool) phones(ctx context.Context, query string) (all phonesView, err error) {
	return all, p.call(ctx, true, http.MethodGet, "/v1/phones"+query, nil, &all)
}

// sized asks the service whether it has such phones of this size, before anything is sent or made.
func (p *phoneTool) sized(ctx context.Context, platform, size string) error {
	all, err := p.phones(ctx, "")
	if err != nil {
		return err
	}
	has := all.Sizes[platform]
	if len(has) == 0 {
		return refuse(exitRefused, "the service has one size of phone for %s: leave --size out", platform)
	}
	if !slices.Contains(has, size) {
		return usagef("--size is one of %s", strings.Join(has, ", "))
	}
	return nil
}

// phone finds the one that is meant: by its id, or by its name.
func (p *phoneTool) phone(ctx context.Context, who string) (*phoneView, error) {
	list, err := p.phones(ctx, "")
	if err != nil {
		return nil, err
	}
	all := list.Phones
	var found []*phoneView
	for i := range all {
		if all[i].ID == who {
			return &all[i], nil
		}
		if strings.EqualFold(all[i].Name, who) && all[i].State != "deleted" {
			found = append(found, &all[i])
		}
	}
	switch len(found) {
	case 0:
		return nil, refuse(exitNoPhone, "there is no phone %s: \"iogrid phone list\" shows those that were made with a key of this workspace, and \"iogrid phone new\" makes one", quote(who))
	case 1:
		return found[0], nil
	}
	return nil, refuse(exitNoPhone, "%d phones are called %s: take the id that \"iogrid phone list\" shows", len(found), quote(who))
}

func isDeleted(phone *phoneView) error {
	return refuse(exitNoPhone, "%s is deleted: a person can bring it back on the website", quote(phone.Name))
}

func (p *phoneTool) list(ctx context.Context) error {
	all, err := p.phones(ctx, "?cost=1")
	if err != nil {
		return err
	}
	if len(all.Phones) == 0 {
		fmt.Fprintln(p.out, "no phones yet: \"iogrid phone new\" makes one")
	}
	for _, one := range all.Phones {
		state, more := printable(one.State), ""
		switch one.State {
		case "running":
			state = "open"
		case "saving": // for whoever has paused it, it is paused
			state, more = "paused", "  its files are still being saved"
		}
		fmt.Fprintf(p.out, "%s  %-8s %-8s %s%s\n", printable(one.ID), printable(one.Platform), state, quote(one.Name), more)
		if one.Size != "" {
			fmt.Fprintf(p.out, "    size: %s\n", printable(one.Size))
		}
		if len(one.Apps) > 0 {
			fmt.Fprintf(p.out, "    apps: %s\n", one.apps())
		}
		for _, line := range one.notes() {
			fmt.Fprintf(p.out, "    %s\n", line)
		}
		if one.Cost != nil {
			fmt.Fprintf(p.out, "    %s\n", one.Cost)
		}
	}
	return nil
}

// askWithin is how long the service may take to say what it has for a phone, from the moment on when something begins on that phone.
const askWithin = 5 * time.Second

// asks asks the service about a phone, while something is done on it: the phone itself does not know of a build that waits, or of an app that it did not take.
func (p *phoneTool) asks(ctx context.Context, id string) (answer func() (*phoneView, error)) {
	var phone *phoneView
	var err error
	done := make(chan struct{})
	go func() {
		defer close(done)
		ctx, cancel := context.WithTimeout(ctx, askWithin)
		defer cancel()
		phone, err = p.phone(ctx, id)
	}()
	return func() (*phoneView, error) {
		<-done
		return phone, err
	}
}

// unknown is for a phone that was used while the service did not say what waits for it.
func (p *phoneTool) unknown() string {
	if p.c.apiKey == "" {
		return "without IOGRID_API_KEY nobody can say here whether a newer build of an app waits, or one did not get onto the phone"
	}
	return "the service did not say whether a newer build of an app waits, or one did not get onto the phone"
}

// starts opens an app by the name that the phone knows it by, or by the one that people see.
func (p *phoneTool) starts(ctx context.Context, l *phoneLine, app string) (string, error) {
	asked := p.asks(ctx, l.pass.Phone)
	// Whoever tests a build has to stop when another one opens. While the newer one only waits he has brought it himself and heard so.
	started := func(name, id string) (string, error) {
		phone, err := asked()
		if err != nil {
			return "started " + name + "; " + p.unknown(), nil
		}
		for _, a := range phone.Apps {
			switch { // it has opened, so it is there, and then as another build
			case !strings.EqualFold(a.AppID, id):
			case a.NotInstalled:
				return "", refuse(exitPhone, "the phone has opened %s, but as an older build that is on it from before. The one that was sent last is not there: %s. "+
					"Bring a repaired one (\"iogrid phone bring %s FILE\"): it is there from the next opening on", name, a.refused(), l.pass.Phone)
			case a.Waits:
				return "started " + name + ". " + a.older(l.pass.Phone), nil
			}
		}
		return "started " + name, nil
	}
	tried := strings.Contains(app, ".") && isPhoneApp(app)
	if tried {
		if is, err := l.start(ctx, app); err != nil {
			return "", err
		} else if is {
			return started(app, app)
		}
	}
	const wants = "It takes the package name of an app, on an iPhone its bundle identifier, such as "
	if p.c.apiKey == "" { // the pass is enough for everything else here
		return "", refuse(exitPhone, "the phone has no app %s that can be opened. "+wants+"org.example.shop. With IOGRID_API_KEY set it takes the name that people see as well", quote(app))
	}
	phone, err := asked()
	if err != nil {
		return "", err
	}
	var found []phoneApp
	for _, a := range phone.Apps {
		if a.AppID != "" && (strings.EqualFold(printable(a.App), printable(app)) || strings.EqualFold(a.AppID, app)) {
			found = append(found, a)
		}
	}
	switch {
	case len(found) > 1:
		return "", refuse(exitPhone, "%d apps of the phone are called %s, so none was opened: %s", len(found), quote(app), (&phoneView{Apps: found}).apps())
	case len(found) == 1 && isPhoneApp(found[0].AppID) && (!tried || found[0].AppID != app):
		if is, err := l.start(ctx, found[0].AppID); err != nil {
			return "", err
		} else if is {
			return started(printable(found[0].App)+" ("+printable(found[0].AppID)+")", found[0].AppID)
		}
	}
	if len(found) == 1 && found[0].NotInstalled {
		return "", refuse(exitPhone, "%s. So there is nothing to open. Bring another build of it (\"iogrid phone bring %s FILE\"): it is there from the next opening on", found[0].refused(), l.pass.Phone)
	}
	text := fmt.Sprintf("the phone has no app %s that can be opened.", quote(app))
	if len(phone.Apps) > 0 {
		text += " Its apps are: " + phone.apps() + "."
	}
	return "", refuse(exitPhone, "%s "+wants+"com.android.settings; for its own apps also the name that people see. Others open from the Home screen", text)
}
