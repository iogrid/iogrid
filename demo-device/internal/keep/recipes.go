package keep

import (
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// The recipes. Another way to keep a phone gets another name, and what was kept before stays readable for as long as somebody has it.
const (
	RecipeAndroid     = "android-1"
	RecipeIPhone      = "iphone-1"
	RecipeWholeIPhone = "iphone-2"
)

// Android14 is the system of the phone that the machines of Android orders have (builds-v1, section 5): its API level.
const Android14 = "34"

// Android is the one part of android-1: /data as a whole. Without what an app or Android makes again by itself, and that is measured: a
// phone went on in another machine without it.
func Android(folder string) Part {
	return Part{Name: "data", Folder: folder, Inside: "/data", Leaves: func(name string) bool {
		return slices.ContainsFunc(again, func(one string) bool { return below(name, one) })
	}}
}

// again is what is left out: everything in these folders, not they themselves. A * is one folder of any name.
var again = []string{"data/*/cache", "data/*/code_cache", "dalvik-cache", "anr", "tombstones", "system/dropbox", "app-staging", "local/tmp"}

// below says whether a name lies in such a folder.
func below(name, folder string) bool {
	parts, its := strings.Split(name, "/"), strings.Split(folder, "/")
	if len(parts) <= len(its) {
		return false
	}
	for i, one := range its {
		if one != "*" && one != parts[i] {
			return false
		}
	}
	return true
}

// ContainerList is iOS's own note of a folder that it has given to an app. Each phone writes its own, and that one stays.
const ContainerList = ".com.apple.mobile_container_manager.metadata.plist"

// IPhone are the parts of iphone-1: the keychain of the phone, the folder of the app, and those that it shares with other apps of its
// maker, one after the other. Not the app itself, which comes with each order, and nothing of iOS: with that a phone is 832 MB and not 1,
// and would not go on with a later iOS.
func IPhone(keychain, home string, groups []string) []Part {
	f := Folders{Keychain: keychain, Homes: []Named{{"", home}}}
	for _, one := range groups {
		f.Groups = append(f.Groups, Named{"", one})
	}
	return f.Parts(RecipeIPhone)
}

// Own is what iphone-2 has of the phone itself, by the name in the package and the folder in the data of the phone. All of it is small, and
// what iOS makes again by itself is not in it: a phone goes on with these in another iPhone (measured, but for the last three).
var Own = []Named{
	{"home-screen", "Library/SpringBoard"},
	{"settings", "Library/Preferences"},
	{"browser", "Library/Safari"},
	{"photos", "Media"},
	{"rights", "Library/TCC"}, // the questions of apps that he has answered
	{"contacts", "Library/AddressBook"},
	{"calendar", "Library/Calendar"},
}

// Named is a folder of an iPhone, and what it is: the identifier of an app, the name of a shared folder, or a name of Own.
type Named struct{ Name, Folder string }

// Folders are all that is kept of an iPhone: of a locked one the folder of one app, of a whole one those of all, and what is its own.
type Folders struct {
	Keychain           string
	Own, Homes, Groups []Named
}

// Parts are the parts of iphone-1 or iphone-2. Those of one kind are numbered: a name in the head is no name for a folder.
func (f Folders) Parts(recipe string) []Part {
	all := []Part{{Name: "keychain", Folder: f.Keychain}}
	for _, one := range f.Own {
		all = append(all, Part{Name: "own-" + one.Name, Folder: one.Folder})
	}
	for i, one := range f.Homes {
		name := fmt.Sprintf("home-%d", i+1)
		if recipe == RecipeIPhone { // it has one
			name = "home"
		}
		all = append(all, Part{Name: name, Folder: one.Folder, Leaves: madeAgain})
	}
	for i, one := range f.Groups {
		all = append(all, Part{Name: fmt.Sprintf("group-%d", i+1), Folder: one.Folder, Leaves: madeAgain})
	}
	return all
}

// Names writes into a head whose folders these are.
func (f Folders) Names(h *Head) {
	h.App, h.Own, h.Homes, h.Groups = "", names(f.Own), names(f.Homes), names(f.Groups)
	if h.Recipe == RecipeIPhone {
		h.App, h.Homes = h.Homes[0], nil
	}
}

func names(all []Named) (is []string) {
	for _, one := range all {
		is = append(is, one.Name)
	}
	return is
}

// most folders of one kind. A phone has 20 apps at most, and those of iOS.
const mostFolders = 200

var ofOwn = regexp.MustCompile(`^[a-z][a-z-]{0,40}$`)

// FoldersOf are those that a package with this head has, in one folder at.
func FoldersOf(h Head, at string) (f Folders, err error) {
	if len(h.Homes) > mostFolders || len(h.Groups) > mostFolders || len(h.Own) > mostFolders {
		return f, fmt.Errorf("%w: it has too many folders", ErrUnreadable)
	}
	f.Keychain = filepath.Join(at, "keychain")
	for _, one := range h.Own { // also one that only a later version of this program knows: it goes back as it came
		if !ofOwn.MatchString(one) {
			return f, fmt.Errorf("%w: a folder with the name %.20q", ErrUnreadable, one)
		}
		f.Own = append(f.Own, Named{one, filepath.Join(at, "own-"+one)})
	}
	homes := h.Homes
	if h.Recipe == RecipeIPhone {
		homes = []string{h.App}
	}
	for i, one := range homes {
		f.Homes = append(f.Homes, Named{one, filepath.Join(at, fmt.Sprintf("home-%d", i+1))})
	}
	for i, one := range h.Groups {
		f.Groups = append(f.Groups, Named{one, filepath.Join(at, fmt.Sprintf("group-%d", i+1))})
	}
	return f, nil
}

// madeAgain: iOS itself empties these two while an app does not run, and says so to who makes apps.
func madeAgain(name string) bool {
	return name == ContainerList || below(name, "Library/Caches") || below(name, "tmp")
}
