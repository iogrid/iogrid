package computer

import (
	"strconv"
	"strings"
	"time"
)

// counters are WireGuard's own, out of the text in which it gives them; what is sent is counted in bind.go.
type counters struct {
	received, sent uint64
	// shaken: the other side has proved who it is.
	shaken bool
}

func read(text string) (c counters) {
	for line := range strings.Lines(text) {
		name, value, _ := strings.Cut(strings.TrimSpace(line), "=")
		n, _ := strconv.ParseUint(value, 10, 64)
		switch name {
		case "rx_bytes":
			c.received += n
		case "last_handshake_time_sec":
			c.shaken = c.shaken || n > 0
		}
	}
	return c
}

// pulse watches whether answers still come back. A computer that somebody switches off takes the packets with it, and
// WireGuard itself says nothing. While it is on it answers everything within ten seconds, if need be with an empty word;
// only an empty word gets no answer. As on an iPhone (mobile/iphone/Shared/Counters.swift), with its tests.
type pulse struct {
	last       counters
	looked     time.Time
	unanswered time.Time
}

const (
	patience  = 20 * time.Second // so long may this computer send without an answer
	empty     = 32               // bytes of an empty word
	beginning = 148              // bytes of a first word; a computer that only begins anew does not answer
	nap       = 15 * time.Second // nobody has looked for so long: this computer has slept
)

// isLost: another computer has to be found. The times are those of the clock on the wall, which goes on in sleep.
func (p *pulse) isLost(now counters, at time.Time) bool {
	last, looked := p.last, p.looked
	p.last, p.looked = now, at
	answered := now.received < last.received || (now.received-last.received)%beginning != 0
	if answered || now.sent < last.sent {
		p.unanswered = time.Time{}
	}
	// One that was lost already stays lost: who looks for another computer does not come back here for that long either.
	wasLost := !p.unanswered.IsZero() && looked.Sub(p.unanswered) >= patience
	if !looked.IsZero() && at.Sub(looked) > nap && !wasLost {
		p.unanswered = time.Time{}
		return false
	}
	if !answered && now.sent > last.sent+empty && p.unanswered.IsZero() {
		p.unanswered = at
	}
	return !p.unanswered.IsZero() && at.Sub(p.unanswered) >= patience
}
