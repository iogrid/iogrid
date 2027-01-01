package server

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/iogrid/iogrid/coordinator/services/providers-svc/internal/store"
	"github.com/iogrid/iogrid/coordinator/shared/svcauth"
	"github.com/iogrid/iogrid/coordinator/shared/uplink"
)

// Which version of iogridd a machine should have (docs/adr/0012, docs/RUNBOOKS.md 11). We name a
// version; the machine gets it itself, and takes only what Apple has signed for us.

// cutAfter: a program that hears that a version comes at once saves its phones and ends within
// five minutes. One that has not after this time does not obey, and loses its orders.
const cutAfter = 10 * time.Minute

// tried: when a version has run so long, it has shown that it works. The Mac itself takes ten
// minutes at most for that.
const tried = 15 * time.Minute

// firstShare: so many of 100 Macs get a version before the others. byName: an order for more
// machines than these by name counts as one for a share.
const (
	firstShare = 10
	byName     = 3
)

// silentAfter: a machine speaks once a minute.
const silentAfter = 5 * time.Minute

// ours is the version that a machine says it has. A trial version counts as the one it is for,
// and one that says nothing as older than any.
func ours(p store.Program) store.Version {
	version, _, _ := strings.Cut(p.Word.Version, "-")
	v, _ := store.ParseVersion(version)
	return v
}

// place of a machine among 100. It depends on nothing else, so a larger share holds the smaller one.
func place(id string) int {
	sum := sha256.Sum256([]byte(id))
	return int(binary.BigEndian.Uint64(sum[:8]) % 100)
}

// off says that an order is for nobody: it takes the one before back.
func off(o store.ProgramOrder) bool { return o.Share == 0 && len(o.Machines) == 0 }

// inForce takes the newest order of each version and way. orders begin with the newest.
func inForce(orders []store.ProgramOrder) []store.ProgramOrder {
	var out []store.ProgramOrder
	for _, o := range orders {
		if !slices.ContainsFunc(out, func(p store.ProgramOrder) bool { return p.Version == o.Version && p.Way == o.Way }) {
			out = append(out, o)
		}
	}
	return slices.DeleteFunc(out, off)
}

// reaches says whether an order is for this machine, which has an older version.
func reaches(o store.ProgramOrder, p store.Program) bool {
	v, _ := store.ParseVersion(o.Version)
	return v.Compare(ours(p)) > 0 && (slices.Contains(o.Machines, p.ProviderID) ||
		place(p.ProviderID) < o.Share && (o.EverySystem || p.Platform == store.PlatformMacOS))
}

// comes says whether a version comes to a machine without another word of its owner.
func comes(o store.ProgramOrder, p store.Program) bool {
	return o.Way != store.WayOffer || p.Always || p.Pressed == o.Version
}

// orderFor is what holds for a machine: the highest version that comes, or else the highest that
// its owner can have. So a repaired version reaches a machine that must have the one before. What
// it must have stands: it gets the higher one in the time of that order. nil: it has all.
func orderFor(orders []store.ProgramOrder, p store.Program, now time.Time) *store.ProgramOrder {
	var out, must *store.ProgramOrder
	for _, o := range inForce(orders) {
		if !reaches(o, p) {
			continue
		}
		if o.Way == store.WayMust && (must == nil || firmer(o, *must, now)) {
			must = &o
		}
		if out == nil || comes(o, p) && !comes(*out, p) || comes(o, p) == comes(*out, p) && higher(o, *out) {
			out = &o
		}
	}
	if must != nil {
		it := *out
		it.Way, it.At, it.Due, it.Now = must.Way, must.At, must.Due, must.Now
		return &it
	}
	return out
}

func higher(a, b store.ProgramOrder) bool {
	v, _ := store.ParseVersion(a.Version)
	w, _ := store.ParseVersion(b.Version)
	return v.Compare(w) > 0
}

