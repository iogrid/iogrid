package mails

import (
	"fmt"
	"html"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/iogrid/iogrid/coordinator/shared/news"
)

const site = "https://site.example"

// somewhere is the workspace of a payment, and opens what the button to it adds to the address of the page.
var somewhere = uuid.MustParse("0b0f8a3e-5d7c-4a51-9f63-2f2f6f1f0a11")

const itself = "?workspace=0b0f8a3e-5d7c-4a51-9f63-2f2f6f1f0a11"

// examples are one mail of each kind, and the ones with other words.
var examples = []struct {
	name, kind string
	facts      facts
	subject    string
}{
	{"ready", news.Ready, facts{}, "Your computer is ready"},
	{"first", news.First, facts{}, "Your computer did its first work"},
	{"silent", news.Silent, facts{}, "Your computer is silent"},
	{"low", news.Low, facts{Facts: news.Facts{Minutes: 4}}, "Your GRID last for 4 minutes"},
	{"low-one", news.Low, facts{Facts: news.Facts{Minutes: 1}}, "Your GRID last for 1 minute"},
	{"kept", news.Kept, facts{Facts: news.Facts{Day: "2027-01-25"}}, "Your phone is kept until at least 25 January"},
	{"low-team", news.Low, facts{Facts: news.Facts{Minutes: 4}, In: balance{Workspace: somewhere, Name: "Rocket"}}, "Your GRID last for 4 minutes"},
	{"kept-own", news.Kept, facts{Facts: news.Facts{Day: "2027-01-25"}, In: balance{Workspace: somewhere, Name: "Ann", Own: true}}, "Your phone is kept until at least 25 January"},
	{"paid", news.Paid, facts{}, "Your GRID are here"},
	{"paid-slow", news.Paid, facts{Facts: news.Facts{Minutes: 26}}, "Your GRID are here"},
	{"paid-hours", news.Paid, facts{Facts: news.Facts{Minutes: 200}}, "Your GRID are here"},
	{"paid-late", news.Paid, facts{Facts: news.Facts{Late: true}}, "Your GRID are here"},
	{"paid-test", news.Paid, facts{Facts: news.Facts{Test: true}}, "Your GRID are here"},
	{"paid-own", news.Paid, facts{In: balance{Workspace: somewhere, Name: "Ann", Own: true}}, "Your GRID are here"},
	{"paid-team", news.Paid, facts{In: balance{Workspace: somewhere, Name: "Rocket <b>& Co"}}, "Your GRID are here"},
	{"opens", news.Opens, facts{}, "Your phone is opening"},
	{"invited", Invited, facts{}, "You are invited"},
	{"opened", Opened, facts{What: "vpn", Page: "/vpn"}, "The VPN is open"},
	{"leaves", Leaves, facts{At: time.Date(2027, 1, 8, 1, 20, 0, 0, time.FixedZone("", 4*3600))}, "Your account will be deleted"},
}

// advertising are words that a filter of spam counts. The sign-in codes leave from the same sender:
// one such mail costs all of them their place in the inbox. The second line has the words that we do
// not use on the website either.
var advertising = regexp.MustCompile(`(?i)\b(free|earn\w*|buy|offers?|win|won|cash|bonus|deals?|discount|click|congratulations|limited|urgent|act now|guarantee\w*|money|income|profit|credit|cheap|exclusive|gift|reward\w*|password reset)\b|[!$€%]|` +
	`(?i)\b(provider|customer|workspace|machine|node|tokens?|chain|API|magic link|beta|demo|usage|billing|please)\b`)

func TestWords(t *testing.T) {
	seen := map[string]bool{}
	for _, x := range examples {
		w, err := write(x.kind, x.facts, site)
		if err != nil {
			t.Errorf("%s: %v", x.name, err)
			continue
		}
		seen[x.kind] = true
		if w.Subject != x.subject {
			t.Errorf("%s: the subject is %q, want %q", x.name, w.Subject, x.subject)
		}
		shown := words(w.HTML)
		if plain := strings.Join(strings.Fields(w.Text), " "); strings.Replace(plain, ": "+site, " "+site, 1) != withLink(shown, w.HTML) {
			t.Errorf("%s: the two forms do not say the same:\n%s\n%s", x.name, plain, withLink(shown, w.HTML))
		}
		// The only thing that a link says is which balance the page shows. Whoever is not in it does not see it.
		if x.facts.In.Workspace != uuid.Nil {
			if !strings.Contains(w.Text, "\n"+site+"/balance"+itself+"\n") {
				t.Errorf("%s does not open its balance:\n%s", x.name, w.Text)
			}
			w.Text, w.HTML = strings.Replace(w.Text, itself, "", 1), strings.Replace(w.HTML, itself, "", 1)
		}
		if bad := advertising.FindAllString(w.Subject+" "+w.Text, -1); bad != nil {
			t.Errorf("%s has words that harm the sender: %q", x.name, bad)
		}
		if n := strings.Count(w.HTML, `class="key"`); n != 1 {
			t.Errorf("%s has %d buttons", x.name, n)
		}
		// Nothing is loaded, and no link knows who has it or signs anybody in.
		if regexp.MustCompile(`(?i)<img|<script|<link|url\(|\?|token`).MatchString(strings.NewReplacer("You did not ask?", "").Replace(w.HTML)) {
			t.Errorf("%s loads something, or a link carries something", x.name)
		}
		stops := strings.Contains(w.Text, site+"/you#mails")
		if want := kinds[x.kind].key != "" && x.kind != Opened; stops != want {
			t.Errorf("%s says how to stop it: %t, want %t", x.name, stops, want)
		}
	}
	for k := range kinds {
		if !seen[k] {
			t.Errorf("no example of %s", k)
		}
	}
	for what := range opens {
		w, err := write(Opened, facts{What: what, Page: "/"}, site+"/")
		if err != nil || advertising.MatchString(w.Text) || !strings.Contains(w.Text, "\n"+site+"/\n") {
			t.Errorf("%s: %v\n%s", what, err, w.Text)
		}
	}
}

