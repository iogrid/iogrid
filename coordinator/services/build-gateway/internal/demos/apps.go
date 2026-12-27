package demos

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/archive"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/builds"
)

// The phone of its owner is a whole phone, with a home screen and as many apps as he puts on it (ADR 0008, section 12). Whoever
// has a link from somebody gets one app and nothing else of the phone, so only an owned link has a list of apps, and only
// its orders say so to the program of the device: see order.
//
// The link itself has the oldest of its apps, as it had when there could be only one. So a pod of the release before opens the
// phone with that one, and a link that such a pod has made, without a list, is a phone with one app.
//
// A phone may also have no app at all: then its link has the build "", which no build is called. A pod of the release before puts an app
// without a name and without a build on the list of such a link (adoptAll there). That is none, wherever the list is read.

// OwnedApp is an app of an owned link.
type OwnedApp struct {
	ID       string    `json:"id"`
	App      string    `json:"app"`
	AppID    string    `json:"app_id,omitempty"` // its package name, or its bundle identifier: see theApp
	BuildID  string    `json:"build_id"`
	Artifact string    `json:"artifact"`
	Bytes    int64     `json:"bytes"`
	AddedAt  time.Time `json:"added_at"`
	// Waits: the phone is open without it, or with an older build of it. It is there at the next opening.
	Waits bool `json:"waits,omitempty"`
	// Runs is the older build of it that is on the open phone meanwhile. Not there: the open phone does not have the app at all.
	Runs *OlderBuild `json:"runs,omitempty"`
	// At is when the build of BuildID was ready, or sent. It is there beside Runs.
	At *time.Time `json:"at,omitempty"`
	// NotInstalled: it did not get onto the phone at the last opening, or its file is not there any more. What was saved of it
	// is still there.
	NotInstalled bool `json:"not_installed,omitempty"`
	// Why it is not installed, in the words of the phone. Not there: nobody has said it.
	Why string `json:"why,omitempty"`
}

// OlderBuild is a build of an app that is on an open phone, while a newer one waits for the next opening.
type OlderBuild struct {
	BuildID  string     `json:"build_id"`
	Artifact string     `json:"artifact"`
	At       *time.Time `json:"at,omitempty"` // package phones says it
}

// Refusals of an app for a phone that is there already.
var (
	ErrOtherPhone = &Refusal{"other_phone", "this app is for the other kind of phone"}
	ErrManyApps   = &Refusal{"too_many_apps", fmt.Sprintf("a phone has at most %d apps; remove one first", mostApps)}
	ErrAppsLarge  = &Refusal{"apps_too_large", "the apps of this phone are too large together; remove one first, or make a new phone for this one"}
	// Only a phone with a home screen is of use without any app.
	ErrNeedsApp  = &Refusal{"app_needed", "a phone of this kind needs an app"}
	ErrLastApp   = &Refusal{"last_app", "it is the only app of this phone, and phones of this kind need one; delete the phone instead"}
	ErrNoName    = &Refusal{ErrNoApp.Code, "the app does not say what it is called: its Info.plist has no CFBundleIdentifier"}
	ErrNoSuchApp = &Refusal{"no_such_app", "this phone has no such app"}
	// The order could name only the other one, and the machine would take the first for one that he has removed, with its data.
	ErrNameless = &Refusal{"app_without_name", "the app of this phone does not say what it is called, so there can be no other one beside it"}
)

// mostApps of one phone: each has to be fetched and installed before the phone is there.
const mostApps = 20

const ownedApps = `
SELECT link_id, id, app, build_id, artifact, bytes, added_at, app_id, not_installed, why FROM build_gateway_demo_link_apps WHERE link_id = ANY($1) AND build_id <> ''
UNION ALL
SELECT id, id, app, build_id, artifact, 0, created_at, '', FALSE, '' FROM build_gateway_demo_links l
 WHERE id = ANY($1) AND owned AND build_id <> '' AND NOT EXISTS (SELECT FROM build_gateway_demo_link_apps a WHERE a.link_id = l.id)
 ORDER BY 7, 2`

// AppsOf returns the apps of these owned links, the oldest first.
func (s *Service) AppsOf(ctx context.Context, q Reader, links []string) (map[string][]OwnedApp, error) {
	if len(links) == 0 {
		return nil, nil
	}
	return appsOf(ctx, q, links...)
}

