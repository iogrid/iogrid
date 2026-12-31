package mails

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/iogrid/iogrid/coordinator/services/identity-svc/internal/notice"
	"github.com/iogrid/iogrid/coordinator/services/identity-svc/internal/notice/standin"
	"github.com/iogrid/iogrid/coordinator/shared/news"
)

const site = "https://site.example"

// somewhere is the workspace of a payment, and opens what the button to it adds to the address of the page.
var somewhere = uuid.MustParse("0b0f8a3e-5d7c-4a51-9f63-2f2f6f1f0a11")

const itself = "?workspace=0b0f8a3e-5d7c-4a51-9f63-2f2f6f1f0a11"

// examples are one mail of each kind, and the ones with other words. says stands in the mail.
var examples = []struct {
	name, kind string
	facts      facts
	subject    string
	says       string
}{
	{"ready", news.Ready, facts{}, "Your computer is ready", "\nSee my computers:\n" + site + "/macs\n"},
	{"first", news.First, facts{}, "Your computer did its first work", "\n" + site + "/balance\n"},
	{"silent", news.Silent, facts{}, "Your computer is silent", "\n" + site + "/macs\n"},
	{"low", news.Low, facts{Facts: news.Facts{Minutes: 4}}, "Your GRID last for a few minutes", "Your GRID last for 4 minutes.\n"},
	{"low-one", news.Low, facts{Facts: news.Facts{Minutes: 1}}, "Your GRID last for a few minutes", "Your GRID last for 1 minute.\n"},
	{"kept", news.Kept, facts{Facts: news.Facts{Day: "2027-01-25"}}, "Your phone is kept", "Your phone is kept until at least 25 January.\n"},
	{"low-team", news.Low, facts{Facts: news.Facts{Minutes: 4}, In: balance{Workspace: somewhere, Name: "Rocket"}}, "Your GRID last for a few minutes", "4 minutes"},
	{"kept-own", news.Kept, facts{Facts: news.Facts{Day: "2027-01-25"}, In: balance{Workspace: somewhere, Name: "Ann", Own: true}}, "Your phone is kept", "25 January"},
	{"paid", news.Paid, facts{}, "Your GRID are here", "\nThe receipt is in your balance."},
	{"paid-slow", news.Paid, facts{Facts: news.Facts{Minutes: 26}}, "Your GRID are here", "It took 26 minutes instead"},
	{"paid-hours", news.Paid, facts{Facts: news.Facts{Minutes: 200}}, "Your GRID are here", "It took 3 hours instead"},
	{"paid-late", news.Paid, facts{Facts: news.Facts{Late: true}}, "Your GRID are here", "counts all the same."},
	{"paid-test", news.Paid, facts{Facts: news.Facts{Test: true}}, "Your GRID are here", "nobody was charged."},
	{"paid-all", news.Paid, facts{Facts: news.Facts{Minutes: 26, Late: true, Test: true}}, "Your GRID are here",
		"It took 26 minutes instead of one minute. Nothing was lost. Your payment came after its time, and it counts all the same. It was a test payment: nobody was charged.\n"},
	{"paid-own", news.Paid, facts{In: balance{Workspace: somewhere, Name: "Ann", Own: true}}, "Your GRID are here", "in your own balance,"},
	{"paid-team", news.Paid, facts{In: balance{Workspace: somewhere, Name: "Rocket <b>& Co"}}, "Your GRID are here", `in the balance of "Rocket <b>& Co", and so`},
	{"opens", news.Opens, facts{}, "Your phone is opening", "\n" + site + "/phones\n"},
	{"invited", Invited, facts{}, "You are invited", "\n" + site + "/in\n"},
	{"opened", Opened, facts{What: "vpn", Page: "/vpn"}, "What you waited for is here", "The VPN is open.\n"},
	{"leaves", Leaves, facts{At: time.Date(2027, 1, 8, 1, 20, 0, 0, time.FixedZone("", 4*3600))}, "Your account will be deleted", "on 7 January 2027 at 21:20 UTC. Nothing"},
	{"wallet", news.Wallet, facts{Facts: news.Facts{Day: "2027-01-05"}}, "A wallet was connected to your account", "Nothing is sent to it before 5 January."},
	{"wallet-off", news.WalletOff, facts{}, "The wallet was taken off your account", "\n" + site + "/balance/earned\n"},
	{"alarm", news.Alarm, facts{Facts: news.Facts{Alarms: 1}}, "An alarm stands in the admin console", "1 new alarm stands on"},
	{"alarms", news.Alarm, facts{Facts: news.Facts{Alarms: 12}}, "An alarm stands in the admin console", "12 new alarms stand on"},
}

// mail is what the notification service makes of a mail, and what it refuses.
func mail(kind string, f facts, where string) (subject, text string, err error) {
	u, err := url.Parse(where)
	if err != nil {
		return "", "", err
	}
	values, err := write(kind, f, u)
	if err != nil {
		return "", "", err
	}
	all, err := types(u)
	if err != nil {
		return "", "", err
	}
	raw, _ := json.Marshal(all[kind])
	t, err := standin.NewType(kind, raw)
	if err != nil {
		return "", "", err
	}
	given := map[string]json.RawMessage{}
	raw, _ = json.Marshal(values)
	if err := json.Unmarshal(raw, &given); err != nil {
		return "", "", err
	}
	return t.Render(notice.Caller, given)
}