// firmer of two orders for what a machine must have is the one that ends what runs there by now,
// and else the one whose time comes first.
func firmer(a, b store.ProgramOrder, now time.Time) bool {
	ends := func(o store.ProgramOrder) bool { return o.Now && !now.Before(*o.Due) }
	if ends(a) != ends(b) {
		return ends(a)
	}
	return a.Due.Before(*b.Due)
}

// refused says whether a machine gets orders: must is the version that it has to have first, and
// cut, that it also loses those it has.
func refused(o *store.ProgramOrder, now time.Time) (must string, cut bool) {
	if o == nil || o.Way != store.WayMust || now.Before(*o.Due) {
		return "", false
	}
	// The time may lie before the order: nobody could hear it earlier.
	since := *o.Due
	if o.At.After(since) {
		since = o.At
	}
	return o.Version, o.Now && now.After(since.Add(cutAfter))
}

// programAnswer is for the program, which reads version, go, asked, now, by and what. Asked: its owner has pressed the button
// for this version and waits for it, so the phones there move at once.
type programAnswer struct {
	Version string     `json:"version"`
	Way     string     `json:"way,omitempty"`
	Go      bool       `json:"go"`
	Asked   bool       `json:"asked,omitempty"`
	Now     bool       `json:"now"`
	By      *time.Time `json:"by,omitempty"`
	What    string     `json:"what,omitempty"`
}

func answerFor(orders []store.ProgramOrder, p store.Program, now time.Time) programAnswer {
	o := orderFor(orders, p, now)
	if o == nil {
		return programAnswer{}
	}
	return programAnswer{
		Version: o.Version, Way: o.Way, What: o.What, By: o.Due,
		Go: comes(*o, p), Asked: p.Pressed == o.Version,
		Now: o.Now && o.Due != nil && !now.Before(*o.Due),
	}
}

// programStates are the words of a program for how far it is.
var programStates = []string{"current", "offered", "fetching", "waiting", "installing", "failed"}

// tellVersion answers the program of a machine:
//
//	POST /api/v1/providers/{id}/program {"version": "0.1.7", "can": true, "state": "current", ...}
//	-> {"version": "0.1.8", "way": "offer", "go": false, "now": false, "what": "..."}
//
// An empty version: it has what it should have.
func tellVersion(st store.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var in store.ProgramWord
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10)).Decode(&in); err != nil || in.Version == "" ||
			len(in.Version) > 40 || !slices.Contains(programStates, in.State) || !versionOrNothing(in.Wanted) || !versionOrNothing(in.Asked) {
			svcauth.Error(w, http.StatusBadRequest, "invalid_argument", `"version" and a known "state" are needed`)
			return
		}
		in.Customers = min(max(in.Customers, 0), 1_000_000)
		in.Why = short(in.Why, 300)
		p, err := st.ProgramSays(r.Context(), chi.URLParam(r, "id"), in)
		if err != nil {
			answerOwner(w, r, err)
			return
		}
		orders, err := st.ProgramOrders(r.Context())
		if err != nil {
			answerOwner(w, r, err)
			return
		}
		answerJSON(w, answerFor(orders, p, time.Now()))
	}
}

func versionOrNothing(s string) bool {
	_, ok := store.ParseVersion(s)
	return ok || s == ""
}

// short keeps the words of a machine to one line of so many characters.
func short(s string, most int) string {
	words := []rune(strings.Join(strings.Fields(s), " "))
	return string(words[:min(len(words), most)])
}

func answerJSON(w http.ResponseWriter, out any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(out)
}

