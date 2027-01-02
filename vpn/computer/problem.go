package computer

import (
	"errors"
	"runtime"
)

// Problem is what can go wrong, by the code that programs know it by (docs/contracts/vpn-computer-v1.md).
type Problem string

const (
	NobodyThere Problem = "nobody_there"
	ShareUsed   Problem = "share_used"
	NoAnswer    Problem = "no_answer"
	Offline     Problem = "offline"
	ServiceDown Problem = "service_down"
	Broken      Problem = "broken"
	Stopped     Problem = "stopped"
	// NetworkStopped: we give no new free share to this network for a time.
	NetworkStopped Problem = "network_stopped"
	// ManyNew: this number is new, just after too many others from the same network. The next try may be let in.
	ManyNew Problem = "many_new"
	// NoWayBeside: another VPN has a way of its own for some of the traffic, or somebody has changed the firewall so that it does not read our rules.
	NoWayBeside Problem = "no_way_beside"
	// SignIn: this network lets nobody out before they have signed in on its page (signin.go).
	SignIn Problem = "sign_in"
	// Interrupted: the service has ended by itself twice in a short time.
	Interrupted Problem = "interrupted"
	// OtherPerson: somebody else sits at the computer now than the one who has switched it on.
	OtherPerson Problem = "other_person"
	// These are about a paid month.
	NoMonth      Problem = "no_month"
	MonthFull    Problem = "month_full"
	MonthWornOut Problem = "month_worn_out"
	MonthOver    Problem = "month_over"
	TakenOff     Problem = "taken_off"
	// These are about the account of the person, where the VPN asks for one (account.go).
	SignedOut     Problem = "signed_out"
	BalanceEmpty  Problem = "balance_empty"
	AccountFrozen Problem = "account_frozen"
	// MonthEnded: the month that was paid on the number of this computer is over (number.go).
	MonthEnded Problem = "month_ended"
	// These two are about what was asked.
	NotAllowed    Problem = "not_allowed"
	NotUnderstood Problem = "not_understood"
)

// here is how this computer is called.
var here = map[bool]string{true: "Mac", false: "computer"}[runtime.GOOS == "darwin"]

// The words are those of the iPhone app (mobile/iphone/Shared/Order.swift).
var words = map[Problem]string{
	NobodyThere:    "Nobody is there right now. The computer in this place is switched off. Pick another one.",
	ShareUsed:      "Your free 2 GB are used up. They begin anew on the first of the month.",
	NoAnswer:       "This place does not answer. Pick another place, or try once more.",
	Offline:        "You are offline. Look at your network, then try again.",
	ServiceDown:    "ioGrid does not answer. Try again in a minute.",
	Broken:         "That did not work. Try once more. If it stays so, restart the computer.",
	Stopped:        "We have stopped your VPN. Questions? Write to support@iogrid.org.",
	NetworkStopped: "No new free share is open from this network. A paid month works here. Or try from another network.",
	ManyNew:        "Many are joining right now. Try again in a few minutes, or from another network.",
	NoWayBeside:    "The VPN cannot protect this computer. Another VPN or a firewall is in the way. Switch it off, then try again.",
	SignIn:         "This network wants you to sign in first. You are not protected until then. After that the VPN goes on by itself.",
	Interrupted:    "The VPN has stopped by itself. You are on your own connection now. Switch it on again.",
	OtherPerson:    "Another person has sat down at this computer, so the VPN has gone off. Switch it on if you want it.",
	NoMonth:        "No paid month has this code. Please look at it again.",
	MonthFull:      "Five devices use this month already. Take one of them off, then this one can use it.",
	MonthWornOut:   "Ten different devices have used this month, and it takes no more. The next month does.",
	MonthOver:      "The paid month is over. The next one counts here too, once it is paid. If it has a new code, enter that one.",
	TakenOff:       "This computer was taken off the month. To bring it back, enter the code again.",
	SignedOut:      map[bool]string{true: "This Mac was signed out. Sign in again.", false: "Sign in to use the VPN."}[here == "Mac"],
	BalanceEmpty:   "Your GRID is used up.",
	AccountFrozen:  "We have stopped your account. Questions? Write to support@iogrid.org.",
	MonthEnded:     "Your paid month is over. Sign in to go on.",
	NotAllowed:     "Only the person who sits at this computer can do that.",
	NotUnderstood:  "The VPN does not know that.",
}

// endsWithAMonth: with a paid month it goes on.
func (p Problem) endsWithAMonth() bool { return p == ShareUsed || p == NetworkStopped }

func (p Problem) Error() string {
	if w, ok := words[p]; ok {
		return w
	}
	return words[Broken]
}

// problem makes one of them out of whatever went wrong.
func problem(err error) Problem {
	var p Problem
	if errors.As(err, &p) {
		return p
	}
	return Broken
}