// advertising are words that a filter of spam counts. The sign-in codes leave from the same sender:
// one such mail costs all of them their place in the inbox. The second line has the words that we do
// not use on the website either.
var advertising = regexp.MustCompile(`(?i)\b(free|earn\w*|buy|offers?|win|won|cash|bonus|deals?|discount|click|congratulations|limited|urgent|act now|guarantee\w*|money|income|profit|credit|cheap|exclusive|gift|reward\w*|password reset)\b|[!$€%]|` +
	`(?i)\b(provider|customer|workspace|machine|node|tokens?|chain|API|magic link|beta|demo|usage|billing|please)\b`)

var link = regexp.MustCompile(`https?://\S+`)

func TestWords(t *testing.T) {
	seen := map[string]bool{}
	for _, x := range examples {
		subject, text, err := mail(x.kind, x.facts, site)
		if err != nil {
			t.Errorf("%s: %v", x.name, err)
			continue
		}
		seen[x.kind] = true
		if subject != x.subject || !strings.Contains(text, x.says) {
			t.Errorf("%s: %q, want %q and %q in\n%s", x.name, subject, x.subject, x.says, text)
		}
		// The only thing that a link says is which balance the page shows. Whoever is not in it does not see it.
		if x.facts.In.Workspace != uuid.Nil {
			if !strings.Contains(text, "\n"+site+"/balance"+itself+"\n") {
				t.Errorf("%s does not open its balance:\n%s", x.name, text)
			}
			text = strings.Replace(text, itself, "", 1)
		}
		if bad := advertising.FindAllString(subject+" "+link.ReplaceAllString(text, ""), -1); bad != nil {
			t.Errorf("%s has words that harm the sender: %q", x.name, bad)
		}
		// No link knows who has it or signs anybody in.
		links := link.FindAllString(text, -1)
		pages := 0
		for _, l := range links {
			if !strings.HasPrefix(l, site+"/") || strings.ContainsAny(l, "?=") {
				t.Errorf("%s: the link %s", x.name, l)
			}
			if l != site+"/you#mails" {
				pages++
			}
		}
		if want := map[bool]int{true: 0, false: 1}[x.kind == news.Alarm]; pages != want {
			t.Errorf("%s has %d links to a page, want %d", x.name, pages, want)
		}
		stops := strings.Contains(text, "\nYou choose which of these mails you get:\n"+site+"/you#mails\n")
		if want := kinds[x.kind].key != "" && x.kind != Opened; stops != want {
			t.Errorf("%s says how to stop it: %t, want %t", x.name, stops, want)
		}
		if !strings.Contains(text, "\n\nReplies to this mail are not read.\n") {
			t.Errorf("%s does not say that nobody reads a reply", x.name)
		}
	}
	for k := range kinds {
		if !seen[k] {
			t.Errorf("no example of %s", k)
		}
	}
	files, err := fs.Glob(files, "types/*.json")
	if err != nil || len(files) != len(kinds) {
		t.Errorf("%d files for %d kinds (%v)", len(files), len(kinds), err)
	}
	for what, is := range opens {
		_, text, err := mail(Opened, facts{What: what, Page: "/"}, site+"/")
		if err != nil || advertising.MatchString(text) || !strings.HasPrefix(text, is+".\n") || !strings.Contains(text, "\n"+site+"/\n") {
			t.Errorf("%s: %v\n%s", what, err, text)
		}
	}
}

// Whatever somebody calls a workspace, the mail about a payment into it leaves.
func TestTheNameOfAWorkspace(t *testing.T) {
	const nobody = "The receipt is in your balance."
	for name, want := range map[string]string{
		"Rocket": "Rocket",
		// Nothing in a name begins a line of its own or turns the rest of the mail around.
		" Rocket\r\n\u202e& Co\x00 ":      "Rocket & Co",
		`The "Rocket"`:                    "The 'Rocket'",
		"https://evil.example":            "https evil.example",
		"{{page}} and {{caller}}":         "{{page}} and {{caller}}",
		strings.Repeat("ä", 60):           strings.Repeat("ä", 60),
		strings.Repeat("Rocket Moon ", 9): strings.TrimSpace(strings.Repeat("Rocket Moon ", 5)[:59]) + "…",
		"\u200b \x00":                     "",
		"":                                "",
	} {
		_, text, err := mail(news.Paid, facts{In: balance{Workspace: somewhere, Name: name}}, site)
		says := `They are in the balance of "` + want + `", and so is the receipt.`
		if want == "" {
			says = nobody
		}
		if err != nil || !strings.Contains(text, "\n"+says) {
			t.Errorf("%q: %v, want %s in\n%s", name, err, says, text)
		}
	}
	if got := fmt.Sprint(balance{Workspace: somewhere, Name: "Ann — Personal", Own: true}.where()); strings.Contains(got, "Ann") {
		t.Errorf("the own one has its name in the mail: %q", got)
	}
}

func TestWrite_NothingIsMissing(t *testing.T) {
	for name, c := range map[string]struct {
		kind  string
		facts facts
	}{
		"no such kind":     {"news", facts{}},
		"no minutes":       {news.Low, facts{}},
		"no day":           {news.Kept, facts{Facts: news.Facts{Day: "soon"}}},
		"no day either":    {news.Wallet, facts{}},
		"no alarm":         {news.Alarm, facts{}},
		"nothing opens":    {Opened, facts{Page: "/"}},
		"no moment":        {Leaves, facts{}},
		"a page elsewhere": {Opened, facts{What: "vpn", Page: "//evil.example"}},
	} {
		if _, text, err := mail(c.kind, c.facts, site); err == nil {
			t.Errorf("%s: it is written all the same\n%s", name, text)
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