func appsOf(ctx context.Context, q Reader, links ...string) (map[string][]OwnedApp, error) {
	rows, err := q.Query(ctx, ownedApps, links)
	if err != nil {
		return nil, err
	}
	all := map[string][]OwnedApp{}
	var link string
	var a OwnedApp
	_, err = pgx.ForEachRow(rows, []any{&link, &a.ID, &a.App, &a.BuildID, &a.Artifact, &a.Bytes, &a.AddedAt, &a.AppID, &a.NotInstalled, &a.Why}, func() error {
		all[link] = append(all[link], a)
		return nil
	})
	return all, err
}

func insertApp(ctx context.Context, tx pgx.Tx, link string, a OwnedApp) error {
	_, err := tx.Exec(ctx, `
INSERT INTO build_gateway_demo_link_apps (id, link_id, build_id, artifact, app, app_id, bytes) VALUES ($1, $2, $3, $4, $5, $6, $7)
ON CONFLICT (id) DO UPDATE SET build_id = excluded.build_id, artifact = excluded.artifact, app = excluded.app, app_id = excluded.app_id, bytes = excluded.bytes, not_installed = FALSE, why = ''`,
		a.ID, link, a.BuildID, a.Artifact, a.App, a.AppID, a.Bytes)
	return err
}

// takeOff takes apps off the list of a link. Without the last one the link has no app either: a link that a pod of the release before has
// made has no list, and would go on with that one.
func takeOff(ctx context.Context, tx pgx.Tx, link string, ids ...string) error {
	if len(ids) == 0 {
		return nil
	}
	if _, err := tx.Exec(ctx, `DELETE FROM build_gateway_demo_link_apps WHERE link_id = $1 AND id = ANY($2)`, link, ids); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `
UPDATE build_gateway_demo_links l SET build_id = '', artifact = '', app = ''
 WHERE id = $1 AND NOT EXISTS (SELECT FROM build_gateway_demo_link_apps a WHERE a.link_id = l.id AND a.build_id <> '')`, link)
	return err
}

// Also is done in the same step as a change of the apps, with the one that the link has now. Without any app that is the zero one.
type Also func(tx pgx.Tx, oldest OwnedApp) error

// change lets f change the apps of an owned link while nobody else does. The link is locked, and then also locks the phone.
func (s *Service) change(ctx context.Context, link string, f func(tx pgx.Tx, platform string, apps []OwnedApp) error, also Also) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error { return changeIn(ctx, tx, link, f, also) })
}

func changeIn(ctx context.Context, tx pgx.Tx, link string, f func(tx pgx.Tx, platform string, apps []OwnedApp) error, also Also) error {
	var platform string
	err := tx.QueryRow(ctx, `SELECT platform FROM build_gateway_demo_links WHERE id = $1 AND owned AND ended_at IS NULL FOR UPDATE`, link).Scan(&platform)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNoLink
	}
	if err != nil {
		return err
	}
	all, err := appsOf(ctx, tx, link)
	if err != nil {
		return err
	}
	if err := f(tx, platform, all[link]); err != nil {
		return err
	}
	if all, err = appsOf(ctx, tx, link); err != nil {
		return err
	}
	var oldest OwnedApp
	if len(all[link]) > 0 {
		oldest = all[link][0]
	}
	if _, err := tx.Exec(ctx, `UPDATE build_gateway_demo_links SET build_id = $2, artifact = $3, app = $4 WHERE id = $1`,
		link, oldest.BuildID, oldest.Artifact, oldest.App); err != nil {
		return err
	}
	return also(tx, oldest)
}

