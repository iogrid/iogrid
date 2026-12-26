package madeup

import (
	"cmp"
	"crypto/rand"
	"errors"
	"fmt"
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
	return errors.Join(say(files+"sign-in", "yes"), say(shared, "yes"), say(phone, id), say("moves", "yes"),
		say("keeper", fmt.Sprintf("found sign-in=%s database=ok touches=%s note=%s left=%s shared=%s version=%s phone=%s\n",
			sign, touches, touches, cmp.Or(asks(files+"left"), "0"), theirs, asks("version of "+keeper), id)))
}
