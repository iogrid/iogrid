package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

// The phone of its owner is a whole phone (docs/contracts/demo-v1, "The phone of its owner"): it begins at the home screen with all his apps,
// Home and Back work, and settings, browser and photos are his. Everybody else gets one app and nothing beside it, as ever. The difference is
// a word in the order: no message of a visitor or of the relay can make it.

// whole is what the order says of such a phone. It is nil for one that is locked to its app.
type whole struct {
	apps []wanted // the oldest first. It may be that there is none: then he has the home screen and what the system brings

	mu   sync.Mutex
	said map[string]string // what the service hears at the end of an app: removed, notInstalled
	why  map[string]string // and as soon as they are all on the phone: those that it did not take, with the reason
}

// wanted is an app that the phone shall have.
type wanted struct {
	File string `json:"file"`
	ID   string `json:"id"` // its package, or bundle identifier
	Name string `json:"name"`
}

// Words of phones-v1 for an app.
const (
	removed      = "removed"       // by himself, on the phone
	notInstalled = "not_installed" // the phone does not take it; its data is kept
)

const mostApps = 20

// itsID is what Android and iOS take for the name of an app. It goes into commands.
var itsID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]*(\.[A-Za-z0-9_-]+)*$`)

// newWhole reads DEMO_HOME and DEMO_APPS. app is DEMO_APP: the first of them. When there is none its ending still says which kind of phone it
// is. When anything is not as the contract says there is no phone, for a word that nobody understands must not open one.
func newWhole(home, list, app string) (*whole, error) {
	if home == "" && list == "" {
		return nil, nil
	}
	if home != "1" || list == "" {
		return nil, errors.New("DEMO_HOME is 1 and has DEMO_APPS beside it, or neither of them is set")
	}
	raw, err := os.ReadFile(list)
	if err != nil {
		return nil, fmt.Errorf("DEMO_APPS: %w", err)
	}
	w := &whole{said: map[string]string{}}
	if err := json.Unmarshal(raw, &w.apps); err != nil {
		return nil, fmt.Errorf("DEMO_APPS: %w", err)
	}
	if w.apps == nil || len(w.apps) > mostApps || len(w.apps) > 0 && w.apps[0].File != app {
		return nil, fmt.Errorf("DEMO_APPS has %d apps, and it should be a list of at most %d with DEMO_APP as the first", len(w.apps), mostApps)
	}
	if kind := filepath.Ext(app); kind != ".apk" && kind != ".zip" {
		return nil, fmt.Errorf("DEMO_APP: %q is for no kind of phone", app)
	}
	there := map[string]bool{}
	for i, one := range w.apps {
		// All of them lie beside the first one, and are of its kind.
		if filepath.Dir(one.File) != filepath.Dir(app) || filepath.Ext(one.File) != filepath.Ext(app) || len(one.ID) > 200 || !itsID.MatchString(one.ID) || there[one.ID] {
			return nil, fmt.Errorf("DEMO_APPS: app %d is not as it should be", i+1)
		}
		if info, err := os.Stat(one.File); err != nil || !info.Mode().IsRegular() {
			return nil, fmt.Errorf("DEMO_APPS: the file of app %d is not there", i+1)
		}
		there[one.ID] = true
	}
	return w, nil
}

// has says whether an app is in the list.
func (w *whole) has(id string) bool {
	for _, one := range w.apps {
		if one.ID == id {
			return true
		}
	}
	return false
}

// ids are the names of all of them.
func (w *whole) ids() (all []string) {
	for _, one := range w.apps {
		all = append(all, one.ID)
	}
	return all
}

// words are what there is to say of them. A phone that is locked says nothing.
func (w *whole) words() map[string]string {
	if w == nil {
		return nil
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	return maps.Clone(w.said)
}

// say is for the service.
func (w *whole) say(id, what string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.said[id] = what
}

// refused says of an app that it did not get onto the phone. The name comes from the owner, so it is cut and has no line of its own.
func (w *whole) refused(one wanted, log func(string, ...any), why error) {
	text := strings.Join(strings.Fields(one.withoutFolders(why.Error())), " ")
	w.say(one.ID, notInstalled)
	w.mu.Lock()
	if w.why == nil {
		w.why = map[string]string{}
	}
	w.why[one.ID] = fmt.Sprintf("%.*s", longestWhy, text)
	w.mu.Unlock()
	log("%.60q (%s) is not on the phone: %s", one.Name, one.ID, text)
}

// withoutFolders is what a program said without the folders of this machine, which say whose it is. The name of a file stays, and so does each path of the phone.
func (one wanted) withoutFolders(said string) string {
	home, _ := os.UserHomeDir()
	for _, folder := range []string{filepath.Dir(one.File), os.TempDir(), home} {
		if folder = filepath.Clean(folder); len(folder) > 1 { // macOS has the folder for a while a second time, below /private
			in := regexp.MustCompile(`(^|[\s"'(=:])(/private)?` + regexp.QuoteMeta(folder) + `((/[^\s/"':]+)*/|\b)`)
			said = in.ReplaceAllString(said, "$1")
		}
	}
	return said
}

// longestWhy is how much of a reason the service keeps (phones-v1).
const longestWhy = 400

// toSay is how long the phone waits for the service to hear about its apps. Another one in tests.
var toSay = 3 * time.Second

// came tells the service which apps the phone did not take, so whoever opens it hears that at once and not only when it is over.
func (k *stay) came(ctx context.Context) {
	if k == nil || !k.began || k.whole == nil || len(k.whole.apps) == 0 {
		return
	}
	k.whole.mu.Lock()
	why := maps.Clone(k.whole.why)
	k.whole.mu.Unlock()
	soon, cancel := context.WithTimeout(ctx, toSay)
	defer cancel()
	if err := k.Came(soon, why); err != nil && ctx.Err() == nil && len(why) > 0 {
		k.log("the service hears only at the end which apps are not on the phone: %v", err)
	}
}

// gone says of each app that was on the phone and is not any more that its owner has removed it. Only for a phone on which each has had its turn.
func (w *whole) gone(there []string) {
	is := map[string]bool{}
	for _, id := range there {
		is[id] = true
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, one := range w.apps {
		if w.said[one.ID] == "" && !is[one.ID] {
			w.said[one.ID] = removed
		}
	}
}