// MachineProgram is a machine as its owner and the administrators read it.
type MachineProgram struct {
	ProviderID string `json:"provider_id"`
	Name       string `json:"name"`
	OwnerID    string `json:"owner_user_id"`
	Platform   string `json:"platform"`
	Version    string `json:"version"`
	// State is the last word of the program; "old" for one from before this question.
	State     string     `json:"state"`
	Since     *time.Time `json:"since,omitempty"`
	Customers int        `json:"customers"`
	Why       string     `json:"why,omitempty"`
	Can       bool       `json:"can"`
	SeenAt    time.Time  `json:"seen_at"`
	Silent    bool       `json:"silent"`
	Always    bool       `json:"always"`
	Pressed   bool       `json:"pressed"`
	// Wanted is what we want there now, and Refused: until then it gets no orders.
	Wanted  *programAnswer `json:"wanted,omitempty"`
	Refused bool           `json:"refused"`
	// PausedAt: since then its owner has paused it on the website.
	PausedAt *time.Time `json:"paused_at,omitempty"`
	// SameAs is there while its owner is asked whether this is a machine from before, set up again. His answers are
	// removeProvider and otherComputer.
	SameAs *sameAs `json:"same_as,omitempty"`
	// OldKeySeenAt is there while another computer says that it is this one, with the key that this one had before it
	// was set up again: when it said so last. The owner reads what to do.
	OldKeySeenAt *time.Time `json:"old_key_seen_at,omitempty"`
	// StoppedAt: since then an administrator has stopped it (store.Provider.Held), and why, for its owner.
	StoppedAt  *time.Time `json:"stopped_at,omitempty"`
	StoppedWhy string     `json:"stopped_why,omitempty"`
	// Uplink is what its internet connection counts as, measured by us.
	Uplink *uplink.Uplink `json:"uplink,omitempty"`
	// LikeStopped is for the administrators alone.
	LikeStopped *LikeStopped `json:"like_stopped,omitempty"`
}

// tellsOldKey is how long after its last sign the owner reads of a computer with an old key. It says something every
// minute while it is on, and most are off at night.
const tellsOldKey = 24 * time.Hour

type sameAs struct {
	ID     string    `json:"id"`
	Name   string    `json:"name"`
	SeenAt time.Time `json:"seen_at"`
}

func viewOf(orders []store.ProgramOrder, p store.Program, now time.Time) MachineProgram {
	out := MachineProgram{
		ProviderID: p.ProviderID, Name: p.Name, OwnerID: p.OwnerUserID, Platform: string(p.Platform), Version: p.Word.Version,
		State: p.Word.State, Customers: p.Word.Customers, Why: p.Word.Why, Can: p.Word.Can, SeenAt: p.SeenAt, Always: p.Always,
	}
	if p.SaidAt.After(p.SeenAt) {
		out.SeenAt = p.SaidAt
	}
	out.Silent = now.Sub(out.SeenAt) > silentAfter
	if !p.PausedAt.IsZero() {
		out.PausedAt = &p.PausedAt
	}
	if p.SameAs != nil {
		out.SameAs = &sameAs{ID: p.SameAs.ID, Name: p.SameAs.Name, SeenAt: p.SameAs.SeenAt}
	}
	if !p.OldKeySeenAt.IsZero() && now.Sub(p.OldKeySeenAt) < tellsOldKey {
		out.OldKeySeenAt = &p.OldKeySeenAt
	}
	if !p.HeldAt.IsZero() {
		out.StoppedAt, out.StoppedWhy = &p.HeldAt, p.HeldWhy
	}
	if p.SaidAt.IsZero() {
		out.State = "old"
	} else {
		out.Since = &p.ChangedAt
	}
	order := orderFor(orders, p, now)
	if order != nil {
		answer := answerFor(orders, p, now)
		out.Wanted, out.Pressed = &answer, p.Pressed == order.Version
	}
	must, _ := refused(order, now)
	out.Refused = must != ""
	return out
}

// ProgramsView is what an administrator sees of all machines. An owner reads his machines only.
type ProgramsView struct {
	Machines []MachineProgram `json:"machines"`
	// Orders in force, and Log: each change, the newest first.
	Orders   []store.ProgramOrder `json:"orders,omitempty"`
	Log      []store.ProgramOrder `json:"log,omitempty"`
	Versions map[string]int       `json:"versions,omitempty"`
}

