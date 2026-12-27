package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"maps"
	"os"
	"path"
	"slices"
	"strings"
)

// whole is the phone of its owner, with several apps and a home screen. It is nil for one that is locked to its app.
//
// This program does not look into an app. So the file of one whose identifier ends in `.broken` does not get onto the phone. And whoever
// types `remove <identifier>` has removed that app on the phone itself.
//
// Its home screen has an icon only for an app that is on the phone, and only as many as the first page of a real one has room for, in the
// order of the list. That is what the real program was measured to do (internal/android/icons.go, iphone_icons.go), and not a
// measurement of a phone: whether a real launcher shows them, only the trial on a Mac says, with a picture.
type whole struct {
	apps []listed
	says map[string]string // what the service hears of single ones at the end
	has  map[string]int    // the apps that the phone has data of, and how much was done until they were saved

	home bool   // the home screen is there, and no app
	left string // what the app showed when he left it

	wrote string // the last text in its field, which it does not save

	room  int      // icons that the first page has room for
	icons []string // the apps that are to be seen on it
}

type listed struct {
	File string `json:"file"`
	ID   string `json:"id"`
	Name string `json:"name"`
}

// newWhole reads what the order says. Half of it, or a list that is not one, is a fault of the order: no phone starts.
func newWhole(home, file, first string) (*whole, error) {
	if home == "" && file == "" {
		return nil, nil
	}
	if home != "1" || file == "" {
		return nil, fmt.Errorf("DEMO_HOME is %q and DEMO_APPS %q", home, file)
	}
	raw, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	w := &whole{says: map[string]string{}, room: 24}
	if path.Ext(first) == ".apk" {
		w.room = 12 // four rows of four, and in the first one is the search bar
	}
	if err := json.Unmarshal(raw, &w.apps); err != nil {
		return nil, fmt.Errorf("DEMO_APPS: %w", err)
	}
	if w.apps == nil || len(w.apps) > 20 || len(w.apps) > 0 && w.apps[0].File != first {
		return nil, fmt.Errorf("DEMO_APPS has %d apps, and DEMO_APP is not the first one of them", len(w.apps))
	}
	seen := map[string]bool{}
	for _, a := range w.apps {
		info, err := os.Stat(a.File)
		if a.ID == "" || a.Name == "" || seen[a.ID] || path.Dir(a.File) != "app" || path.Ext(a.File) != path.Ext(first) || err != nil || info.Size() == 0 {
			return nil, errors.Join(fmt.Errorf("DEMO_APPS: %+v is no app of this phone", a), err)
		}
		seen[a.ID] = true
		if strings.HasSuffix(a.ID, ".broken") {
			w.says[a.ID] = "not_installed"
		}
	}
	return w, nil
}

// begins puts the apps onto the phone. kept is what was saved of each at the last opening, by its identifier. An app that is not in the
// list any more is gone with all that it had.
func (w *whole) begins(left string, kept map[string]int) {
	w.home, w.left, w.has = true, left, map[string]int{}
	for _, a := range w.apps {
		did, was := kept[a.ID]
		how := "new"
		if was {
			how = fmt.Sprintf("goes on after %d", did)
		}
		if w.says[a.ID] != "" {
			how += ", not installed"
		}
		if was || w.says[a.ID] == "" {
			w.has[a.ID] = did
		}
		if w.says[a.ID] == "" && len(w.icons) < w.room {
			w.icons = append(w.icons, a.ID)
		}
		log.Printf("made-up device: app %s: %s", a.ID, how)
	}
	log.Printf("made-up device: to be seen on the home screen: %s.", strings.Join(w.icons, ", "))
	for _, id := range slices.Sorted(maps.Keys(kept)) {
		if _, there := w.has[id]; !there {
			log.Printf("made-up device: app %s: gone", id)
		}
	}
}

// refused are the apps that this phone does not take, with the reason.
func (w *whole) refused() map[string]string {
	all := map[string]string{}
	for id, is := range w.says {
		if is == "not_installed" {
			all[id] = "Android cannot read this APK (INSTALL_PARSE_FAILED: it is broken)"
		}
	}
	return all
}

func (w *whole) name(id string) string {
	return w.apps[slices.IndexFunc(w.apps, func(a listed) bool { return a.ID == id })].Name
}

// typed takes a text, which may remove an app.
func (w *whole) typed(text string) {
	w.wrote += text
	id, ok := strings.CutPrefix(text, "remove ")
	if _, there := w.has[id]; !ok || !there || w.says[id] != "" {
		return
	}
	w.says[id] = "removed"
	delete(w.has, id)
	w.icons = slices.DeleteFunc(w.icons, func(one string) bool { return one == id })
}

// goesHome leaves the app as it is now.
func (w *whole) goesHome(shows string) {
	if !w.home {
		w.home, w.left = true, shows
	}
}

// shows is what the app will show when he opens it again.
func (w *whole) shows(now string) string {
	if w.home {
		return w.left
	}
	return now
}

// data is what is saved of each app after so much was done. One that is not on the phone keeps what it had.
func (w *whole) data(did int) map[string]int {
	all := map[string]int{}
	for id, before := range w.has {
		all[id] = did
		if w.says[id] != "" {
			all[id] = before
		}
	}
	return all
}
