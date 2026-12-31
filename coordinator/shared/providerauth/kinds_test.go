package providerauth

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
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
	mac, der := newKey(t)
	credential, err := Token(provA, mac)
	if err != nil {
		t.Fatal(err)
	}
	stranger, _ := newKey(t)
	forged, err := Token(provA, stranger)
	if err != nil {
		t.Fatal(err)
	}
	var limit atomic.Value
	var down atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if down.Load() {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		_ = json.NewEncoder(w).Encode(PublicKey{Limits: true, PublicKey: der, OnlyKinds: limit.Load().(Limit)})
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
		r := NewRemote(srv.URL, "s3cret", EveryKind)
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
			// It hears that it is known and may not, and nothing that sends it to pair again. Whoever has not its
			// key hears nothing of the limit.
			for who, c := range map[string]struct {
				token string
				want  int
			}{"the provider": {credential, http.StatusForbidden}, "a stranger": {forged, http.StatusUnauthorized}} {
				w, r := httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil)
				r.Header.Set("Authorization", "Bearer "+c.token)
				_, in := Authenticate(w, r, RemoteKeys(srv.URL, "s3cret", kind))
				if in != (allowed && who == "the provider") {
					t.Errorf("%s, %s at a service for %s: in %v", name, who, kind, in)
				}
				if !allowed && (w.Code != c.want || strings.Contains(w.Body.String(), "kind_not_allowed") != (who == "the provider") ||
					who == "the provider" && strings.Contains(w.Body.String(), "pair this host")) {
					t.Errorf("%s, %s at a service for %s: %d %s", name, who, kind, w.Code, w.Body)
				}
			}
		}
		down.Store(true)
		if got, err := NewRemote(srv.URL, "s3cret", EveryKind).Limit(ctx, provA); err == nil {
			t.Errorf("%s, never heard: %q without an error", name, got)
		}
		down.Store(false)
	}
}

// A providers-svc from before there were limits says nothing of them. That is no answer, and not the
// answer that there is no limit.
func TestRemote_AServerThatKnowsNoLimits(t *testing.T) {
	key, der := newKey(t)
	var before atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case before.Load():
			_ = json.NewEncoder(w).Encode(map[string]any{"public_key": der})
		case r.Header.Get(KnowsLimits) == "":
			w.WriteHeader(http.StatusNotFound)
		default:
			_ = json.NewEncoder(w).Encode(PublicKey{Limits: true, PublicKey: der, OnlyKinds: Limit{KindIOSBuild}})
		}
	}))
	defer srv.Close()
	tok, err := Token(provA, key)
	if err != nil {
		t.Fatal(err)
	}

	before.Store(true)
	for _, kind := range []string{KindBandwidth, KindProgram, EveryKind} {
		w, r := httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil)
		r.Header.Set("Authorization", "Bearer "+tok)
		if _, ok := Authenticate(w, r, RemoteKeys(srv.URL, "s3cret", kind)); ok || w.Code != http.StatusServiceUnavailable {
			t.Errorf("a service for %q: let in %v, %d; want 503", kind, ok, w.Code)
		}
	}

	// It is put back while the others run: the last answer counts, and only for its time.
	before.Store(false)
	clock := time.Now()
	r := NewRemote(srv.URL, "s3cret", EveryKind)
	r.now = func() time.Time { return clock }
	for _, c := range []struct {
		when  string
		later time.Duration
		known bool
	}{{"a new one", 0, true}, {"one from before", keyTTL, true}, {"after a quarter of an hour", keyMaxAge, false}} {
		clock = clock.Add(c.later)
		limit, err := r.Limit(t.Context(), provA)
		if c.known && (err != nil || !slices.Equal(limit, Limit{KindIOSBuild})) || !c.known && (err == nil || errors.Is(err, ErrInvalid)) {
			t.Errorf("%s: %q, %v", c.when, limit, err)
		}
		before.Store(true)
	}
}

