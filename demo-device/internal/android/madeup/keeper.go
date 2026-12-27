package madeup

import (
	"cmp"
	"crypto/rand"
	"errors"
	"fmt"
	"strings"
)

// The app of the trial for a phone that stays (try/stay/keeper), so that this trial can be tried without a phone, too.

const keeper = "org.iogrid.keeper"

func keeperFinds() error {
	files, shared, phone := "files of "+keeper+"/files/", "files of shared.txt", "version of the phone"
	sign, theirs := "SAME", "SAME"
	if asks(files+"sign-in") == "" {
		sign = "NEW"
	}
	if asks(shared) == "" {
		theirs = "NEW"
	}
	id := cmp.Or(asks(phone), rand.Text())
	touches := cmp.Or(asks(files+"touches"), "0")
	may := ""
	for _, one := range []struct{ word, what, in string }{{"files", "modes", "files"}, {"installs", "modes", "installs"}, {"over", "modes", "over"},
		{"battery", "battery", "battery"}, {"camera", "rights", "camera"}, {"notices", "rights", "notices"}, {"place", "rights", "place"}} {
		may += fmt.Sprintf(" %s=%s", one.word, map[bool]string{true: "yes", false: "no"}[isOn(one.what, one.in)])
	}
	for word, value := range map[string]string{"browser": asks("browser"), "keys": asks("keys of the phone")} {
		may += fmt.Sprintf(" %s=%s", word, map[bool]string{true: "yes", false: "no"}[value == keeper])
	}
	return errors.Join(say(files+"sign-in", "yes"), say(shared, "yes"), say(phone, id), say("moves", "yes"),
		say("keeper", fmt.Sprintf("found sign-in=%s database=ok touches=%s note=%s left=%s shared=%s version=%s phone=%s%s\nzone %s\n",
			sign, touches, touches, cmp.Or(asks(files+"left"), "0"), theirs, asks("version of "+keeper), id, may, itsZone())))
}

// itsZone is the last one that the phone got.
func itsZone() string {
	all := strings.Fields(asks("zone"))
	if len(all) == 0 {
		return "GMT"
	}
	return all[len(all)-1]
}
