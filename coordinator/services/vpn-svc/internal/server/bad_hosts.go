package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/iogrid/iogrid/coordinator/shared/badhosts"
	"github.com/iogrid/iogrid/coordinator/shared/svcauth"
)

const (
	// badHostsEvery is how often antiabuse-svc is asked at most, however many computers ask us.
	badHostsEvery = time.Minute
	// badHostsMost is how large its answer can be. A list of today has less than a tenth of that.
	badHostsMost = 16 << 20
)

// BadHosts passes the list of antiabuse-svc on to the computers whose owners share their internet. It keeps the last one:
// while antiabuse-svc is away that one grows older, and each computer decides for itself when it is too old.
type BadHosts struct {
	url  string
	log  *slog.Logger
	http *http.Client

	mu    sync.Mutex
	list  badhosts.List
	at    time.Time // when it came; zero: none has come yet
	asked time.Time
}

// NewBadHosts asks antiabuse-svc at base. Without an address there is never a list.
func NewBadHosts(base string, log *slog.Logger) *BadHosts {
	return &BadHosts{url: strings.TrimRight(base, "/"), log: log, http: &http.Client{Timeout: 10 * time.Second}}
}

// now is the list with its age of this moment, and false while there is none.
func (b *BadHosts) now(ctx context.Context) (badhosts.List, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.asked.IsZero() || time.Since(b.asked) >= badHostsEvery {
		// The others wait for the same answer, so it does not end with the one that has asked first.
		if err := b.ask(context.WithoutCancel(ctx)); err != nil {
			b.log.Warn("the list of bad hosts did not come", slog.String("error", err.Error()), slog.Bool("an_older_one_is_there", !b.at.IsZero()))
		}
		b.asked = time.Now()
	}
	if b.at.IsZero() {
		return badhosts.List{}, false
	}
	list := b.list
	list.AgeSecs += int64(time.Since(b.at).Seconds())
	return list, true
}

func (b *BadHosts) ask(ctx context.Context) error {
	if b.url == "" {
		return errors.New("ANTIABUSE_SVC_URL is not set")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, b.url+"/v1/bad-hosts?have="+url.QueryEscape(b.list.Hash), nil)
	if err != nil {
		return err
	}
	resp, err := b.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("antiabuse-svc answers %d", resp.StatusCode)
	}
	var list badhosts.List
	if err := json.NewDecoder(io.LimitReader(resp.Body, badHostsMost)).Decode(&list); err != nil {
		return err
	}
	switch {
	case list.Hash != "" && list.Hash == b.list.Hash:
		list.Hosts, list.Domains = b.list.Hosts, b.list.Domains
	case list.Hash == "" || len(list.Hosts) == 0:
		return errors.New("the answer has no host in it")
	}
	b.list, b.at = list, time.Now()
	return nil
}

// MountBadHosts is where a computer asks for the list. The guard lets each one in only with its own id.
func MountBadHosts(h chi.Router, b *BadHosts) {
	h.Get("/v1/vpn/providers/{providerID}/bad-hosts", func(w http.ResponseWriter, r *http.Request) {
		list, ok := b.now(r.Context())
		if !ok {
			svcauth.Error(w, http.StatusServiceUnavailable, "unavailable", "there is no list of bad hosts yet")
			return
		}
		list.Write(w, r)
	})
}