// A limited provider was set up again, and the cache still has its key from before. Its new program must not hear that
// it should pair again, and the one from before hears nothing of the limit.
func TestRemote_LimitWithANewKey(t *testing.T) {
	oldKey, oldDER := newKey(t)
	newOne, newDER := newKey(t)
	old, _ := Token(provA, oldKey)
	fresh, _ := Token(provA, newOne)
	for name, from := range map[string]Limit{"limited before": {KindIOSBuild}, "limited since": nil} {
		says := PublicKey{Limits: true, PublicKey: oldDER, OnlyKinds: from}
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _ = json.NewEncoder(w).Encode(says) }))
		clock := time.Now()
		programs := NewRemote(srv.URL, "s3cret", KindProgram)
		programs.now = func() time.Time { return clock }
		var limited *KindError
		if _, err := Verify(t.Context(), old, programs.Key); (err != nil) != (from != nil) || err != nil && !errors.As(err, &limited) {
			t.Errorf("%s, its first program: %v", name, err)
		}
		says = PublicKey{Limits: true, PublicKey: newDER, OnlyKinds: Limit{KindIOSBuild}}
		clock = clock.Add(keyPause)
		if _, err := Verify(t.Context(), fresh, programs.Key); !errors.As(err, &limited) {
			t.Errorf("%s, its new program: %v", name, err)
		}
		if _, err := Verify(t.Context(), old, programs.Key); !errors.Is(err, ErrInvalid) || errors.As(err, &limited) {
			t.Errorf("%s, the program from before: %v", name, err)
		}
		srv.Close()
	}
}

// A limit and a stop by hand are two things, and a provider can have both. A service for one kind of work gives
// nothing new for either of them, and a limit that leaves its kind out closes its door as well. A service for several
// kinds sees each of the two by itself.
func TestRemote_HeldAndLimited(t *testing.T) {
	_, der := newKey(t)
	var says PublicKey
	down := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if down {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		_ = json.NewEncoder(w).Encode(says)
	}))
	defer srv.Close()
	ctx := context.Background()

	for name, c := range map[string]struct {
		held        bool
		limit       Limit
		in, stopped bool // at the service for programs: it is let in, and it gets nothing new
	}{
		"neither":                       {false, nil, true, false},
		"held":                          {true, nil, true, true},
		"limited to programs":           {false, Limit{KindProgram}, true, false},
		"held, and limited to programs": {true, Limit{KindProgram}, true, true},
		"limited to builds":             {false, Limit{KindIOSBuild}, false, true},
		"held, and limited to builds":   {true, Limit{KindIOSBuild}, false, true},
		"limited to nothing":            {false, Limit{}, false, true},
	} {
		says, down = PublicKey{Limits: true, PublicKey: der, Held: c.held, OnlyKinds: c.limit}, false
		clock := time.Now()
		programs, several := NewRemote(srv.URL, "s3cret", KindProgram), NewRemote(srv.URL, "s3cret", EveryKind)
		programs.now = func() time.Time { return clock }
		several.now = programs.now
		for _, state := range []string{"asked", "remembered", "in an outage"} {
			if state == "in an outage" {
				down, clock = true, clock.Add(keyTTL)
			}
			key, err := programs.Key(ctx, provA)
			if c.in && (err != nil || string(key) != string(der)) || !c.in && (!errors.Is(err, ErrInvalid) || key != nil) {
				t.Errorf("%s, %s: for programs: key %v, %v", name, state, key != nil, err)
			}
			if last, now := programs.Held(provA), programs.HeldNow(ctx, provA); last != c.stopped || now != c.stopped {
				t.Errorf("%s, %s: for programs: held %v, and now %v; want %v", name, state, last, now, c.stopped)
			}
			if key, err := several.Key(ctx, provA); err != nil || string(key) != string(der) {
				t.Errorf("%s, %s: for several: %v", name, state, err)
			}
			limit, err := several.Limit(ctx, provA)
			if err != nil || !slices.Equal(limit, c.limit) || (limit == nil) != (c.limit == nil) {
				t.Errorf("%s, %s: for several: the limit %q, %v", name, state, limit, err)
			}
			if last, now := several.Held(provA), several.HeldNow(ctx, provA); last != c.held || now != c.held {
				t.Errorf("%s, %s: for several: held %v, and now %v; want %v", name, state, last, now, c.held)
			}
		}
	}

	// It was let in, and gets its limit a moment later: whoever asks now gives it nothing more.
	says, down = PublicKey{Limits: true, PublicKey: der}, false
	r := NewRemote(srv.URL, "s3cret", KindProgram)
	if _, err := r.Key(ctx, provA); err != nil || r.HeldNow(ctx, provA) {
		t.Fatalf("before the limit: %v", err)
	}
	says.OnlyKinds = Limit{KindIOSBuild}
	if !r.HeldNow(ctx, provA) || !r.Held(provA) {
		t.Error("with a limit since then it gets something new")
	}
	if _, err := r.Key(ctx, provA); !errors.Is(err, ErrInvalid) {
		t.Errorf("with a limit since then: %v", err)
	}
}