// ViewPrograms reads it, for all machines or for those of one owner.
func ViewPrograms(ctx context.Context, st store.Store, owner string) (ProgramsView, error) {
	out := ProgramsView{Machines: []MachineProgram{}}
	orders, err := st.ProgramOrders(ctx)
	if err != nil {
		return out, err
	}
	all, err := st.Programs(ctx, owner)
	if err != nil {
		return out, err
	}
	var stopped []store.Program
	if owner == "" {
		if stopped, err = st.StoppedPrograms(ctx); err != nil {
			return out, err
		}
	}
	uplinks := map[string]uplink.Uplink{}
	if book, ok := st.(store.AddressBook); ok {
		ids := make([]string, len(all))
		for i, p := range all {
			ids[i] = p.ProviderID
		}
		if uplinks, err = book.Uplinks(ctx, ids...); err != nil {
			return out, err
		}
	}
	versions := map[string]int{}
	for _, p := range all {
		if owner != "" && !p.HeldHere {
			p.HeldWhy = ""
		}
		one := viewOf(orders, p, time.Now())
		one.LikeStopped = likeStopped(p, stopped)
		if u, ok := uplinks[p.ProviderID]; ok {
			one.Uplink = &u
		}
		out.Machines = append(out.Machines, one)
		versions[p.Word.Version]++
	}
	if owner == "" {
		out.Orders, out.Log, out.Versions = inForce(orders), orders[:min(len(orders), 100)], versions
	}
	return out, nil
}

// programs answers GET /internal/v1/programs[?owner=<user id>] with a ProgramsView.
func programs(st store.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		owner := r.URL.Query().Get("owner")
		if _, err := uuid.Parse(owner); owner != "" && err != nil {
			svcauth.Error(w, http.StatusBadRequest, "invalid_argument", `"owner" is no user id`)
			return
		}
		out, err := ViewPrograms(r.Context(), st, owner)
		if err != nil {
			answerOwner(w, r, err)
			return
		}
		answerJSON(w, out)
	}
}

// Released reports whether we have given out a version: whether its package for Macs is there,
// which the release makes only when Apple has signed it.
type Released func(ctx context.Context, version string) (bool, error)

// ReleasedAt asks the releases of the provider program, for example
// https://github.com/iogrid/iogrid/releases/download/provider-v
func ReleasedAt(base string) Released {
	client := &http.Client{
		Timeout: 10 * time.Second,
		// A redirect to the file is the yes.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	return func(ctx context.Context, version string) (bool, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodHead, base+version+"/iogrid.pkg", nil)
		if err != nil {
			return false, err
		}
		resp, err := client.Do(req)
		if err != nil {
			return false, err
		}
		_ = resp.Body.Close()
		switch resp.StatusCode {
		case http.StatusOK, http.StatusFound:
			return true, nil
		case http.StatusNotFound:
			return false, nil
		}
		return false, fmt.Errorf("the releases answered %s", resp.Status)
	}
}

// NoOrder is why an order is not taken.
type NoOrder struct {
	Status int // of HTTP
	Code   string
	Why    string
}

func (e NoOrder) Error() string { return e.Why }

