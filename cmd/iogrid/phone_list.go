package main

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// phoneView is what the service says of a phone.
type phoneView struct {
	ID       string     `json:"id"`
	Name     string     `json:"name"`
	Platform string     `json:"platform"`
	State    string     `json:"state"` // paused, running, saving, deleted
	Apps     []phoneApp `json:"apps"`
	Cost     *phoneCost `json:"cost"` // when it was asked for, and there is a price
}

// phoneApp is an app that somebody has put on a phone.
type phoneApp struct {
	App          string `json:"app"`    // the name that people see
	AppID        string `json:"app_id"` // the one that the phone opens it by
	Waits        bool   `json:"waits"`
	NotInstalled bool   `json:"not_installed"`
}

func (a phoneApp) String() string {
	var more []string
	if a.AppID != "" {
		more = append(more, printable(a.AppID))
	}
	switch {
	case a.NotInstalled:
		more = append(more, "did not get onto the phone")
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

func (p *phoneTool) phones(ctx context.Context, query string) ([]phoneView, error) {
	var all struct {
		Phones []phoneView `json:"phones"`
	}
	return all.Phones, p.call(ctx, true, http.MethodGet, "/v1/phones"+query, nil, &all)
}

// phone finds the one that is meant: by its id, or by its name.
func (p *phoneTool) phone(ctx context.Context, who string) (*phoneView, error) {
	all, err := p.phones(ctx, "")
	if err != nil {
		return nil, err
	}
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
	if len(all) == 0 {
		fmt.Fprintln(p.out, "no phones yet: \"iogrid phone new\" makes one")
	}
	for _, one := range all {
		state, more := printable(one.State), ""
		switch one.State {
		case "running":
			state = "open"
		case "saving": // for whoever has paused it, it is paused
			state, more = "paused", "  its files are still being saved"
		}
		fmt.Fprintf(p.out, "%s  %-8s %-8s %s%s\n", printable(one.ID), printable(one.Platform), state, quote(one.Name), more)
		if len(one.Apps) > 0 {
			fmt.Fprintf(p.out, "    apps: %s\n", one.apps())
		}
		if one.Cost != nil {
			fmt.Fprintf(p.out, "    %s\n", one.Cost)
		}
	}
	return nil
}

// starts opens an app by the name that the phone knows it by, or by the one that people see.
func (p *phoneTool) starts(ctx context.Context, l *phoneLine, app string) (string, error) {
	tried := strings.Contains(app, ".") && isPhoneApp(app)
	if tried {
		if is, err := l.start(ctx, app); err != nil || is {
			return "started " + app, err
		}
	}
	const wants = "It takes the package name of an app, on an iPhone its bundle identifier, such as "
	if p.c.apiKey == "" { // the pass is enough for everything else here
		return "", refuse(exitPhone, "the phone has no app %s that can be opened. "+wants+"org.example.shop. With IOGRID_API_KEY set it takes the name that people see as well", quote(app))
	}
	phone, err := p.phone(ctx, l.pass.Phone)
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
		if is, err := l.start(ctx, found[0].AppID); err != nil || is {
			return "started " + found[0].String(), err
		}
	}
	text := fmt.Sprintf("the phone has no app %s that can be opened.", quote(app))
	if len(phone.Apps) > 0 {
		text += " Its apps are: " + phone.apps() + "."
	}
	return "", refuse(exitPhone, "%s "+wants+"com.android.settings; for its own apps also the name that people see. Others open from the Home screen", text)
}
