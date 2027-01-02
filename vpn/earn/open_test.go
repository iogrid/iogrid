package earn

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"
)

// serves is our service for one test. It says this, or nothing with the number 0.
func serves(t *testing.T, number int, says string) {
	t.Helper()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if number == 0 || r.Method+r.URL.Path != "GET/api/v1/earn/open" {
			panic(http.ErrAbortHandler)
		}
		w.WriteHeader(number)
		_, _ = io.WriteString(w, says)
	}))
	t.Cleanup(s.Close)
	was := Service
	Service = s.URL
	t.Cleanup(func() { Service = was })
}

func TestWhatIsOpenToday(t *testing.T) {
	for name, one := range map[string]struct {
		number int
		says   string
		want   []string
	}{
		"open":                {200, `{"open":["programs"]}`, []string{"programs"}},
		"open, and something": {200, `{"open":["programs"],"more":1}`, []string{"programs"}},
		"closed":              {200, `{"open":[]}`, nil},
		"no list":             {200, `{}`, nil},
		"another shape":       {200, `{"open":"programs"}`, nil},
		"a page of somebody":  {200, `<html>programs</html>`, nil},
		"an older service":    {404, `{"open":["programs"]}`, nil},
		"out of order":        {503, `{"open":["programs"]}`, nil},
		"no answer":           {0, "", nil},
	} {
		t.Run(name, func(t *testing.T) {
			serves(t, one.number, one.says)
			if got := Open(t.Context()); got == nil || !slices.Equal(got, one.want) {
				t.Errorf("%#v", got)
			}
		})
	}
	t.Run("nobody there", func(t *testing.T) {
		serves(t, 200, "")
		Service = "http://127.0.0.1:1"
		if got := Open(t.Context()); got == nil || len(got) > 0 {
			t.Errorf("%#v", got)
		}
	})
	t.Run("too late", func(t *testing.T) {
		mute := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() }))
		defer mute.Close()
		was := Service
		Service = mute.URL
		defer func() { Service = was }()
		ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
		defer cancel()
		if got := Open(ctx); got == nil || len(got) > 0 {
			t.Errorf("%#v", got)
		}
	})
}
