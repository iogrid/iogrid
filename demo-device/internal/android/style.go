package android

import "path/filepath"

// Style says how much of the phone looks different from how Android comes out of its sources. Nothing of it is a program: it is pictures, names
// and numbers that Android lays over those of its own (android/look), and they lie among the files of its system from its first moment on. So a
// phone that is kept gets a new look at its next opening, and nothing in its data has to change for that.
type Style int

const (
	// AsItComes is for the tests of a customer. His app and his pictures are the same as ever.
	AsItComes Style = iota
	// CleanBar changes the signs in the bar at the top, and no app can ask for those. A visitor who sees one app gets this.
	CleanBar
	// Modern is all of it, for the phone of its owner.
	Modern
)

const (
	lookFolder = "look"                     // beside our program, made by android/look/look.sh
	lookThere  = "/system/product/overlay/" // where Android has files of this kind itself

	// gestures is Android's own way without the three buttons. It is the way of a phone whose owner has not chosen another one in its settings.
	gestures = "com.android.internal.systemui.navbar.gestural"
)

// wears gives what the container and Android have to be told for this look. The name of each file changes with what is in it (look.sh).
func (p *Phone) wears() (volumes, begin []string) {
	which := map[Style]string{CleanBar: "bar-*.apk", Modern: "*.apk"}[p.Style]
	if which == "" {
		return nil, nil
	}
	files, err := filepath.Glob(filepath.Join(p.Programs, lookFolder, which))
	if err != nil || len(files) == 0 { // it is only the look
		p.Log("this kit has no look for the phone, so it stays as Android comes (%v)", err)
		return nil, nil
	}
	for _, file := range files {
		volumes = append(volumes, "--volume", file+":"+lookThere+"iogrid-"+filepath.Base(file)+":ro")
	}
	if p.Style == Modern {
		begin = []string{"androidboot.vendor.overlay.theme=" + gestures}
	}
	return volumes, begin
}
