// Package destroylist loads the names of Destroylist, a list of sites for phishing, for stealing wallets and for other
// fraud that its makers keep by hand, and of those the ones that have an address just now. It is written anew two times a
// day or more.
//
// It comes from https://github.com/phishdestroy/destroylist under the MIT License, Copyright (c) 2019 PhishDestroy. That
// licence allows to use it for a business and to hand it on.
package destroylist

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/iogrid/iogrid/coordinator/services/antiabuse-svc/internal/filters"
)

const (
	name    = "destroylist"
	address = "https://raw.githubusercontent.com/phishdestroy/destroylist/main/rootlist/formats/primary_active/domains.txt"
	// most is how many bytes it can have, almost three times as many as at the start of 2027.
	most = 8 << 20
	// least is a quarter of the hosts that it had at the start of 2027.
	least = 30_000
)

// Options are for tests: without them it is the list of its makers.
type Options struct {
	FeedURL string
	// Least is how many hosts it has at least. With fewer, the one from before stays.
	Least int
	// Open are domains that it closes never.
	Open filters.Opened
}

// Feed is that list. It implements filters.Backend.
type Feed struct {
	url    string
	least  int
	open   filters.Opened
	off    bool
	client *http.Client

	mu      sync.RWMutex
	hosts   filters.Hosts
	written time.Time
}

// New loads nothing before Start or Refresh.
func New(o Options) *Feed {
	if o.FeedURL == "" {
		o.FeedURL = address
	}
	if o.Least <= 0 {
		o.Least = least
	}
	return &Feed{url: o.FeedURL, least: o.Least, open: o.Open, client: &http.Client{Timeout: time.Minute}}
}

// Disable switches it off, before Start: it loads nothing and closes nothing.
func (f *Feed) Disable() { f.off = true }

// Start keeps it fresh until ctx ends.
func (f *Feed) Start(ctx context.Context) {
	if f.off {
		return
	}
	go filters.KeepFresh(ctx, name, 12*time.Hour, time.Hour, f.Refresh)
}

// Refresh loads it once. After an error the one from before stays.
func (f *Feed) Refresh(ctx context.Context) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, f.url, nil)
	if err != nil {
		return err
	}
	resp, err := f.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("it answers %d", resp.StatusCode)
	}
	names, written, err := read(filters.AtMost(resp.Body, most))
	if err != nil {
		return err
	}
	hosts, err := filters.HostsOf(names, f.least, f.open)
	if err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.hosts, f.written = hosts, written
	return nil
}

var saysHowMany = regexp.MustCompile(`\| *([0-9][0-9,]{0,11}) domains *\|`)

// read takes one name from each line. The first line says how many there are and when it was written:
//
//	# Destroylist - Primary Active | plain | 124,947 domains | 2027-01-01 20:15 UTC
//
// Without the one nobody knows whether it is the whole list, and without the other how old it is: then it is none. Nor is
// it one with fewer than nine tenths of them, because something has cut it off on its makers' side.
func read(from io.Reader) ([]string, time.Time, error) {
	lines := bufio.NewScanner(from)
	lines.Scan()
	head := lines.Text()
	written, err := time.Parse("2006-01-02 15:04 UTC", strings.TrimSpace(head[strings.LastIndex(head, "|")+1:]))
	if err != nil {
		return nil, time.Time{}, errors.New("its first line does not say when it was written")
	}
	if now := time.Now(); written.After(now) {
		written = now
	}
	says := 0
	if count := saysHowMany.FindStringSubmatch(head); count != nil {
		says, _ = strconv.Atoi(strings.ReplaceAll(count[1], ",", ""))
	}
	if says == 0 {
		return nil, time.Time{}, errors.New("its first line does not say how many names it has")
	}
	var names []string
	for lines.Scan() {
		if line := strings.TrimSpace(lines.Text()); line != "" && !strings.HasPrefix(line, "#") {
			if len(names) == filters.Most {
				return nil, time.Time{}, filters.ErrTooMany
			}
			names = append(names, line)
		}
	}
	if err := lines.Err(); err != nil {
		return nil, time.Time{}, err
	}
	if len(names) < says-says/10 {
		return nil, time.Time{}, fmt.Errorf("it has %d names and says that there are %d", len(names), says)
	}
	return names, written, nil
}

// Name is what the log and the report call it.
func (f *Feed) Name() string { return name }

// Enabled is so until Disable: it needs no key.
func (f *Feed) Enabled() bool { return !f.off }

// Hosts are the hosts that it closes, and none before it has come.
func (f *Feed) Hosts() filters.Hosts {
	f.mu.RLock()
	defer f.mu.RUnlock()
	return f.hosts
}

// CheckURL looks for the host of an address: the list has no pages.
func (f *Feed) CheckURL(_ context.Context, target string) filters.Result {
	if f.Hosts().Has(target) {
		return filters.NewBlock(name, "destroylist_listed", "Destroylist names this host as a site for fraud")
	}
	return filters.NewAllow(name)
}

// CheckDomain does the same with a name alone.
func (f *Feed) CheckDomain(ctx context.Context, domain string) filters.Result {
	return f.CheckURL(ctx, domain)
}

// LastSync is when its makers wrote it, and zero before it has come.
func (f *Feed) LastSync() time.Time {
	f.mu.RLock()
	defer f.mu.RUnlock()
	return f.written
}
