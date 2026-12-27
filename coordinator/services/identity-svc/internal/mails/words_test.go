package mails

import (
	"html"
	"regexp"
	"strings"
	"testing"

	"github.com/iogrid/iogrid/coordinator/shared/news"
)

const site = "https://site.example"

// examples are one mail of each kind, and the ones with other words.
var examples = []struct {
	name, kind string
	facts      facts
	subject    string
}{
	{"ready", news.Ready, facts{Facts: news.Facts{Name: "Mac mini"}}, "Mac mini is ready"},
	{"first", news.First, facts{Facts: news.Facts{GRID: "4.25"}}, "Your computer did its first work"},
	{"silent", news.Silent, facts{Facts: news.Facts{Name: "PC in the attic"}}, "PC in the attic is silent"},
	{"low", news.Low, facts{Facts: news.Facts{Name: "My Android", Minutes: 4}}, "Your GRID last for 4 minutes"},
	{"low-many", news.Low, facts{Facts: news.Facts{Name: "My Android", More: 2, Minutes: 1}}, "Your GRID last for 1 minute"},
	{"kept", news.Kept, facts{Facts: news.Facts{Name: "My Android", Day: "2027-01-25"}}, "My Android is kept until at least 25 January"},
	{"kept-many", news.Kept, facts{Facts: news.Facts{Name: "My Android", More: 2, Day: "2027-01-25"}}, "My Android and 2 more are kept until at least 25 January"},
	{"paid", news.Paid, facts{Facts: news.Facts{GRID: "100", Minutes: 26}}, "Your 100 GRID are here"},
	{"paid-hours", news.Paid, facts{Facts: news.Facts{GRID: "100", Minutes: 200}}, "Your 100 GRID are here"},
	{"invited", Invited, facts{}, "You are invited"},
	{"opened", Opened, facts{What: "vpn", Page: "/vpn"}, "The VPN is open"},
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
		if plain := strings.Join(strings.Fields(w.Text), " "); strings.Replace(plain, ":", "", 1) != withLink(shown, w.HTML) {
			t.Errorf("%s: the two forms do not say the same:\n%s\n%s", x.name, plain, withLink(shown, w.HTML))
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

// A name is what somebody has typed, in the subject of a mail.
func TestCalled(t *testing.T) {
	for in, want := range map[string]string{
		"Mac mini":                       "Mac mini",
		"  Büro\tPC \n":                  "Büro PC",
		"mini\r\nBcc: eve@example.org":   "Your computer",
		"mini\r\nBcc: eve":               "mini Bcc: eve",
		"":                               "Your computer",
		"\u202e\u200b":                   "Your computer",
		"https://evil.example/in":        "Your computer",
		"evil.example":                   "Your computer",
		"www.evil":                       "Your computer",
		"MacBook Pro 14.2":               "MacBook Pro 14.2",
		strings.Repeat("a", 61):          strings.Repeat("a", 60) + "…",
		"<b>fat</b>":                     "Your computer",
		"<i> & \"you\"":                  "<i> & \"you\"",
		"DESKTOP-4F2K9 (upstairs, left)": "DESKTOP-4F2K9 (upstairs, left)",
		"ann@example.org":                "Your computer",
		"\xff\xfe":                       "Your computer",
	} {
		if got := called(in, "Your computer"); got != want {
			t.Errorf("%q is called %q, want %q", in, got, want)
		}
	}
	w, err := write(news.Silent, facts{Facts: news.Facts{Name: `<i> & "you"`}}, site)
	if err != nil || strings.Contains(w.HTML, "<i>") || !strings.Contains(w.HTML, "&lt;i&gt; &amp;") {
		t.Errorf("a name is a tag: %v\n%s", err, w.HTML)
	}
}

func TestWrite_NothingIsMissing(t *testing.T) {
	for name, c := range map[string]struct {
		kind  string
		facts facts
	}{
		"no such kind":         {"news", facts{}},
		"no amount":            {news.First, facts{}},
		"an amount with words": {news.Paid, facts{Facts: news.Facts{GRID: "100 of the best", Minutes: 9}}},
		"no minutes":           {news.Low, facts{}},
		"no day":               {news.Kept, facts{Facts: news.Facts{Day: "soon"}}},
		"nothing opens":        {Opened, facts{Page: "/"}},
		"a page elsewhere":     {Opened, facts{What: "vpn", Page: "//evil.example"}},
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
