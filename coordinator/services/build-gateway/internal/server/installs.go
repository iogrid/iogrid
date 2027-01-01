package server

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/auth"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/builds"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/install"
	sharedserver "github.com/iogrid/iogrid/coordinator/shared/server"
	"github.com/iogrid/iogrid/coordinator/shared/svcauth"
	"github.com/iogrid/iogrid/coordinator/shared/workload"
)

// The routes that bring a finished app to a phone (ADR 0005). A link, a key and a mark stand
// only in bodies and in the header Authorization, never in an address: addresses are written
// down by everything on the way. One thing is different: the browser of an Android phone fetches
// an app from an address and sends no key with it. That address is for one file and ten minutes,
// and SecretPaths keeps it out of our traces.

const (
	// makerWaits is how long the maker of a link waits for the file with one request.
	makerWaits = 45 * time.Second
	// frontWaits is the same behind the gateway of the web, which gives up after 10 seconds.
	frontWaits = 7 * time.Second
	// askAgain is what a client should wait before the next try.
	askAgain = 5 * time.Second
)

// filesPath is in front of the addresses of the files for Android.
const filesPath = "/v1/install-files/"

// SecretPaths are the beginnings of the paths that have a secret in them.
var SecretPaths = []string{filesPath}

// perSecret is how many requests in a minute may come with the same link or the same key. A
// file of 500 MB in pieces of 2 MB stays below it.
//
// Nothing here goes by the address of the caller: behind some entries all iPhones have the same
// one, and a stranger could then stop the installs of everybody. Nor is there a number for all
// unknown links together: it would refuse the real ones too. They stand in one line with them
// (install.strangers), and guessing 256 random bits is hopeless without any limit.
var perSecret = 300 // a test changes it

func (h *handlers) mountInstalls(r chi.Router, limit func(http.Handler) http.Handler, idle func(http.Handler) http.Handler) {
	h.often = &secretLimit{most: perSecret, now: time.Now}
	// Each path has a router of its own, so that noStore also sees what no route takes.
	r.Route("/v1/install-links", func(r chi.Router) {
		r.Use(noStore, h.forLinkPage, h.needInstalls)
		r.With(limit).Post("/lookup", h.lookupLink)
		r.With(limit).Post("/download", h.downloadLink)
	})
	r.Route(filesPath, func(r chi.Router) {
		r.Use(noStore, h.needInstalls)
		r.With(idle).Get("/{address}/{name}", h.addressedFile)
		r.With(idle).Head("/{address}/{name}", h.addressedFile)
	})
	r.Route("/v1/installs", func(r chi.Router) {
		r.Use(noStore, h.needInstalls)
		r.With(limit).Post("/", h.redeemLink)
		r.With(limit).Post("/events", h.installEvent)
		r.With(limit).Get("/current", h.installation)
		r.With(limit).Delete("/current", h.removeInstallation)
		r.With(limit).Get("/current/rights", h.installedRights)
		r.With(idle).Get("/current/app", h.installedFile)
	})
	r.With(noStore, h.serviceTokenMiddleware, limit).Get("/internal/v1/workspaces/{workspace}/credit", func(w http.ResponseWriter, r *http.Request) {
		h.balance(w, r, chi.URLParam(r, "workspace"))
	})
	// What runs on the computers of a person. gateway-bff takes both from his login and from providers-svc.
	r.With(noStore, h.serviceTokenMiddleware, limit).Get("/internal/v1/owners/{owner}/running", func(w http.ResponseWriter, r *http.Request) {
		owner, computers := chi.URLParam(r, "owner"), r.URL.Query()["provider"]
		running, err := h.deps.Service.RunningOn(r.Context(), owner, computers)
		if err == nil && h.deps.Programs != nil {
			var programs []builds.Running
			programs, err = h.deps.Programs(r.Context(), owner, computers)
			running = append(running, programs...)
		}
		if err != nil {
			h.serviceError(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"running": running})
	})
	// For gateway-bff, which has checked that the person is a member of the workspace.
	r.Route("/internal/v1/workspaces/{workspace}/builds", func(r chi.Router) {
		r.Use(noStore, h.serviceTokenMiddleware)
		r.With(limit).Get("/", func(w http.ResponseWriter, r *http.Request) {
			ordered, err := h.deps.Service.Ordered(r.Context(), chi.URLParam(r, "workspace"))
			if err != nil {
				h.serviceError(w, r, err)
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"builds": ordered})
		})
		r.With(onlyIDs, limit).Get("/{id}", func(w http.ResponseWriter, r *http.Request) {
			one, err := h.deps.Service.OneOrdered(r.Context(), chi.URLParam(r, "workspace"), chi.URLParam(r, "id"))
			if err != nil {
				h.serviceError(w, r, err)
				return
			}
			writeJSON(w, http.StatusOK, one)
		})
		r.With(onlyIDs, idle).Get("/{id}/shown/{name}", h.getShown)
		h.testFlightRoutes(r.With(h.needTestFlight, onlyIDs, limit), signedInAs)
		h.linkRoutes(r.With(h.needInstalls, onlyIDs, limit), frontWaits, func(r *http.Request) string { return chi.URLParam(r, "workspace") })
	})
}

