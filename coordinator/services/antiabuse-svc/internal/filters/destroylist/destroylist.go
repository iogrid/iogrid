// Package destroylist loads the names of Destroylist, a list of sites for phishing, for stealing wallets and for other
// fraud that its makers keep by hand, and of those the ones that have an address just now. It is written anew two times a
// day or more.
//
// It comes from https://github.com/phishdestroy/destroylist under the MIT License, Copyright (c) 2019 PhishDestroy. That
// licence allows to use it for a business and to hand it on. It is for the guests in a home (package guests); the checks
// of what a customer asks for do not know it.
package destroylist

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/iogrid/iogrid/coordinator/services/antiabuse-svc/internal/filters"
)

const (
	name    = "destroylist"
	address = "https://raw.githubusercontent.com/phishdestroy/destroylist/main/rootlist/formats/primary_active/domains.txt"
	// most is ten times what it has today.
	most = 32 << 20
)

// Feed is that list.
type Feed struct {
	url    string
	client *http.Client

	mu      sync.Mutex
	names   []string
	written time.Time
}

// New loads it from url, or from where its makers lay it. Nothing is loaded before Start or Refresh.
func New(url string) *Feed {
	if url == "" {
		url = address
	}
	return &Feed{url: url, client: &http.Client{Timeout: time.Minute}}
}

// Start keeps it fresh until ctx ends.
func (f *Feed) Start(ctx context.Context) {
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
	names, written, err := read(io.LimitReader(resp.Body, most))
	if err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.names, f.written = names, written
	return nil
}

// read takes one name from each line. The first line says when it was written:
//
//	# Destroylist - Primary Active | plain | 124,947 domains | 2027-01-01 20:15 UTC
//
// Without that nobody knows how old it is, and then it is none.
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
	var names []string
	for lines.Scan() {
		if line := strings.TrimSpace(lines.Text()); line != "" && !strings.HasPrefix(line, "#") {
			names = append(names, line)
		}
	}
	if err := lines.Err(); err != nil {
		return nil, time.Time{}, err
	}
	if len(names) == 0 {
		return nil, time.Time{}, errors.New("it has no name in it")
	}
	return names, written, nil
}

// Name is what the log calls it.
func (f *Feed) Name() string { return name }

// URLs are its names, each without a scheme.
func (f *Feed) URLs() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.names
}

// LastSync is when its makers wrote it, and zero before it has come.
func (f *Feed) LastSync() time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.written
}