// Whoever has bought GRID reads what there is to know about this payment, and nothing else.
func TestPaid(t *testing.T) {
	const (
		slow    = "It took %s instead of one minute. Nothing was lost."
		late    = "Your payment came after its time, and it counts all the same."
		test    = "It was a test payment: nobody was charged."
		receipt = "The receipt is in your balance."
	)
	in := func(name string, own bool) string {
		return kinds[news.Paid].words(facts{In: balance{Workspace: somewhere, Name: name, Own: own}}).Text[0]
	}
	if got, want := in("Ann — Personal", true), "They are in your own balance, and so is the receipt."; got != want {
		t.Errorf("in the own one: %q, want %q", got, want)
	}
	// Nothing in a name begins a line of its own or turns the rest of the mail around.
	if got, want := in(" Rocket\r\n\u202e& Co\x00 ", false), `They are in the balance of "Rocket & Co", and so is the receipt.`; got != want {
		t.Errorf("in that of a team: %q, want %q", got, want)
	}
	for _, x := range []struct {
		facts news.Facts
		want  []string
	}{
		{news.Facts{}, []string{receipt}},
		{news.Facts{Minutes: 4}, []string{receipt}},
		{news.Facts{Minutes: 5}, []string{fmt.Sprintf(slow, "5 minutes"), receipt}},
		{news.Facts{Minutes: 200}, []string{fmt.Sprintf(slow, "3 hours"), receipt}},
		{news.Facts{Late: true}, []string{late, receipt}},
		{news.Facts{Test: true}, []string{test, receipt}},
		{news.Facts{Minutes: 26, Late: true, Test: true}, []string{fmt.Sprintf(slow, "26 minutes"), late, test, receipt}},
	} {
		if got := kinds[news.Paid].words(facts{Facts: x.facts}).Text; !slices.Equal(got, x.want) {
			t.Errorf("%+v: it says %q, want %q", x.facts, got, x.want)
		}
	}
}

var tags = regexp.MustCompile(`(?s)<title>.*?</title>|<style>.*?</style>|<[^>]*>`)

func words(page string) string {
	return strings.Join(strings.Fields(html.UnescapeString(tags.ReplaceAllString(page, " "))), " ")
}

// withLink puts the address of the button behind its words, where the plain text has it.
func withLink(shown, page string) string {
	m := regexp.MustCompile(`class="key".*?href="([^"]*)"[^>]*>([^<]*)<`).FindStringSubmatch(page)
	if m == nil {
		return shown
	}
	return strings.Replace(shown, " "+m[2]+" ", " "+m[2]+" "+m[1]+" ", 1)
}

func TestWrite_NothingIsMissing(t *testing.T) {
	for name, c := range map[string]struct {
		kind  string
		facts facts
	}{
		"no such kind":     {"news", facts{}},
		"no minutes":       {news.Low, facts{}},
		"no day":           {news.Kept, facts{Facts: news.Facts{Day: "soon"}}},
		"nothing opens":    {Opened, facts{Page: "/"}},
		"no moment":        {Leaves, facts{}},
		"a page elsewhere": {Opened, facts{What: "vpn", Page: "//evil.example"}},
	} {
		if w, err := write(c.kind, c.facts, site); err == nil && !strings.Contains(w.Text, site) {
			t.Errorf("%s: %q", name, w.Text)
		} else if err == nil && name != "a page elsewhere" {
			t.Errorf("%s: it is written all the same", name)
		}
	}
}

func TestStopped(t *testing.T) {
	for prefs, want := range map[string]bool{
		"": false, "null": false, "{}": false, `[]`: false, `{"computer_silent":null}`: false,
		`{"computer_silent":{"email":true}}`: false, `{"computer_silent":{"in_app":false}}`: false,
		`{"computer_ready":{"email":false}}`: false, `{"computer_silent":{"email":false,"in_app":true}}`: true,
		`{"computer_silent":{"email":"no"}}`: false, `{"other":7,"computer_silent":{"email":false}}`: true,
	} {
		if got := stopped([]byte(prefs), "computer_silent"); got != want {
			t.Errorf("%s: %t, want %t", prefs, got, want)
		}
	}
	if stopped([]byte(`{"":{"email":false}}`), "") {
		t.Error("a mail without a key was stopped")
	}
}