// linkRoutes are the calls of a maker about the links for one build. wait is how long the first
// one may take.
func (h *handlers) linkRoutes(r chi.Router, wait time.Duration, maker func(*http.Request) string) {
	r.Post("/{id}/install-links", func(w http.ResponseWriter, r *http.Request) { h.newLink(w, r, maker(r), wait) })
	r.Get("/{id}/install-links", func(w http.ResponseWriter, r *http.Request) { h.listLinks(w, r, maker(r)) })
	r.Delete("/{id}/install-links", func(w http.ResponseWriter, r *http.Request) {
		file, ok := oneFile(r.URL.RawQuery)
		if !ok {
			writeError(w, http.StatusBadRequest, "invalid_query", "nothing was taken back: the address may have ?file=<name of a result>, once, and nothing else; without it everything of the build is taken back")
			return
		}
		h.done(w, r, h.deps.Installs.Withdraw(r.Context(), maker(r), chi.URLParam(r, "id"), file))
	})
	r.Delete("/{id}/install-links/{link}", func(w http.ResponseWriter, r *http.Request) {
		h.done(w, r, h.deps.Installs.WithdrawLink(r.Context(), maker(r), chi.URLParam(r, "id"), chi.URLParam(r, "link")))
	})
}

// oneFile returns the result that a query names, or nothing if there is no query. It takes no
// other one: with a slip in "file", or nothing behind it, the caller did not mean all results.
func oneFile(query string) (string, bool) {
	if query == "" {
		return "", true
	}
	q, err := url.ParseQuery(query)
	if err != nil || len(q) != 1 || len(q["file"]) != 1 || q["file"][0] == "" {
		return "", false
	}
	return q["file"][0], true
}

// noStoreForLinks is noStore for the paths of linkRoutes and testFlightRoutes. It stands in front of the sign-in,
// which refuses as well.
func noStoreForLinks(next http.Handler) http.Handler {
	noStored := noStore(next)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/install-links") || strings.HasSuffix(r.URL.Path, "/testflight") {
			noStored.ServeHTTP(w, r)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// noStore keeps the answers out of every cache, those that refuse something too.
func noStore(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		next.ServeHTTP(w, r)
	})
}

