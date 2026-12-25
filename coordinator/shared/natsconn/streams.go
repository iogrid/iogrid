package natsconn

import (
	"slices"
	"strings"
	"time"
)

const day = 24 * time.Hour

// Stream is a JetStream stream that services share. This file is the only place
// that defines one: a service that brought its own list of subjects used to take
// away the subjects of the others.
type Stream struct {
	name     string
	subjects []string
	maxAge   time.Duration // when the stream is created
	keepFor  time.Duration // see KeptFor
}

var (
	// Audit holds what docs/LEGAL.md wants to be kept for 90 days, and who has played
	// in a dead letter again. providers-svc takes iogrid.audit.proxy.abuse_flagged from
	// it for the activity feed.
	Audit = Stream{
		name:     "AUDIT",
		subjects: []string{"iogrid.audit.antiabuse.>", "iogrid.audit.proxy.>", replaySubject},
		maxAge:   90 * day,
	}
	// Billing holds usage until billing-svc has stored it as usage_event rows:
	// vpn_bytes from vpn-svc, ios_build and android_build from build-gateway,
	// bandwidth from proxy-gateway.
	Billing = Stream{
		name:     "BILLING",
		subjects: []string{"BILLING.metering.>"},
		maxAge:   14 * day,
	}
	// DeadLetters holds the events that a consumer could not use (deadletter.go), of
	// all streams. 30 days are enough to look at an alarm, and short enough that no
	// address in an event of AUDIT outlives the 90 days of that stream by much: a
	// letter is written within a day of its event while the consumer runs.
	DeadLetters = Stream{
		name:     "DEADLETTERS",
		subjects: []string{deadLetterSubject + ">"},
		maxAge:   30 * day,
	}
)

// streamFor returns the first of these streams that takes the subject.
func streamFor(subject string, streams ...Stream) (Stream, bool) {
	i := slices.IndexFunc(streams, func(s Stream) bool {
		return slices.ContainsFunc(s.subjects, func(have string) bool { return covers(have, subject) })
	})
	if i < 0 {
		return Stream{}, false
	}
	return streams[i], true
}

// KeptFor is the stream for the one service whose setting says how long its
// messages are kept: an existing stream gets this age too. The others leave the
// age of an existing stream alone.
func (s Stream) KeptFor(age time.Duration) Stream {
	s.maxAge, s.keepFor = age, age
	return s
}

// extend returns the subjects of a stream together with those it must have. It
// takes nothing away.
func extend(have, want []string) []string {
	out := slices.Clone(have)
	for _, w := range want {
		if slices.ContainsFunc(out, func(h string) bool { return covers(h, w) }) {
			continue
		}
		// The server refuses two subjects in one stream that take the same message.
		out = slices.DeleteFunc(out, func(h string) bool { return covers(w, h) })
		out = append(out, w)
	}
	return out
}

// covers reports whether the subject have takes every message that want takes.
func covers(have, want string) bool {
	h, w := strings.Split(have, "."), strings.Split(want, ".")
	for i, token := range h {
		switch {
		case token == ">":
			return i < len(w)
		case i == len(w) || w[i] == ">" || token != "*" && token != w[i]:
			return false
		}
	}
	return len(h) == len(w)
}
