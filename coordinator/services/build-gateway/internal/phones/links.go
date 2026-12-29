package phones

import (
	"context"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/auth"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/builds"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/credit"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/demos"
)

// The links with which a person who is signed in shows an app to others. They are the links of package demos (ADR 0006), which
// a key makes as well: here are only their maker, what they have cost, and who may have them.

// Link is one of them, with what its visitors have cost the workspace.
type Link struct {
	demos.Shown
	// Minutes are those that cost something, and Amount is what they cost, until now for a phone that is open.
	Minutes int           `json:"minutes"`
	Amount  credit.Amount `json:"amount,string"`
}

// Links are the links of a workspace, whoever has made them.
func (s *Service) Links(ctx context.Context, workspaceID string) ([]Link, error) {
	shown, err := s.demos.ShownBy(ctx, workspaceID)
	if err != nil {
		return nil, err
	}
	var orders []string
	for _, l := range shown {
		orders = append(orders, l.Orders...)
	}
	spent, err := s.builds.Spent(ctx, workspaceID, orders)
	if err != nil {
		return nil, err
	}
	links := make([]Link, len(shown))
	for i, l := range shown {
		links[i].Shown = l
		for _, order := range l.Orders {
			links[i].Minutes += spent[order].Minutes
			links[i].Amount += spent[order].Amount
		}
	}
	return links, nil
}

// NewLink is what a link is made with.
type NewLink struct {
	BuildID string `json:"build_id"`
	// Artifact names the result with the app. It may be empty if there is only one.
	Artifact string `json:"artifact"`
	// Size is that of its phones. Empty: the usual one.
	Size demos.Size `json:"size"`
	// User is who makes it. A Mac of his own costs him nothing.
	User string `json:"user"`
	demos.OwnLimits
}

// MakeLink makes a link to the app of a finished build. Its URL is in this answer and nowhere else.
func (s *Service) MakeLink(ctx context.Context, workspaceID string, n NewLink) (*demos.Link, error) {
	b, err := s.builds.Get(ctx, workspaceID, n.BuildID)
	if err != nil {
		return nil, err
	}
	if b.Platform == builds.PlatformIOS && !s.iphones[workspaceID] {
		return nil, ErrIPhone
	}
	// Its orders count for this name in billing-svc: whoever is signed in has no key.
	maker := auth.Identity{WorkspaceID: workspaceID, UserID: n.User, KeyName: "demo-links:" + workspaceID}
	return s.demos.CreateLink(ctx, maker, n.BuildID, n.Artifact, n.Size, n.OwnLimits)
}

const insideLinks = "/internal/v1/workspaces/{workspace}/links"

// mountLinks adds the routes for them, for gateway-bff only as all the others:
//
//	GET    .../links
//	POST   .../links                       make one: the one answer that has its URL
//	DELETE .../links/{id}                  it starts no phone any more, and the one that runs ends
//	DELETE .../links/{id}/visits/{visit}   only this phone ends
func (h HTTP) mountLinks(r chi.Router) {
	r.Get("/", h.links)
	r.Post("/", h.makeLink)
	r.Delete("/{id}", h.aboutLink(func(r *http.Request, workspace, id string) error {
		return h.Service.demos.EndShown(r.Context(), workspace, id)
	}))
	r.Delete("/{id}/visits/{visit}", h.aboutLink(func(r *http.Request, workspace, id string) error {
		visit := chi.URLParam(r, "visit")
		if !builds.IsID(visit) {
			return demos.ErrNoDemo
		}
		return h.Service.demos.EndVisit(r.Context(), workspace, id, visit)
	}))
}

func (h HTTP) aboutLink(call func(r *http.Request, workspace, id string) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id := chi.URLParam(r, "id")
		if !builds.IsID(id) {
			fail(w, r, demos.ErrNoLink)
			return
		}
		if err := call(r, chi.URLParam(r, "workspace"), id); err != nil {
			fail(w, r, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

func (h HTTP) links(w http.ResponseWriter, r *http.Request) {
	links, err := h.Service.Links(r.Context(), chi.URLParam(r, "workspace"))
	if err != nil {
		fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"links": links,
		// A visit that ended earlier is in no number.
		"counted_days": int(h.Service.demos.CountsFor() / (24 * time.Hour)),
		// What a new one can say, see list.
		"sizes": demos.SizesOfLinks,
	})
}

func (h HTTP) makeLink(w http.ResponseWriter, r *http.Request) {
	var body NewLink
	if !read(w, r, &body) {
		return
	}
	l, err := h.Service.MakeLink(r.Context(), chi.URLParam(r, "workspace"), body)
	if err != nil {
		fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, l)
}