// AddApp puts one more app on the phone of an owned link: a result of a finished build. An app that is there already gets this
// build, and what the phone has saved of it stays. A phone that is open goes on without the change.
func (s *Service) AddApp(ctx context.Context, workspaceID, link, buildID, artifact string, also Also) error {
	if !s.on || len(s.whole) == 0 {
		return ErrOff
	}
	b, found, app, err := s.appOf(ctx, workspaceID, buildID, artifact, func(*builds.Build) error { return nil })
	if err != nil {
		return err
	}
	if app.id == "" {
		return ErrNoName
	}
	if err := s.adopt(ctx, workspaceID, link); unreadable(err) {
		return ErrNameless
	} else if err != nil {
		return err
	}
	now := OwnedApp{ID: newID(), App: app.name, BuildID: b.ID, Artifact: found.Name, Bytes: found.SizeBytes, AppID: app.id}
	var was *OwnedApp
	err = s.change(ctx, link, func(tx pgx.Tx, platform string, apps []OwnedApp) error {
		if platform != b.Platform {
			return ErrOtherPhone
		}
		if !s.Whole(platform) {
			return ErrOff
		}
		if slices.ContainsFunc(apps, func(a OwnedApp) bool { return a.AppID == "" }) {
			return ErrNameless
		}
		bytes, more := now.Bytes, len(apps) > 0
		if i := slices.IndexFunc(apps, func(a OwnedApp) bool { return a.AppID == now.AppID }); i >= 0 {
			now.ID, was = apps[i].ID, &apps[i]
			bytes -= was.Bytes
			more = len(apps) > 1
		} else if len(apps) >= mostApps {
			return ErrManyApps
		}
		for _, a := range apps {
			bytes += a.Bytes
		}
		if more && bytes > s.limits.Apps {
			return &Refusal{ErrAppsLarge.Code, fmt.Sprintf("the apps of one phone may have %d MB together; remove one first, or make a new phone for this one", s.limits.Apps>>20)}
		}
		// What a pod of the release before has put there would be an app without a name for such a pod, and it takes no other one beside it.
		if _, err := tx.Exec(ctx, `DELETE FROM build_gateway_demo_link_apps WHERE link_id = $1 AND build_id = ''`, link); err != nil {
			return err
		}
		return insertApp(ctx, tx, link, now)
	}, also)
	if err != nil {
		return err
	}
	// Until here the files go with their build. Whatever happens now, the caller calls KeepApps again.
	if err := s.KeepApp(ctx, b.ID); err != nil {
		return errors.Join(err, s.change(context.WithoutCancel(ctx), link, func(tx pgx.Tx, _ string, _ []OwnedApp) error {
			if was != nil {
				return insertApp(ctx, tx, link, *was)
			}
			return takeOff(ctx, tx, link, now.ID)
		}, also))
	}
	if was != nil {
		s.unneeded(ctx, was.BuildID)
	}
	return nil
}

// RemoveApp takes an app off the phone, also the last one. What the phone has saved of it goes with the next save.
func (s *Service) RemoveApp(ctx context.Context, link, id string, also Also) error {
	var gone OwnedApp
	err := s.change(ctx, link, func(tx pgx.Tx, platform string, apps []OwnedApp) error {
		i := slices.IndexFunc(apps, func(a OwnedApp) bool { return a.ID == id })
		switch {
		case i < 0:
			return ErrNoSuchApp
		case len(apps) == 1 && !s.Whole(platform):
			return ErrLastApp
		}
		gone = apps[i]
		return takeOff(ctx, tx, link, id)
	}, also)
	if err == nil {
		s.unneeded(ctx, gone.BuildID)
	}
	return err
}

// adopt gives a link its list, if a pod of the release before has made it. Its one app has to say what it calls itself, or a new
// build of the same one would stand beside it.
func (s *Service) adopt(ctx context.Context, workspaceID, link string) error {
	var build, artifact string
	err := s.pool.QueryRow(ctx, `
SELECT build_id, artifact FROM build_gateway_demo_links l
 WHERE id = $1 AND build_id <> '' AND NOT EXISTS (SELECT FROM build_gateway_demo_link_apps a WHERE a.link_id = l.id)`, link).Scan(&build, &artifact)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	b, err := s.builds.Get(ctx, workspaceID, build)
	if err != nil {
		return err
	}
	found, app, err := s.findApp(ctx, b, artifact)
	if err != nil {
		return err
	}
	return s.enlist(ctx, link, app.id, found.SizeBytes)
}

// unreadable: nobody can say what the app of a phone is called, today or later.
func unreadable(err error) bool {
	var no *Refusal
	return errors.As(err, &no) && no != ErrOff || errors.Is(err, builds.ErrNoSuchFile) || errors.Is(err, builds.ErrNotFound)
}

func (s *Service) enlist(ctx context.Context, link, appID string, bytes int64) error {
	_, err := s.pool.Exec(ctx, `
INSERT INTO build_gateway_demo_link_apps (id, link_id, build_id, artifact, app, app_id, bytes, added_at)
SELECT id, id, build_id, artifact, app, $2, $3, created_at FROM build_gateway_demo_links WHERE id = $1 ON CONFLICT DO NOTHING`, link, appID, bytes)
	return err
}

