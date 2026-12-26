package keep

import (
	"fmt"
	"slices"
	"strings"
)

// The recipes. Another way to keep a phone gets another name, and what was kept before stays readable for as long as somebody has it.
const (
	RecipeAndroid = "android-1"
	RecipeIPhone  = "iphone-1"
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
	all := []Part{{Name: "keychain", Folder: keychain}, {Name: "home", Folder: home, Leaves: madeAgain}}
	for i, folder := range groups {
		all = append(all, Part{Name: fmt.Sprintf("group-%d", i+1), Folder: folder, Leaves: madeAgain})
	}
	return all
}

// madeAgain: iOS itself empties these two while an app does not run, and says so to who makes apps.
func madeAgain(name string) bool {
	return name == ContainerList || below(name, "Library/Caches") || below(name, "tmp")
}
