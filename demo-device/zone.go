package main

import (
	"context"
	"errors"
	"time"
)

// The phone shows the time of its visitor (docs/contracts/demo-v1, "The time of the visitor"). His page says the time zone, mostly long before the
// phone is on. It stands in no log: it says roughly where he is.

// zoned takes what the page has said. Only the one who reads from the relay calls it.
func (d *demo) zoned(name string) {
	if name == d.zone {
		return // each connection says it again, and meanwhile he may have chosen another one in the settings of his phone
	}
	d.zone = name
	select {
	case <-d.zones: // nobody has taken the one before
	default:
	}
	d.zones <- name
}

// hasTime gives the phone the time zone that has come, if one has.
func (d *demo) hasTime(ctx context.Context, set func(context.Context, string) error) {
	select {
	case name := <-d.zones:
		d.sets(ctx, name, set)
	default:
	}
}

// followsTime gives the phone each one that comes from now on.
func (d *demo) followsTime(ctx context.Context, set func(context.Context, string) error) {
	for {
		select {
		case name := <-d.zones:
			d.sets(ctx, name, set)
		case <-ctx.Done():
			return
		}
	}
}

var errNoZone = errors.New("there is no such time zone")

// knows says whether the zone files have this name, which comes from a stranger and ends in a command. A phone would take GMT for one that it does
// not know, and not say so.
func knows(name string) error {
	if name == "" || name == "Local" { // for Go these are UTC, and that of this machine
		return errNoZone
	}
	if _, err := time.LoadLocation(name); err != nil { // it refuses a path, too
		return errNoZone // its own error has the name in it
	}
	return nil
}

// sets does it. A phone that does not take it shows another time, and that ends nothing.
func (d *demo) sets(ctx context.Context, name string, set func(context.Context, string) error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	from := time.Now()
	err := knows(name)
	if err == nil {
		err = set(ctx, name)
	}
	if err == nil {
		d.log("the phone has the time zone of the visitor: %.1f s", time.Since(from).Seconds())
	} else if ctx.Err() == nil {
		d.log("the phone does not take the time zone of the visitor: %v", err)
	}
}
