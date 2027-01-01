package testflight

import (
	"fmt"
	"net/http"
	"strings"
)

// State is how an upload stands. It is never Ready before Apple says so.
type State string

// The states.
const (
	Uploading State = "uploading"
	Checking  State = "checking" // Apple has the file and looks at it
	Question  State = "question" // Apple wants an answer from the customer first
	Ready     State = "ready"    // in TestFlight
	Failed    State = "failed"
)

// Reason says why an upload has failed, what Apple asks, or what we do not see.
type Reason string

const (
	keyGone          Reason = "key_gone"
	keyRefused       Reason = "key_refused"
	agreementMissing Reason = "agreement_missing"
	noSuchApp        Reason = "no_such_app"
	versionUsed      Reason = "version_used"
	versionClosed    Reason = "version_closed"
	appleRefused     Reason = "apple_refused" // whatever else Apple says; its own words are there
	appleAway        Reason = "apple_away"
	appleSlow        Reason = "apple_slow"
	notTaken         Reason = "not_taken"
	notShown         Reason = "not_shown" // Apple had the upload, and says no to every question about it
	withdrawn        Reason = "withdrawn"
	fileGone         Reason = "file_gone"
	ourSide          Reason = "internal"
	senderGone       Reason = "sender_gone"

	encryptionAsked   Reason = "encryption_question"
	encryptionChecked Reason = "encryption_review"

	// testersUnseen: Apple has finished checking, and does not let the key see whether testers can have it or a question is open.
	testersUnseen Reason = "testers_unseen"
)

// reasonOf puts a no of Apple's API into one of ours. Apple documents that its codes are hierarchical and may get longer, and
// gives no list of them, so everything that is not known here stays with Apple's own words.
func reasonOf(r *refused) Reason {
	for _, c := range r.codes {
		switch {
		case strings.Contains(c, "AGREEMENT"):
			return agreementMissing
		case strings.HasPrefix(c, "ENTITY_ERROR") && strings.Contains(c, "DUPLICATE"):
			return versionUsed
		}
	}
	if r.status == http.StatusUnauthorized || r.status == http.StatusForbidden {
		return keyRefused
	}
	return appleRefused
}

// reasonAfter is reasonOf for what Apple finds in the file. The numbers are those that Xcode and Transporter show, too; no page
// of Apple's that we found lists them.
func reasonAfter(codes []string) Reason {
	for _, c := range codes {
		switch {
		case strings.Contains(c, "90189"): // a build with this number is there
			return versionUsed
		case strings.Contains(c, "90186"), strings.Contains(c, "90062"): // the version is in the store, or a higher one is
			return versionClosed
		}
	}
	return appleRefused
}

func withApple(text, said string) string {
	if said == "" {
		return text
	}
	return text + " Apple says: " + said
}

// view is how the customer sees it.
func (j *job) view() *Upload {
	u := j.Upload
	u.Message = j.words()
	return &u
}

func (j *job) words() string {
	which := fmt.Sprintf("Version %s (%s)", j.Version, j.BuildNumber)
	switch j.State {
	case Uploading:
		switch {
		case j.tries > 0:
			return "It does not go on right now. We try again by ourselves."
		case j.BytesSent == 0:
			return "Getting ready to upload to Apple."
		case j.BytesSent < j.Bytes:
			return fmt.Sprintf("Uploading to Apple: %d %%.", 100*j.BytesSent/j.Bytes)
		}
		return "The upload to Apple is being completed."
	case Checking:
		if !j.taken {
			return "We have sent " + which + " to Apple, and wait until Apple says that it has it. This goes on without you."
		}
		return which + " is with Apple, and Apple is checking it. This can take from some minutes to some hours, and goes on without you."
	case Question:
		switch j.Reason {
		case encryptionChecked:
			return which + " is with Apple, and Apple is looking at your papers about encryption. Your testers get it after that."
		case testersUnseen:
			return "Apple has finished checking " + which + " and does not show us whether your testers can have it. Look in App Store Connect, at this build under TestFlight. If Apple asks there whether your app uses encryption, answer it, and your testers get it."
		}
		return which + " is with Apple, and Apple asks one question first: whether your app uses encryption. Answer it in App Store Connect, at this build under TestFlight. Then your testers get it."
	case Ready:
		return which + " is ready in TestFlight. In App Store Connect you choose who may test it."
	}
	return withApple(j.why(which), j.AppleSays)
}

// why says what has gone wrong, and what to do.
func (j *job) why(which string) string {
	switch j.Reason {
	case keyGone:
		return j.unfinished() + " because your Apple key was deleted or replaced here."
	case keyRefused:
		return j.unfinished() + " because Apple does not take your key any more. Either somebody has revoked it, or it has not the role Developer or cannot see this app. Give a new key here."
	case agreementMissing:
		return j.unfinished() + " because an agreement with Apple is missing or has run out. The Account Holder accepts it in App Store Connect, under Business. Then send the app again."
	case noSuchApp:
		return "Your Apple account has no app with the identifier " + j.BundleID + ", or your key cannot see it. Create the app in App Store Connect, or build with the identifier of the app that is there."
	case versionUsed:
		return which + " is in App Store Connect already, and Apple takes each build number once. Raise the build number, build again and send the new build."
	case versionClosed:
		return "Apple takes no more builds for version " + j.Version + ", because it or a higher one is in the App Store. Raise the version, build again and send the new build."
	case appleAway:
		return j.unfinished() + " because Apple did not answer for a long time. Send the app again: what Apple has already is not sent twice."
	case appleSlow:
		return "Apple has had " + which + " for more than a day and has not finished checking it. Look in App Store Connect, under TestFlight, and ask Apple if it does not move."
	case notTaken:
		return "We have sent " + which + " to Apple, and Apple still says that it has no file. Send the app again."
	case notShown:
		return "Apple does not tell us any more how " + which + " stands. Look in App Store Connect, under TestFlight. If it is not there, send the app again."
	case withdrawn:
		return which + " is not open for testing: it has run out, or somebody has ended it in App Store Connect."
	case fileGone:
		return "The app is not with us any more: we keep the results of a build for a limited time. Build it again."
	case ourSide:
		return j.unfinished() + " because of a fault on our side. Send the app again later: what Apple has already is not sent twice."
	case senderGone:
		return j.unfinished() + " because the person who sent it has left."
	}
	return "Apple does not take " + which + "."
}

// unfinished is true to what Apple may have already.
func (j *job) unfinished() string {
	switch {
	case j.taken:
		return "Apple has the app, and we can no longer see how it stands,"
	case j.committed:
		return "Apple may have the app already, and we cannot see how it stands,"
	}
	return "The upload has stopped,"
}