// adoptAll is adopt for what a pod of the release before has made, a few in each round. A link whose app nobody can read gets
// its list all the same, and its phone goes on as it was: see wholePhone.
func (s *Service) adoptAll(ctx context.Context) error {
	if !s.on || len(s.whole) == 0 {
		return nil
	}
	rows, err := s.pool.Query(ctx, `
SELECT id, workspace_id FROM build_gateway_demo_links l
 WHERE owned AND ended_at IS NULL AND build_id <> '' AND NOT EXISTS (SELECT FROM build_gateway_demo_link_apps a WHERE a.link_id = l.id) ORDER BY created_at DESC LIMIT 5`)
	if err != nil {
		return err
	}
	type link struct{ ID, Workspace string }
	due, err := pgx.CollectRows(rows, pgx.RowToStructByPos[link])
	var failed error
	for _, l := range due {
		err := s.adopt(ctx, l.Workspace, l.ID)
		if unreadable(err) {
			err = s.enlist(ctx, l.ID, "", 0)
		}
		failed = errors.Join(failed, err)
	}
	return errors.Join(err, failed)
}

// listedApp is an app of a phone as an order has it.
type listedApp struct {
	ID       string `json:"id"`
	Build    string `json:"build"`
	Artifact string `json:"artifact"`
	App      string `json:"app"`
	AppID    string `json:"app_id"`
	// Refused: the phone has it in its order, but did not take it.
	Refused bool `json:"refused,omitempty"`
}

func (l listedApp) is(a OwnedApp) bool {
	return l.ID == a.ID && l.Build == a.BuildID && l.Artifact == a.Artifact
}

// orNull keeps the NULL that says "no list". A list without any app is another thing: a whole phone that has none.
func orNull(apps []listedApp) any {
	if apps == nil {
		return nil
	}
	return apps
}

// wholePhone is the list for the order of an owned link. With nil its phone is that of a visitor, as it always was: with its
// oldest app and nothing else. That is so when phones of its platform are not whole, and with an app that nobody can name.
func (s *Service) wholePhone(ctx context.Context, tx pgx.Tx, link, platform string) (list []listedApp, err error) {
	if !s.Whole(platform) {
		return nil, nil
	}
	all, err := appsOf(ctx, tx, link)
	if err != nil {
		return nil, err
	}
	if len(all[link]) == 0 {
		return []listedApp{}, nil
	}
	for _, a := range all[link] {
		if a.AppID != "" {
			list = append(list, listedApp{ID: a.ID, Build: a.BuildID, Artifact: a.Artifact, App: a.App, AppID: a.AppID})
		}
	}
	return list, nil
}

// Waits says of an app of the phone that is open with this demo whether it comes only at the next opening.
func (d Stand) Waits(a OwnedApp) bool {
	return d.apps != nil && !slices.ContainsFunc(d.apps, func(l listedApp) bool { return l.is(a) })
}

// Runs is the build of an app that waits which the open phone has, if it has one. An app that was taken off and sent again is the same one.
func (d Stand) Runs(a OwnedApp) *OlderBuild {
	i := slices.IndexFunc(d.apps, func(l listedApp) bool { return l.ID == a.ID || l.AppID != "" && l.AppID == a.AppID })
	if i < 0 || d.apps[i].Refused {
		return nil
	}
	return &OlderBuild{BuildID: d.apps[i].Build, Artifact: d.apps[i].Artifact}
}

// What the machine of a phone says of an app at the end (docs/contracts/phones-v1).
const (
	appRemoved      = "removed"       // its owner has removed it on the phone itself
	appNotInstalled = "not_installed" // it did not get onto the phone
)

// longestWhy is how much of the reason we keep.
const longestWhy = 400

