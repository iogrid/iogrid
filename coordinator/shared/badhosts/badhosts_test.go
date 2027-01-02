package badhosts

import (
	"encoding/json"
	"net/http/httptest"
	"slices"
	"testing"
)

func TestTheHashNamesWhatIsInTheList(t *testing.T) {
	one := New([]string{"b.example", "a.example", "b.example"}, []string{"c.example"})
	if !slices.Equal(one.Hosts, []string{"a.example", "b.example"}) || one.Hash == "" {
		t.Fatalf("got %+v", one)
	}
	if same := New([]string{"a.example", "b.example"}, []string{"c.example"}); same.Hash != one.Hash {
		t.Error("the same hosts in another order have another hash")
	}
	for name, other := range map[string]List{
		"one more":                 New([]string{"a.example", "b.example", "d.example"}, []string{"c.example"}),
		"with everything below it": New([]string{"a.example"}, []string{"b.example", "c.example"}),
		"nothing":                  New(nil, nil),
	} {
		if other.Hash == one.Hash {
			t.Errorf("%s: the same hash", name)
		}
	}
}

func TestWhoHasTheListHearsItsAgeAlone(t *testing.T) {
	l := New([]string{"a.example"}, []string{"c.example"})
	l.AgeSecs = 7
	for query, whole := range map[string]bool{"": true, "?have=": true, "?have=another": true, "?have=" + l.Hash: false} {
		w := httptest.NewRecorder()
		l.Write(w, httptest.NewRequest("GET", "/"+query, nil))
		var got List
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		if got.Hash != l.Hash || got.AgeSecs != 7 || (len(got.Hosts) == 1 && len(got.Domains) == 1) != whole {
			t.Errorf("%q: got %+v", query, got)
		}
	}
}
