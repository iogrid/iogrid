package main

import (
	"context"
	"flag"
	"fmt"
	"net/url"
	"slices"
	"strings"
)

// devices reads what is registered. It does not ask for the numbers, so this program never has them.
func (c *client) devices(ctx context.Context) ([]resource, error) {
	all, _, err := c.list(ctx, "/v1/devices", url.Values{"fields[devices]": {"name,deviceClass,status"}})
	return all, err
}

// iphones writes down the names of the registered iPhones, because a plan needs them letter by
// letter. They go into the private file: somebody else may read the log.
func (p *program) iphones(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("iphones", flag.ContinueOnError)
	out := fs.String("out", "", "")
	if err := parse(fs, args, "out"); err != nil {
		return err
	}
	if err := checkOut(*out); err != nil {
		return wrongCall{err}
	}
	key, err := readKey(p.getenv)
	if err != nil {
		return wrongCall{err}
	}
	var notes strings.Builder
	note := func(text string) { notes.WriteString(text + "\n\n") }
	all, err := newClient(p, key, false, note).devices(ctx)
	if err == nil {
		text, fit := listOf(all)
		note(text)
		p.say("nothing is made at Apple")
		p.say("registered iPhones that a plan can name: %d", fit)
	}
	return p.keep(*out, notes.String(), err)
}

// listOf has one line for each iPhone, and says how many of them a plan can name.
func listOf(all []resource) (text string, fit int) {
	var lines []string
	for _, d := range all {
		if d.Attributes.DeviceClass != "IPHONE" {
			continue
		}
		line, not := fmt.Sprintf("  %q", d.Attributes.Name), ""
		switch same := func(o resource) bool { return o.Attributes.Name == d.Attributes.Name }; {
		case d.Attributes.Status != "ENABLED":
			not = "it is switched off at Apple"
		case len(slices.DeleteFunc(slices.Clone(all), func(o resource) bool { return !same(o) })) > 1:
			not = "another device has the same name"
		default:
			fit++
		}
		if not != "" {
			line += "   not for a plan: " + not
		}
		lines = append(lines, line)
	}
	slices.Sort(lines)
	return "The iPhones that are registered at Apple, by the name that a plan has to use:\n" + strings.Join(lines, "\n"), fit
}
