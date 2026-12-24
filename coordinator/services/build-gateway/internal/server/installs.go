package server

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/netip"
	"strconv"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/auth"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/builds"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/install"
	sharedserver "github.com/iogrid/iogrid/coordinator/shared/server"
	"github.com/iogrid/iogrid/coordinator/shared/svcauth"
)

// The routes that bring a finished app to an iPhone (ADR 0005). A link, a key and a mark stand
// only in bodies and in the header Authorization, never in an address: addresses are written
// down by everything on the way.

const (
	// makerWaits is how long the maker of a link waits for the file with one request.
	makerWaits = 45 * time.Second
	// frontWaits is the same behind the gateway of the web, which gives up after 10 seconds.
	frontWaits = 7 * time.Second
	// askAgain is what a client should wait before the next try.
	askAgain = 5 * time.Second
)

// perAddress is how many requests one address may send in a minute to the routes that need no
// account. That is for the load: nobody can guess a reference. Many iPhones can share one
// address, so it is not small.
var perAddress = 120 // a test changes it

func (h *handlers) mountInstalls(r chi.Router, limit func(http.Handler) http.Handler, idle func(http.Handler) http.Handler) {
	addresses := &addressLimit{most: perAddress, now: time.Now}
	r.Group(func(r chi.Router) {
		r.Use(noStore, h.needInstalls, addresses.middleware)
		r.With(limit).Post("/v1/install-links/lookup", h.lookupLink)
		r.With(limit).Post("/v1/installs", h.redeemLink)
		r.With(idle).Get("/v1/installs/current/app", h.installedFile)
	})
	// For gateway-bff, which has checked that the person is a member of the workspace.
	r.Route("/internal/v1/workspaces/{workspace}", func(r chi.Router) {
		r.Use(noStore, h.serviceTokenMiddleware, h.needInstalls)
		r.With(limit).Post("/builds/{id}/install-links", func(w http.ResponseWriter, r *http.Request) {
			h.newLink(w, r, chi.URLParam(r, "workspace"), frontWaits)
		})
	})
}

// noStore keeps the answers out of every cache, those that refuse something too.
func noStore(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		next.ServeHTTP(w, r)
	})
}