// doubts are why an order is taken only from somebody who insists: a version goes to machines by
// name first, then to a few of 100, then to all, one that is bad to nobody more, and no order ends
// another one unseen.
func doubts(in store.ProgramOrder, orders []store.ProgramOrder, all []store.Program, now time.Time) []string {
	var out []string
	macs, near, runs, failed, silent := 0, 0, 0, 0, 0
	lowest := 100 // place of a Mac that runs it
	for _, p := range all {
		if p.Platform != store.PlatformMacOS {
			continue
		}
		macs++
		if place(p.ProviderID) < firstShare {
			near++
		}
		if p.Word.Version == in.Version && now.Sub(p.SaidAt) <= silentAfter && now.Sub(p.ChangedAt) >= tried {
			runs++
			lowest = min(lowest, place(p.ProviderID))
		}
		switch {
		case p.Word.Wanted != in.Version:
		case p.Word.State == "failed":
			failed++
		case p.Word.State == "installing" && now.Sub(p.SaidAt) > silentAfter:
			silent++
		}
	}
	share := in.Share
	if named := len(in.Machines); named > byName {
		share = max(share, 100*named/max(macs, named), 1)
	}
	// What was before a stop counts no more.
	var stopped *store.ProgramOrder
	few := false
	for _, o := range orders {
		if o.Version != in.Version {
			continue
		}
		if off(o) {
			stopped = &o
			break
		}
		few = few || lowest < o.Share && o.Share <= firstShare && now.Sub(o.At) >= tried
	}
	if share > 0 && runs == 0 {
		out = append(out, fmt.Sprintf("no Mac has run %s for %.0f minutes yet: give it to up to %d by name first", in.Version, tried.Minutes(), byName))
	}
	if share > 0 && failed+silent > 0 {
		out = append(out, fmt.Sprintf("it has failed on %d Macs, %d have said nothing since they began to install it, and it runs on %d", failed, silent, runs))
	}
	if share > 0 && stopped != nil && !few {
		out = append(out, fmt.Sprintf("it was stopped on %s because: %s", stopped.At.UTC().Format("2 January, 15:04 UTC"), stopped.Reason))
	}
	if share > firstShare && !few {
		out = append(out, fmt.Sprintf("no Mac of a small share has run %s for %.0f minutes yet: give it to up to %d of 100 Macs first, which are %d of ours", in.Version, tried.Minutes(), firstShare, near))
	}
	for _, o := range inForce(orders) {
		if o.Version != in.Version || o.Way != in.Way {
			continue
		}
		lose := 0
		for _, p := range all {
			if reaches(o, p) && !reaches(in, p) {
				lose++
			}
		}
		if lose > 0 || in.Share < o.Share {
			out = append(out, fmt.Sprintf("this takes the place of the order for %s, %s, that is for %d of 100 Macs and %d by name: %d machines that still need it do not get it any more",
				o.Version, o.Way, o.Share, len(o.Machines), lose))
		}
	}
	return out
}

// OrderProgram says which machines should have a version, and how, and returns how many machines
// this order reaches. It takes the place of the order before for this version and way.
func OrderProgram(ctx context.Context, st store.Store, released Released, in store.ProgramOrder) (int, error) {
	no := func(why string) (int, error) { return 0, NoOrder{http.StatusBadRequest, "invalid_argument", why} }
	in.Reason, in.What = strings.TrimSpace(in.Reason), strings.TrimSpace(in.What)
	by, err := uuid.Parse(in.By)
	_, known := store.ParseVersion(in.Version)
	switch {
	case err != nil || in.Reason == "" || len(in.Reason) > 1000:
		return no(`"by", the user id of an administrator, and a "reason" of up to 1000 bytes are needed`)
	case !known:
		return no(`"version" is three numbers, like 0.1.8`)
	case in.Way != store.WayOffer && in.Way != store.WaySelf && in.Way != store.WayMust:
		return no(`"way" is offer, self or must`)
	case in.Share < 0 || in.Share > 100:
		return no(`"share" is a number from 0 to 100`)
	case in.Way != store.WayMust && (in.Due != nil || in.Now):
		return no(`"due" and "now" are for the way "must"`)
	case in.Way == store.WayMust && in.Due == nil && !off(in):
		return no(`"must" needs the time from which on a machine gets no orders without it, in "due"`)
	case in.What == "" && !off(in) || len(in.What) > 300 || strings.ContainsAny(in.What, "\r\n"):
		return no(`"what" says to the owner what is new, in one line of up to 300 bytes`)
	}
	for i, id := range in.Machines {
		machine, err := uuid.Parse(id)
		if err != nil {
			return no(fmt.Sprintf("there is no machine %q", id))
		}
		in.Machines[i] = machine.String()
		if _, err := st.Program(ctx, in.Machines[i]); errors.Is(err, store.ErrNotFound) {
			return no(fmt.Sprintf("there is no machine %q", id))
		} else if err != nil {
			return 0, err
		}
	}
	insists := in.Insist
	in.By, in.Insist = by.String(), false
	if off(in) {
		// A stop waits for nothing and asks nobody.
		return 0, st.AddProgramOrder(ctx, in)
	}
	switch there, err := released(ctx, in.Version); {
	case err != nil:
		return 0, NoOrder{http.StatusServiceUnavailable, "unavailable", "not known whether this version is released: " + err.Error()}
	case !there:
		return 0, NoOrder{http.StatusConflict, "not_released", "there is no signed package of " + in.Version + " for Macs, so no machine could take it"}
	}
	all, err := st.Programs(ctx, "")
	if err != nil {
		return 0, err
	}
	orders, err := st.ProgramOrders(ctx)
	if err != nil {
		return 0, err
	}
	if why := doubts(in, orders, all, time.Now()); len(why) > 0 {
		if !insists {
			return 0, NoOrder{http.StatusConflict, "insist", strings.Join(why, "; ")}
		}
		in.Insist = true
	}
	if err := st.AddProgramOrder(ctx, in); err != nil {
		return 0, err
	}
	reached := 0
	for _, p := range all {
		if reaches(in, p) {
			reached++
		}
	}
	return reached, nil
}