// AppsCame takes the word of the machine about the apps of its order as soon as they are on the phone, inside of WithMachine: refused has those that the
// phone did not take, by what they call themselves, with the reason. For an app that its owner has sent anew meanwhile it says nothing.
func (s *Service) AppsCame(ctx context.Context, tx pgx.Tx, m *Machine, refused map[string]string, also Also) error {
	if len(m.apps) == 0 {
		return nil
	}
	list := slices.Clone(m.apps)
	err := changeIn(ctx, tx, m.link, func(tx pgx.Tx, _ string, apps []OwnedApp) error {
		for i := range list {
			l := &list[i]
			var why string
			if why, l.Refused = refused[l.AppID]; !slices.ContainsFunc(apps, l.is) {
				continue
			}
			if _, err := tx.Exec(ctx, `UPDATE build_gateway_demo_link_apps SET not_installed = $3, why = $4 WHERE link_id = $1 AND id = $2`,
				m.link, l.ID, l.Refused, archive.OneLine(why, longestWhy)); err != nil {
				return err
			}
		}
		_, err := tx.Exec(ctx, `UPDATE build_gateway_demos SET apps = $2 WHERE id = $1`, m.demo, list)
		return err
	}, also)
	if errors.Is(err, ErrNoLink) { // the phone is gone for good
		err = nil
	}
	return err
}

// AppsDone takes the word of the machine about the apps that it had, inside of WithMachine. said has them by what they call
// themselves. Whatever its owner has changed on the page since then counts more. The files of the builds in let may go
// afterwards (KeepApp).
func (s *Service) AppsDone(ctx context.Context, tx pgx.Tx, m *Machine, said map[string]string, also Also) (let []string, err error) {
	if len(m.apps) == 0 {
		return nil, nil
	}
	err = changeIn(ctx, tx, m.link, func(tx pgx.Tx, _ string, apps []OwnedApp) error {
		var removed, missing []string
		for _, l := range m.apps {
			if !slices.ContainsFunc(apps, l.is) {
				continue
			}
			switch said[l.AppID] {
			case appRemoved:
				removed, let = append(removed, l.ID), append(let, l.Build)
			case appNotInstalled:
				missing = append(missing, l.ID)
			}
		}
		if err := takeOff(ctx, tx, m.link, removed...); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `
UPDATE build_gateway_demo_link_apps SET not_installed = COALESCE(id = ANY($2), FALSE), why = CASE WHEN id = ANY($2) THEN why ELSE '' END WHERE link_id = $1`, m.link, missing)
		return err
	}, also)
	if errors.Is(err, ErrNoLink) { // the phone is gone for good
		err = nil
	}
	return let, err
}

// KeepApps keeps the results that the apps of an owned link are in, for as long as it needs them. It may be repeated. An app whose
// file is gone already stays on the list, or the next opening would delete what is saved of it: its owner has to say so himself.
// The card names it. ErrAppGone: that is so with all of them, and there is one. seen are the builds that it has looked after, whatever became
// of them.
func (s *Service) KeepApps(ctx context.Context, link string) (seen []string, err error) {
	all, err := appsOf(ctx, s.pool, link)
	if err != nil {
		return nil, err
	}
	gone := 0
	for _, a := range all[link] {
		err := s.KeepApp(ctx, a.BuildID)
		if errors.Is(err, ErrAppGone) {
			gone++
			err = s.missing(ctx, a.ID, a.BuildID)
		}
		if err != nil {
			return nil, err
		}
		seen = append(seen, a.BuildID)
	}
	if gone > 0 && gone == len(all[link]) {
		return seen, ErrAppGone
	}
	return seen, nil
}

// missing says on the card that an app did not get onto the phone, unless its owner has sent another version of it meanwhile.
func (s *Service) missing(ctx context.Context, app, build string) error {
	_, err := s.pool.Exec(ctx, `UPDATE build_gateway_demo_link_apps SET not_installed = TRUE, why = 'its file is not kept any more' WHERE id = $1 AND build_id = $2`, app, build)
	return err
}

// goneApp is the error of an order that has no file for one of the apps of a whole phone.
type goneApp struct{ id, build, app string }

func (g goneApp) Error() string { return "the file of " + g.app + " is gone" }

// goneIs names the app when that is what err says.
func goneIs(a listedApp, err error) error {
	if errors.Is(err, ErrAppGone) || errors.Is(err, builds.ErrNotFound) {
		return goneApp{a.ID, a.Build, a.App}
	}
	return err
}

// unneeded lets the results of a build go, if nothing else needs them. It has no error: the link does not have them any more.
func (s *Service) unneeded(ctx context.Context, build string) {
	if build == "" {
		return
	}
	if err := s.keep(ctx, build); err != nil && !errors.Is(err, builds.ErrNoSuchFile) {
		s.log.Warn("the results of a build are kept too long", slog.String("build_id", build), slog.String("error", err.Error()))
	}
}
