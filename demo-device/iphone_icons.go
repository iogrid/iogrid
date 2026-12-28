package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// The home screen of the owner's iPhone shows his apps on its first page. iOS puts a new app onto the second one, behind its own. But it reads its
// list of icons when it starts, and an app that comes later gets the place that it has there, also when it was the owner who gave it that
// (measured with iOS 26.5). So the list is written while the phone is off.

const iconList = "Library/SpringBoard/IconState.plist"

// iconsToCome is where iOS notes at its start which places it keeps for apps that are not there yet: here all of his, they come after it. It
// does so only when there is no such note. With the one of the last time his apps lose their places and come onto a page of their own (measured
// with iOS 26.5), so that one goes, also out of the data of phones that were saved with it.
const iconsToCome = "Library/SpringBoard/DesiredIconState.plist"

// besideHis are the apps of iOS that a new phone has behind his. iOS adds the others by itself.
var besideHis = []string{"com.apple.Preferences", "com.apple.mobileslideshow", "com.apple.DocumentsApp", "com.apple.mobilecal"}

// arranges gives his apps their icons. In a phone that comes back only those that it did not have the last time: where the others are, or that
// one has none, he has decided himself. One that was a tablet the last time, or is one now and was none, has a home screen that may not know all
// of them: there each one gets a place that has none.
func (p *phone) arranges(ctx context.Context) error {
	if !filepath.IsAbs(p.data) {
		return errors.New("simctl does not say where the phone has its data")
	}
	if err := os.Remove(filepath.Join(p.data, iconsToCome)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	file := filepath.Join(p.data, iconList)
	if b := p.keeps; b != nil {
		if has, last := b.hadHome(); has {
			return p.adds(ctx, file, slices.DeleteFunc(slices.Clone(p.shall), func(app string) bool { return last && slices.Contains(b.head.Homes, app) }))
		}
	}
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(file, []byte(newList(p.shall)), 0o644); err != nil {
		return err
	}
	_, err := run(ctx, time.Minute, "", "plutil", "-convert", "binary1", file)
	return err
}

// newList is the list of a new phone. The names are such as itsID takes, so there is nothing to escape.
func newList(his []string) string {
	list := func(apps ...string) string {
		return "<array><string>" + strings.Join(apps, "</string><string>") + "</string></array>"
	}
	return `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict><key>buttonBar</key>` + list(safari, "com.apple.MobileSMS") +
		"<key>iconLists</key><array>" + list(slices.Concat(his, besideHis)...) + "</array></dict></plist>\n"
}

// adds puts them behind what is on the first page, as long as there is room. All others iOS places itself.
func (p *phone) adds(ctx context.Context, file string, apps []string) error {
	if len(apps) == 0 {
		return nil
	}
	said, err := run(ctx, time.Minute, "", "plutil", "-convert", "json", "-o", "-", file)
	if err != nil {
		return err
	}
	var is struct {
		Pages [][]any `json:"iconLists"`
	}
	if err := json.Unmarshal([]byte(said), &is); err != nil {
		return fmt.Errorf("iOS's list of icons: %w", err)
	}
	if len(is.Pages) == 0 {
		return errors.New("iOS's list of icons has no page")
	}
	full := 0
	for _, icon := range is.Pages[0] {
		full += p.model.takesUp(icon)
	}
	for _, app := range apps {
		if strings.Contains(said, `"`+app+`"`) {
			continue
		}
		if full++; full > p.model.places {
			return nil
		}
		if _, err := run(ctx, time.Minute, "", "plutil", "-insert", "iconLists.0", "-string", app, "-append", file); err != nil {
			return err
		}
	}
	return nil
}

// takesUp is how many icons would be where this one is: a widget is larger.
func (m model) takesUp(icon any) int {
	it, _ := icon.(map[string]any)
	switch size, _ := it["gridSize"].(string); size {
	case "":
		return 1
	case "small":
		return 4
	case "medium":
		return 8
	}
	return m.places
}