// orderProgram is OrderProgram for gateway-bff, which calls it for an administrator:
//
//	POST /internal/v1/programs/orders {"by": "<user id>", "reason": "...", "version": "0.1.8", "way": "self", "share": 10, ...}
//	-> {"machines": 12}
//
// 409 "insist": the message says why we want to hear it again, with "insist": true.
func orderProgram(st store.Store, released Released, log *slog.Logger) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var in store.ProgramOrder
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			svcauth.Error(w, http.StatusBadRequest, "invalid_argument", "this is no order: its JSON cannot be read or has a wrong kind of value")
			return
		}
		reached, err := OrderProgram(r.Context(), st, released, in)
		if no := (NoOrder{}); errors.As(err, &no) {
			svcauth.Error(w, no.Status, no.Code, no.Why)
			return
		}
		if err != nil {
			answerOwner(w, r, err)
			return
		}
		log.InfoContext(r.Context(), "a version was ordered", slog.String("version", in.Version), slog.String("way", in.Way),
			slog.Int("share", in.Share), slog.Int("named", len(in.Machines)), slog.Bool("now", in.Now), slog.Bool("insist", in.Insist),
			slog.String("by", in.By), slog.String("reason", in.Reason))
		answerJSON(w, map[string]int{"machines": reached})
	}
}

// ownerProgram keeps what an owner wants of a new version:
//
//	POST /internal/v1/providers/{id}/program {"by": "<user id>", "version": "0.1.8"}    get this one now
//	POST /internal/v1/providers/{id}/program {"by": "<user id>", "always": true}        get each one by itself
func ownerProgram(st store.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			By      string  `json:"by"`
			Version *string `json:"version"`
			Always  *bool   `json:"always"`
		}
		err := json.NewDecoder(r.Body).Decode(&in)
		by, idErr := uuid.Parse(in.By)
		known := in.Version != nil && *in.Version != "" && versionOrNothing(*in.Version)
		if err != nil || idErr != nil || in.Version == nil && in.Always == nil || in.Version != nil && !known {
			svcauth.Error(w, http.StatusBadRequest, "invalid_argument", `"by" and "version" or "always" are needed`)
			return
		}
		answerOwner(w, r, st.ProgramWanted(r.Context(), chi.URLParam(r, "id"), by.String(), in.Version, in.Always))
	}
}

// mustHave is for getBuildTrust, which workloads-svc asks before it gives a machine anything.
func mustHave(ctx context.Context, st store.Store, id string) (must string, cut bool, err error) {
	orders, err := st.ProgramOrders(ctx)
	if err != nil || len(orders) == 0 {
		return "", false, err
	}
	p, err := st.Program(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	now := time.Now()
	must, cut = refused(orderFor(orders, p, now), now)
	return must, cut, nil
}
