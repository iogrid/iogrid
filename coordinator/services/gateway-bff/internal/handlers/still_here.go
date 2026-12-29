package handlers

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/iogrid/iogrid/coordinator/services/gateway-bff/internal/auth"
)

const (
	// hereFor is how long somebody who was still here is not asked about again.
	hereFor = 30 * time.Second
	// hereAtMost is how long that counts while identity-svc gives no answer. Round looks a last time ten
	// minutes after it has forgotten somebody, so nothing is written later than that look.
	hereAtMost = 5 * time.Minute
	askHere    = 3 * time.Second
	// herePeople is when old answers are let go of.
	herePeople = 10_000
)

// people remembers when identity-svc said of somebody that the account is still here.
type people struct {
	mu   sync.Mutex
	here map[uuid.UUID]time.Time
	now  func() time.Time
}

// since is how long ago that was.
func (p *people) since(user uuid.UUID) time.Duration {
	p.mu.Lock()
	defer p.mu.Unlock()
	at, ok := p.here[user]
	if !ok {
		return hereAtMost
	}
	return p.now().Sub(at)
}

func (p *people) note(user uuid.UUID) {
	p.mu.Lock()
	defer p.mu.Unlock()
	now := p.now()
	if len(p.here) >= herePeople {
		for who, at := range p.here {
			if now.Sub(at) >= hereAtMost {
				delete(p.here, who)
			}
		}
		if len(p.here) >= herePeople { // more than that in five minutes: they are asked about again
			clear(p.here)
		}
	}
	p.here[user] = now
}

// StillHere refuses whoever is signed in to an account that is deleted: a sign-in lives longer than the
// account, and what is written for its id then belongs to nobody. While identity-svc gives no answer the
// person can read, and change something if they were still here a moment ago.
func (a *API) StillHere(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		claims, _ := auth.FromContext(r.Context())
		user := claims.UserID()
		if user == uuid.Nil || a.Clients == nil || a.Clients.IdentityRaw.BaseURL == "" {
			next.ServeHTTP(w, r)
			return
		}
		gone, err := a.gone(r.Context(), user)
		switch {
		case gone:
			writeError(w, http.StatusUnauthorized, "account_deleted", "this account is deleted")
		case err != nil && r.Method != http.MethodGet && r.Method != http.MethodHead && r.Method != http.MethodOptions:
			writeFault(w, r, err)
		default:
			next.ServeHTTP(w, r)
		}
	})
}

// gone says whether the account of somebody is deleted. An error says that nobody could tell.
func (a *API) gone(ctx context.Context, user uuid.UUID) (bool, error) {
	since := a.people.since(user)
	if since < hereFor {
		return false, nil
	}
	ctx, cancel := context.WithTimeout(ctx, askHere)
	defer cancel()
	var is struct {
		Gone bool `json:"gone"`
	}
	err := tell(ctx, "identity-svc", a.Clients.IdentityRaw, http.MethodGet, "/internal/v1/users/"+user.String()+"/gone", nil, &is)
	switch {
	case errors.Is(err, errNoDoor): // a version that deletes no account in this way
		return false, nil
	case err != nil:
		if since < hereAtMost {
			return false, nil
		}
		return false, err
	case !is.Gone:
		a.people.note(user)
	}
	return is.Gone, nil
}
