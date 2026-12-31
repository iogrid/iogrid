package providerauth

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync/atomic"
	"testing"
	"time"
)

func TestLimit(t *testing.T) {
	builds, both, vpn, nothing := Limit{KindIOSBuild}, Limit{KindIOSBuild, KindBandwidth}, Limit{KindBandwidth}, Limit{}
	for name, c := range map[string]struct {
		limit Limit
		want  []string
	}{
		"no limit":                       {nil, AllKinds},
		"one":                            {builds, []string{KindIOSBuild}},
		"nothing":                        {nothing, nil},
		"no limit after one":             {builds.And(nil), []string{KindIOSBuild}},
		"one after no limit":             {Limit(nil).And(builds), []string{KindIOSBuild}},
		"a wider one after a narrow one": {builds.And(both), []string{KindIOSBuild}},
		"a narrow one after a wider one": {both.And(builds), []string{KindIOSBuild}},
		"two with nothing in common":     {builds.And(vpn), nil},
		"no limit after nothing":         {nothing.And(nil), nil},
		"nothing after no limit":         {Limit(nil).And(nothing), nil},
	} {
		got := slices.DeleteFunc(slices.Clone(AllKinds), func(kind string) bool { return !c.limit.Allows(kind) })
		if !slices.Equal(got, c.want) {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
}

// The limit comes with the key, also in an outage, and a service for another kind of work does not
// know the provider.
func TestRemote_Limit(t *testing.T) {
	_, der := newKey(t)
	var limit atomic.Value
	var down atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if down.Load() {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		_ = json.NewEncoder(w).Encode(PublicKey{PublicKey: der, OnlyKinds: limit.Load().(Limit)})
	}))
	defer srv.Close()
	ctx := context.Background()

	for name, c := range map[string]struct {
		limit            Limit
		builds, programs bool
	}{
		"no limit": {nil, true, true},
		"one":      {Limit{KindIOSBuild}, true, false},
		"nothing":  {Limit{}, false, false},
	} {
		limit.Store(c.limit)
		clock := time.Now()
		r := NewRemote(srv.URL, "s3cret")
		r.now = func() time.Time { return clock }
		for _, state := range []string{"asked", "remembered", "in an outage"} {
			down.Store(state == "in an outage")
			if state == "in an outage" {
				clock = clock.Add(keyTTL)
			}
			key, err := r.Key(ctx, provA)
			if err != nil || string(key) != string(der) {
				t.Errorf("%s, %s: the key: %v", name, state, err)
			}
			got, err := r.Limit(ctx, provA)
			if err != nil || got.Allows(KindIOSBuild) != c.builds || got.Allows(KindProgram) != c.programs {
				t.Errorf("%s, %s: %q, %v", name, state, got, err)
			}
		}
		down.Store(false)
		for kind, allowed := range map[string]bool{KindIOSBuild: c.builds, KindProgram: c.programs} {
			key, err := RemoteKeys(srv.URL, "s3cret", kind)(ctx, provA)
			if allowed && (err != nil || string(key) != string(der)) || !allowed && (!errors.Is(err, ErrInvalid) || key != nil) {
				t.Errorf("%s, a service for %s: key %v, %v", name, kind, key != nil, err)
			}
		}
		down.Store(true)
		if got, err := NewRemote(srv.URL, "s3cret").Limit(ctx, provA); err == nil {
			t.Errorf("%s, never heard: %q without an error", name, got)
		}
		down.Store(false)
	}
}