func (h *handlers) needInstalls(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if h.deps.Installs == nil {
			writeError(w, http.StatusServiceUnavailable, "no_installs", "this installation cannot bring apps to an iPhone: it has no database or no object store")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (h *handlers) serviceTokenMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !svcauth.Allowed(r, h.deps.ServiceToken) {
			svcauth.Refuse(w, h.deps.ServiceToken)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// --- POST /v1/builds/{id}/install-links -------------------------------------

type appJSON struct {
	Name       string `json:"name"`
	BundleID   string `json:"bundle_id"`
	Version    string `json:"version"`
	Build      string `json:"build"`
	MinimumIOS string `json:"minimum_ios"`
	Size       int64  `json:"size"`
	SHA256     string `json:"sha256"`
}

type rightsJSON struct {
	// Known is false if the build did not return its .entitlements. An empty list means then
	// that nobody knows, and not that the app needs none.
	Known bool            `json:"known"`
	List  []install.Right `json:"list"`
}

func rightsOf(f *install.File) rightsJSON {
	return rightsJSON{Known: f.Facts.RightsKnown, List: append([]install.Right{}, f.Facts.Rights...)}
}

type linkAnswer struct {
	// Status is "making" while the file is not ready, and then "ready", with all the rest.
	Status    string     `json:"status"`
	Link      string     `json:"link"`
	Kind      string     `json:"kind"`
	ExpiresAt time.Time  `json:"expires_at"`
	App       appJSON    `json:"app"`
	Rights    rightsJSON `json:"rights"`
}

func (h *handlers) createLink(w http.ResponseWriter, r *http.Request) {
	id, _ := auth.IdentityFrom(r.Context())
	h.newLink(w, r, id.WorkspaceID, makerWaits)
}

func (h *handlers) newLink(w http.ResponseWriter, r *http.Request, workspaceID string, wait time.Duration) {
	var body struct {
		// File names a result of the build. It may be left out if only one can be meant.
		File string `json:"file"`
	}
	if err := decodeJSON(r, &body, maxInstallJSON); err != nil && !errors.Is(err, io.EOF) {
		writeError(w, http.StatusBadRequest, "invalid_body", `the body may be empty or {"file": "<name of a result>"}`)
		return
	}
	offer, err := h.deps.Installs.NewLink(r.Context(), workspaceID, chi.URLParam(r, "id"), body.File, wait)
	if errors.Is(err, install.ErrMaking) {
		w.Header().Set("Retry-After", seconds(askAgain))
		writeJSON(w, http.StatusAccepted, map[string]string{"status": "making", "message": err.Error()})
		return
	}
	if err != nil {
		h.installError(w, r, err)
		return
	}
	app := offer.File.Facts.App
	writeJSON(w, http.StatusCreated, linkAnswer{
		Status: "ready", Link: h.deps.InstallBase + "/install/b#" + offer.Reference.Reveal(), Kind: offer.Kind, ExpiresAt: offer.ExpiresAt.UTC(),
		App: appJSON{Name: app.Name, BundleID: app.BundleID, Version: app.Version, Build: app.Build, MinimumIOS: app.MinimumOS,
			Size: offer.File.Bytes, SHA256: offer.File.SHA256},
		Rights: rightsOf(offer.File),
	})
}

// --- POST /v1/install-links/lookup and POST /v1/installs ---------------------

// maxInstallJSON is far more than a reference needs.
const maxInstallJSON = 4 << 10

// reference returns what the body has as one, or nothing. The error is not told: its text
// could have a piece of the body.
func reference(r *http.Request) string {
	var body struct {
		Reference string `json:"reference"`
	}
	if json.NewDecoder(io.LimitReader(r.Body, maxInstallJSON)).Decode(&body) != nil {
		return ""
	}
	return body.Reference
}

type lookupAnswer struct {
	Kind string `json:"kind"`
	Name string `json:"name"`
	// Maker is empty: nobody has checked a name yet, and one that is only claimed would help
	// whoever claims to be somebody else.
	Maker  string `json:"maker"`
	Size   int64  `json:"size"`
	Usable bool   `json:"usable"`
}

func (h *handlers) lookupLink(w http.ResponseWriter, r *http.Request) {
	l, err := h.deps.Installs.Lookup(r.Context(), reference(r))
	if err != nil {
		h.installError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, lookupAnswer{Kind: l.Kind, Name: l.File.Facts.App.Name, Size: l.File.Bytes, Usable: true})
}

type statementJSON struct {
	SHA256   string    `json:"sha256"`
	Size     int64     `json:"size"`
	BundleID string    `json:"bundle_id"`
	Version  string    `json:"version"`
	Build    string    `json:"build"`
	BuiltAt  time.Time `json:"built_at"`
	Maker    string    `json:"maker"`
}

type installAnswer struct {
	Kind       string `json:"kind"`
	Name       string `json:"name"`
	MinimumIOS string `json:"minimum_ios"`
	// Statement is our own word so far. That of the Mac, with its signature, comes beside it.
	Statement       statementJSON `json:"statement"`
	Rights          rightsJSON    `json:"rights"`
	InstallationKey string        `json:"installation_key"`
	MakerMark       string        `json:"maker_mark,omitempty"`
}

func (h *handlers) redeemLink(w http.ResponseWriter, r *http.Request) {
	in, err := h.deps.Installs.Redeem(r.Context(), reference(r))
	if err != nil {
		h.installError(w, r, err)
		return
	}
	app := in.File.Facts.App
	writeJSON(w, http.StatusCreated, installAnswer{
		Kind: in.Kind, Name: app.Name, MinimumIOS: app.MinimumOS,
		Statement: statementJSON{SHA256: in.File.SHA256, Size: in.File.Bytes, BundleID: app.BundleID, Version: app.Version, Build: app.Build,
			BuiltAt: in.File.Facts.BuiltAt.UTC()},
		Rights: rightsOf(in.File), InstallationKey: in.Key.Reveal(), MakerMark: in.Mark.Reveal(),
	})
}

// --- GET /v1/installs/current/app -------------------------------------------

func (h *handlers) installedFile(w http.ResponseWriter, r *http.Request) {
	file, f, err := h.deps.Installs.Open(r.Context(), svcauth.Bearer(r.Header), r.URL.Query().Get("sha256"))
	if err != nil {
		h.installError(w, r, err)
		return
	}
	defer f.Close()
	serveFile(w, r, f, "app.ipa", file.SHA256)
}

// --- errors -----------------------------------------------------------------

func (h *handlers) installError(w http.ResponseWriter, r *http.Request, err error) {
	for _, known := range []struct {
		err    error
		status int
		code   string
		again  time.Duration // 0: the same request gets the same answer
	}{
		{install.ErrLinkUnknown, http.StatusNotFound, "link_unknown", 0},
		{install.ErrLinkUsed, http.StatusGone, "link_used", 0},
		{install.ErrLinkExpired, http.StatusGone, "link_expired", 0},
		{install.ErrKeyUnknown, http.StatusUnauthorized, "key_unknown", 0},
		{install.ErrReplaced, http.StatusGone, "replaced", 0},
		{install.ErrOtherFile, http.StatusNotFound, "no_such_file", 0},
		{install.ErrNotFinished, http.StatusConflict, "build_not_succeeded", 0},
		{install.ErrSeveralApps, http.StatusConflict, "several_apps", 0},
		{install.ErrNoApp, http.StatusUnprocessableEntity, "no_app", 0},
		{install.ErrNotTrusted, http.StatusUnprocessableEntity, "mac_not_trusted", 0},
		{install.ErrTooMuchStored, http.StatusRequestEntityTooLarge, "too_much_stored", 0},
		{install.ErrTooManyLinks, http.StatusTooManyRequests, "too_many_links", time.Hour},
		{install.ErrStoreFull, http.StatusInsufficientStorage, "store_full", 0},
		{install.ErrStoreAway, http.StatusServiceUnavailable, "store_unavailable", askAgain},
		{install.ErrTrustUnknown, http.StatusServiceUnavailable, "trust_unknown", askAgain},
		{install.ErrBusy, http.StatusServiceUnavailable, "busy", askAgain},
	} {
		if !errors.Is(err, known.err) {
			continue
		}
		if known.again > 0 {
			w.Header().Set("Retry-After", seconds(known.again))
		}
		if known.status == http.StatusUnauthorized {
			w.Header().Set("WWW-Authenticate", "Bearer")
		}
		writeError(w, known.status, known.code, err.Error())
		return
	}
	if r.Context().Err() != nil {
		h.deps.Logger.Info("a client went away", slog.String("path", r.URL.Path))
	}
	h.serviceError(w, r, err) // what the builds say, and an app that cannot be installed
}

func seconds(d time.Duration) string { return strconv.Itoa(int(d.Seconds())) }

// --- requests of one address -------------------------------------------------

// addressLimit counts requests in this replica and for this minute. It writes no address down.
type addressLimit struct {
	most int
	now  func() time.Time

	mu    sync.Mutex
	since time.Time
	seen  map[netip.Prefix]int
}

const (
	addressMinute = time.Minute
	// mostAddresses bounds the memory. Whoever has that many starts a new minute for all, and
	// would not be stopped by a limit for each of them either.
	mostAddresses = 50_000
)

// take returns 0 if the address may go on, else how long it has to wait.
func (l *addressLimit) take(address string) time.Duration {
	var from netip.Prefix // what is no address counts as one
	if a, err := netip.ParseAddr(address); err == nil {
		bits := 32
		if a = a.Unmap(); a.Is6() {
			bits = 64 // a connection gets that many at least
		}
		from, _ = a.WithZone("").Prefix(bits)
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	if l.seen == nil || now.Sub(l.since) >= addressMinute || len(l.seen) >= mostAddresses {
		l.since, l.seen = now, map[netip.Prefix]int{}
	}
	if l.seen[from] >= l.most {
		return addressMinute - now.Sub(l.since)
	}
	l.seen[from]++
	return 0
}

func (l *addressLimit) middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if wait := l.take(sharedserver.ClientIP(r.Header, r.RemoteAddr)); wait > 0 {
			w.Header().Set("Retry-After", seconds(wait+time.Second))
			writeError(w, http.StatusTooManyRequests, "too_many_requests", "too many requests from this address, try again in a minute")
			return
		}
		next.ServeHTTP(w, r)
	})
}

var _ install.Builds = (*builds.Service)(nil)