// forLinkPage lets the page behind a link read the answers, the refusals too: it is on another
// host, and a browser gives a page such an answer only if the answer names its website. That is
// no protection. Everybody else gets the same answers as before, and the reference alone is the
// right. A page never uses a link up, so /v1/installs has none of this.
func (h *handlers) forLinkPage(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Add("Vary", "Origin")
		if origin := r.Header.Get("Origin"); origin != "" && origin == h.deps.InstallBase {
			w.Header().Set("Access-Control-Allow-Origin", origin)
			w.Header().Set("Access-Control-Expose-Headers", "Retry-After")
			if r.Method == http.MethodOptions { // the browser asks before it sends JSON
				w.Header().Set("Access-Control-Allow-Methods", http.MethodPost)
				w.Header().Set("Access-Control-Allow-Headers", "Content-Type")
				w.Header().Set("Access-Control-Max-Age", "600")
				w.WriteHeader(http.StatusNoContent)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

func (h *handlers) needInstalls(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if h.deps.Installs == nil {
			writeError(w, http.StatusServiceUnavailable, "no_installs", "this installation cannot bring apps to a phone: it has no database or no object store")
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
		h.deps.Callers.Count(r, workload.GatewayBFF)
		next.ServeHTTP(w, r)
	})
}

// --- /v1/builds/{id}/install-links -------------------------------------------

// appJSON is an app as its maker sees it. For Android bundle_id is the package.
type appJSON struct {
	Platform   string `json:"platform"`
	Name       string `json:"name"`
	BundleID   string `json:"bundle_id"`
	Version    string `json:"version"`
	Build      string `json:"build"`
	MinimumIOS string `json:"minimum_ios"`
	Size       int64  `json:"size"`
	SHA256     string `json:"sha256"`
	*androidJSON
}

// androidJSON are the fields that only an app for Android has.
type androidJSON struct {
	MinimumAndroid    string `json:"minimum_android"`
	PackageName       string `json:"package_name"`
	CertificateSHA256 string `json:"certificate_sha256"`
	// Registered is whether Google knows the maker of the app. We cannot ask yet.
	Registered  string   `json:"registered"`
	Permissions []string `json:"permissions"`
	Warnings    []string `json:"warnings"`
}

func androidOf(f *install.File) *androidJSON {
	a := f.Facts.Android
	if a == nil {
		return nil
	}
	return &androidJSON{MinimumAndroid: a.Minimum, PackageName: f.Facts.App.BundleID, CertificateSHA256: a.Certificate,
		Registered: "unknown", Permissions: append([]string{}, a.Permissions...), Warnings: append([]string{}, a.Warnings...)}
}

func appOf(f *install.File) appJSON {
	app := f.Facts.App
	return appJSON{Platform: f.Platform(), Name: app.Name, BundleID: app.BundleID, Version: app.Version, Build: app.Build, MinimumIOS: app.MinimumOS,
		Size: f.Bytes, SHA256: f.SHA256, androidJSON: androidOf(f)}
}

type linkAnswer struct {
	// Status is "making" while the file is not ready, and then "ready", with all the rest.
	Status string `json:"status"`
	// ID is what the maker calls the link by later. It is no secret, unlike what stands behind
	// the # in Link.
	ID        string         `json:"id"`
	Link      string         `json:"link"`
	Kind      string         `json:"kind"`
	ExpiresAt time.Time      `json:"expires_at"`
	App       appJSON        `json:"app"`
	Rights    install.Rights `json:"rights"`
}

func (h *handlers) newLink(w http.ResponseWriter, r *http.Request, workspaceID string, wait time.Duration) {
	var body struct {
		// File names a result of the build. It may be left out if only one can be meant.
		File string `json:"file"`
	}
	if err := decodeJSON(r, &body); sharedserver.Late(err) {
		bodyError(w, r, err)
		return
	} else if err != nil && !errors.Is(err, io.EOF) {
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
	writeJSON(w, http.StatusCreated, linkAnswer{
		Status: "ready", ID: offer.ID, Link: h.deps.InstallBase + "/install/b#" + offer.Reference.Reveal(), Kind: offer.Kind, ExpiresAt: offer.ExpiresAt.UTC(),
		App: appOf(offer.File), Rights: offer.Rights,
	})
}

// putSigned takes back an app for Android that its maker has signed (docs/contracts/builds-v1).
func (h *handlers) putSigned(w http.ResponseWriter, r *http.Request) {
	id, _ := auth.IdentityFrom(r.Context())
	f, err := h.deps.Installs.TakeSigned(r.Context(), id.WorkspaceID, chi.URLParam(r, "id"), chi.URLParam(r, "result"), checksum(r), r.ContentLength, r.Body)
	if err != nil {
		h.installError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]appJSON{"app": appOf(f)})
}

type linkState struct {
	ID        string     `json:"id"`
	State     string     `json:"state"`
	CreatedAt time.Time  `json:"created_at"`
	ExpiresAt time.Time  `json:"expires_at"`
	UsedAt    *time.Time `json:"used_at,omitempty"`
}

func (h *handlers) listLinks(w http.ResponseWriter, r *http.Request, workspaceID string) {
	links, err := h.deps.Installs.Links(r.Context(), workspaceID, chi.URLParam(r, "id"))
	if err != nil {
		h.installError(w, r, err)
		return
	}
	out := make([]linkState, len(links))
	for i, l := range links {
		out[i] = linkState(l)
	}
	writeJSON(w, http.StatusOK, map[string]any{"links": out})
}

// done answers that it is done, and no more, or why it is not.
func (h *handlers) done(w http.ResponseWriter, r *http.Request, err error) {
	if err != nil {
		h.installError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// --- POST /v1/install-links/lookup and /download, and POST /v1/installs --------

// linkRequest is what a request says about a link.
type linkRequest struct {
	Reference string `json:"reference"`
	Attempt   any    `json:"attempt"`
}

// attempt returns nil if there is none. What is no text is not taken for that.
func (b linkRequest) attempt() *string {
	if b.Attempt == nil {
		return nil
	}
	text, _ := b.Attempt.(string)
	return &text
}

// aboutLink returns an empty one if it cannot be read. The error is not told: its text could have
// a piece of the body. If the body is late, that is the answer and ok is false: the helper would
// give up a good link that is "unknown".
func aboutLink(w http.ResponseWriter, r *http.Request) (b linkRequest, ok bool) {
	err := json.NewDecoder(r.Body).Decode(&b)
	if sharedserver.Late(err) {
		bodyError(w, r, err)
		return linkRequest{}, false
	}
	if err != nil {
		return linkRequest{}, true
	}
	return b, true
}

type lookupAnswer struct {
	Kind     string `json:"kind"`
	Platform string `json:"platform"`
	Name     string `json:"name"`
	// Maker is empty: nobody has checked a name yet, and one that is only claimed would help
	// whoever claims to be somebody else.
	Maker      string    `json:"maker"`
	Size       int64     `json:"size"`
	MinimumIOS string    `json:"minimum_ios"`
	ExpiresAt  time.Time `json:"expires_at"`
	Usable     bool      `json:"usable"`
	*androidJSON
}

func lookupOf(l *install.Link) lookupAnswer {
	app := l.File.Facts.App
	return lookupAnswer{Kind: l.Kind, Platform: l.File.Platform(), Name: app.Name, Size: l.File.Bytes, MinimumIOS: app.MinimumOS,
		ExpiresAt: l.ExpiresAt.UTC(), Usable: true, androidJSON: androidOf(l.File)}
}

func (h *handlers) lookupLink(w http.ResponseWriter, r *http.Request) {
	link, ok := aboutLink(w, r)
	if !ok || h.tooOften(w, link.Reference) {
		return
	}
	l, err := h.deps.Installs.Lookup(r.Context(), link.Reference)
	if err != nil {
		h.installError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, lookupOf(l))
}

type downloadAnswer struct {
	// URL is an address of the file. Whoever has it has the right to fetch it, for ten minutes.
	URL       string    `json:"url"`
	ExpiresAt time.Time `json:"expires_at"`
	Size      int64     `json:"size"`
	SHA256    string    `json:"sha256"`
}

func (h *handlers) downloadOf(d *install.Download) downloadAnswer {
	return downloadAnswer{URL: h.deps.PublicBase + filesPath + d.Address.Reveal() + "/" + d.Name, ExpiresAt: d.ExpiresAt.UTC(),
		Size: d.File.Bytes, SHA256: d.File.SHA256}
}

func (h *handlers) downloadLink(w http.ResponseWriter, r *http.Request) {
	link, ok := aboutLink(w, r)
	if !ok || h.tooOften(w, link.Reference) {
		return
	}
	d, err := h.deps.Installs.Download(r.Context(), link.Reference)
	if err != nil {
		h.installError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, h.downloadOf(d))
}

// addressedFile answers a browser that has got an address from downloadLink.
func (h *handlers) addressedFile(w http.ResponseWriter, r *http.Request) {
	address := chi.URLParam(r, "address")
	// From here on nobody can write the address down by accident.
	r = r.WithContext(r.Context())
	r.URL, r.RequestURI = &url.URL{Path: filesPath}, filesPath
	if h.tooOften(w, address) {
		return
	}
	file, name, f, err := h.deps.Installs.OpenAddress(r.Context(), address)
	if err != nil {
		h.installError(w, r, err)
		return
	}
	defer func() { _ = f.Close() }()
	serveAs(w, r, f, "application/vnd.android.package-archive", name, file.SHA256)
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

// phoneApp is what the helper needs to know of an app to sign it.
type phoneApp struct {
	Name       string `json:"name"`
	MinimumIOS string `json:"minimum_ios"`
	// Statement is our own word so far. That of the Mac, with its signature, comes beside it.
	Statement statementJSON `json:"statement"`
}

func phoneAppOf(f *install.File) phoneApp {
	app := f.Facts.App
	return phoneApp{Name: app.Name, MinimumIOS: app.MinimumOS, Statement: statementJSON{SHA256: f.SHA256, Size: f.Bytes,
		BundleID: app.BundleID, Version: app.Version, Build: app.Build, BuiltAt: f.Facts.BuiltAt.UTC()}}
}

type installAnswer struct {
	Kind string `json:"kind"`
	phoneApp
	InstallationKey string `json:"installation_key"`
	MakerMark       string `json:"maker_mark,omitempty"`
}

func (h *handlers) redeemLink(w http.ResponseWriter, r *http.Request) {
	link, ok := aboutLink(w, r)
	if !ok || h.tooOften(w, link.Reference) {
		return
	}
	in, err := h.deps.Installs.Redeem(r.Context(), link.Reference, link.attempt())
	if err != nil {
		h.installError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, installAnswer{Kind: in.Kind, phoneApp: phoneAppOf(in.File), InstallationKey: in.Key.Reveal(), MakerMark: in.Mark.Reveal()})
}

// --- with the key of an installation: /v1/installs/current and /v1/installs/events ---

type currentAnswer struct {
	Kind string `json:"kind"`
	// Installed is what is on the iPhone. A newer version, for the kinds that can have one, comes
	// beside it.
	Installed phoneApp `json:"installed"`
	// KnownUntil is in whole seconds, and never later than it is.
	KnownUntil time.Time `json:"known_until"`
}

// installation answers a helper that wants to renew an app. It says all there is to know, so a
// helper that has not asked for weeks has missed nothing.
func (h *handlers) installation(w http.ResponseWriter, r *http.Request) {
	key := svcauth.Bearer(r.Header)
	if h.tooOften(w, key) {
		return
	}
	in, err := h.deps.Installs.Current(r.Context(), key)
	if err != nil {
		h.installError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, currentAnswer{Kind: in.Kind, Installed: phoneAppOf(in.File), KnownUntil: in.KnownUntil().UTC().Truncate(time.Second)})
}

// installEvent takes the reports of the helper. It ignores what it does not know in a body: a
// helper may say more than we need.
func (h *handlers) installEvent(w http.ResponseWriter, r *http.Request) {
	key := svcauth.Bearer(r.Header)
	if h.tooOften(w, key) {
		return
	}
	var body struct {
		Event  string `json:"event"`
		SHA256 string `json:"sha256"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); sharedserver.Late(err) {
		bodyError(w, r, err)
		return
	} else if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_body", `the body has to be {"event": "installed" or "renewed", "sha256": "<that of the file>"}`)
		return
	}
	h.done(w, r, h.deps.Installs.Report(r.Context(), key, body.Event, body.SHA256))
}

func (h *handlers) removeInstallation(w http.ResponseWriter, r *http.Request) {
	key := svcauth.Bearer(r.Header)
	if h.tooOften(w, key) {
		return
	}
	h.done(w, r, h.deps.Installs.Remove(r.Context(), key))
}

// installedRights is a call of its own, so that no other one has to read the list.
func (h *handlers) installedRights(w http.ResponseWriter, r *http.Request) {
	key := svcauth.Bearer(r.Header)
	if h.tooOften(w, key) {
		return
	}
	rights, err := h.deps.Installs.Rights(r.Context(), key)
	if err != nil {
		h.installError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, rights)
}

func (h *handlers) installedFile(w http.ResponseWriter, r *http.Request) {
	key := svcauth.Bearer(r.Header)
	if h.tooOften(w, key) {
		return
	}
	file, f, err := h.deps.Installs.Open(r.Context(), key, r.URL.Query().Get("sha256"))
	if err != nil {
		h.installError(w, r, err)
		return
	}
	defer func() { _ = f.Close() }()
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
		{install.ErrLinkReplaced, http.StatusGone, "link_replaced", 0},
		{install.ErrLinkWithdrawn, http.StatusGone, "link_withdrawn", 0},
		{install.ErrAttempt, http.StatusBadRequest, "invalid_attempt", 0},
		{install.ErrKeyUnknown, http.StatusUnauthorized, "key_unknown", 0},
		{install.ErrReplaced, http.StatusGone, "replaced", 0},
		{install.ErrWithdrawn, http.StatusGone, "withdrawn", 0},
		{install.ErrOtherFile, http.StatusNotFound, "no_such_file", 0},
		{install.ErrEvent, http.StatusBadRequest, "invalid_event", 0},
		{install.ErrFileReplaced, http.StatusGone, "replaced", 0},
		{install.ErrNoResult, http.StatusBadRequest, "unknown_result", 0},
		{install.ErrNotFinished, http.StatusConflict, "build_not_succeeded", 0},
		{install.ErrSeveralApps, http.StatusConflict, "several_apps", 0},
		{install.ErrNotSigned, http.StatusConflict, "not_signed", 0},
		{install.ErrOtherPlatform, http.StatusConflict, "other_platform", 0},
		{install.ErrNoApp, http.StatusUnprocessableEntity, "no_app", 0},
		{install.ErrNotTrusted, http.StatusUnprocessableEntity, "mac_not_trusted", 0},
		{install.ErrTooMuchStored, http.StatusRequestEntityTooLarge, "too_much_stored", 0},
		{install.ErrTooManyLinks, http.StatusTooManyRequests, "too_many_links", time.Hour},
		{install.ErrStoreFull, http.StatusInsufficientStorage, "store_full", 0},
		{install.ErrStoreAway, http.StatusServiceUnavailable, "store_unavailable", askAgain},
		{install.ErrTrustUnknown, http.StatusServiceUnavailable, "trust_unknown", askAgain},
		{install.ErrBusy, http.StatusServiceUnavailable, "busy", askAgain},
		{install.ErrCrowd, http.StatusServiceUnavailable, "busy", askAgain},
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
	if errors.Is(r.Context().Err(), context.Canceled) {
		h.deps.Logger.Info("a client went away", slog.String("path", r.URL.Path))
		// One whose body was late still listens. Without an answer he would hear 200, and nothing is done.
		writeError(w, http.StatusRequestTimeout, "late_body", "the body of the request did not arrive in time")
		return
	}
	h.serviceError(w, r, err) // what the builds say, and an app that cannot be installed
}

func seconds(d time.Duration) string { return strconv.Itoa(int(d.Seconds())) }

// --- requests for one link or one key ----------------------------------------

// secretLimit counts in this replica, for this minute, the requests that came with the same
// link or the same key.
type secretLimit struct {
	most int
	now  func() time.Time

	mu    sync.Mutex
	since time.Time
	seen  map[install.Hash]int
}

// mostSecrets bounds the memory. When there are more, a new minute begins for all: then a
// limit is a little too wide, and nobody is refused because of others.
const mostSecrets = 50_000

// take returns 0 if there may be one more request, else how long to wait.
func (l *secretLimit) take(secret install.Hash) time.Duration {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	if l.seen == nil || now.Sub(l.since) >= time.Minute || len(l.seen) >= mostSecrets {
		l.since, l.seen = now, map[install.Hash]int{}
	}
	if l.seen[secret] >= l.most {
		return time.Minute - now.Sub(l.since)
	}
	l.seen[secret]++
	return 0
}

// tooOften has answered if there were too many requests with this reference or key.
func (h *handlers) tooOften(w http.ResponseWriter, text string) bool {
	secret, ok := install.ParseSecret(text)
	if !ok {
		return false // it is refused without a question to the database
	}
	wait := h.often.take(secret.Hash())
	if wait > 0 {
		w.Header().Set("Retry-After", seconds(wait+time.Second))
		writeError(w, http.StatusTooManyRequests, "too_many_requests", "too many requests with the same link or key, try again in a minute")
	}
	return wait > 0
}

var _ install.Builds = (*builds.Service)(nil)
