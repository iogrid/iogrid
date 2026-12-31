package mails

import (
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/google/uuid"

	"github.com/iogrid/iogrid/coordinator/services/identity-svc/internal/notice"
	"github.com/iogrid/iogrid/coordinator/shared/news"
)

// The kinds that begin here and not in another service.
const (
	Invited = "invited"
	Opened  = "opened"
	Leaves  = "leaves" // somebody who looks after ioGrid has set an account to be deleted. store.KeepFor has the word too
)

// files are the words: one type of notice for each kind, as the notification service takes it. They go
// through the filters of spam with the sign-in codes behind them, from the same sender. So none of them
// may read like an advertisement: words_test.go has the list.
//
//go:embed types/*.json
var files embed.FS

// types reads them. A link may only go to the website.
func types(site *url.URL) (map[string]notice.Type, error) {
	all := make(map[string]notice.Type, len(kinds))
	for name := range kinds {
		raw, err := fs.ReadFile(files, "types/"+name+".json")
		if err != nil {
			return nil, err
		}
		var t notice.Type
		if err := json.Unmarshal(raw, &t); err != nil {
			return nil, fmt.Errorf("mails: the words of %s: %w", name, err)
		}
		for value, rule := range t.Values {
			if rule.Type == "link" {
				rule.Hosts = []string{site.Host}
				t.Values[value] = rule
			}
		}
		all[name] = t
	}
	return all, nil
}

// kind is what is the same for all mails of a kind, besides its words.
type kind struct {
	// news is for how long it is news. An older event is not taken, and a mail that could not leave
	// until then does not leave any more.
	news time.Duration
	// rest is how long nothing more of this kind is written about the same computer or workspace.
	rest time.Duration
	// key is the name in users.notification_prefs that stops it. Without one it cannot be stopped,
	// because it is about money or about access, or somebody has asked for this very one.
	key string
	// page of the website behind the button. The alarm has none: the admin console is not there.
	page string
	// values are what stands in the words besides the links.
	values func(facts) map[string]any
	// alarm: a person has to hear of it when this mail does not arrive.
	alarm bool
}

// facts are those that another service tells, and those of the mails that begin here.
type facts struct {
	news.Facts
	What string  `json:"what,omitempty"` // that opened
	Page string  `json:"page,omitempty"` // of the website, where it is
	In   balance `json:"-"`              // that a payment went into
	// Waits: whoever told this alarm heard news.Waits, and tells it again.
	Waits bool `json:"waits,omitempty"`

	At time.Time `json:"at,omitzero"` // when the account is deleted
}

// balance is one that whoever gets the mail can open, or none.
type balance struct {
	Workspace uuid.UUID
	Name      string // somebody has typed it
	Own       bool   // the first one of the person: the page calls it so, and shows no name
}

// longest is how much of a name stands in a mail.
const longest = 60

// where says it in a sentence.
func (b balance) where() string {
	switch {
	case b.Workspace == uuid.Nil:
		return "The receipt is in your balance."
	case b.Own:
		return "They are in your own balance, and so is the receipt."
	}
	name := strings.Join(strings.FieldsFunc(b.Name, func(r rune) bool { return unicode.IsSpace(r) || !unicode.IsPrint(r) }), " ")
	// The sentence ends the name with ", and the service takes no address of a page in a value.
	name = strings.NewReplacer(`"`, "'", "://", " ").Replace(name)
	if letters := []rune(name); len(letters) > longest {
		name = strings.TrimSpace(string(letters[:longest-1])) + "…"
	}
	if name == "" {
		return "The receipt is in your balance."
	}
	return "They are in the balance of \"" + name + "\", and so is the receipt."
}

const day = 24 * time.Hour

var kinds = map[string]kind{
	news.Ready:  {news: day, key: "computer_ready", page: "/macs"},
	news.First:  {news: day, key: "computer_ready", page: "/balance"},
	news.Silent: {news: 3 * time.Hour, rest: 7 * day, key: "computer_silent", page: "/macs"},
	news.Low: {news: 10 * time.Minute, rest: day, key: "grid_low", page: "/balance", values: func(f facts) map[string]any {
		return map[string]any{"left": count(f.Minutes, "minute")}
	}},
	// "At least" stands in it: nothing is deleted on that day by itself.
	news.Kept: {news: day, rest: 7 * day, page: "/balance", values: func(f facts) map[string]any {
		return map[string]any{"day": dayOf(f.Day)}
	}},
	news.Paid: {news: day, page: "/balance", values: func(f facts) map[string]any {
		return map[string]any{"where": f.In.where(), "how": how(f.Facts)}
	}},
	// It pauses after 15 minutes when nobody comes (build-gateway, demos.comesWithin). After that nothing opens any more.
	news.Opens:     {news: 15 * time.Minute, page: "/phones"},
	news.Wallet:    {news: 7 * day, page: "/balance/earned", alarm: true, values: func(f facts) map[string]any { return map[string]any{"day": dayOf(f.Day)} }},
	news.WalletOff: {news: 7 * day, page: "/balance/earned", alarm: true},
	// The alarms that come in the meantime stand together in the next mail.
	news.Alarm: {news: 7 * day, rest: 10 * time.Minute, values: func(f facts) map[string]any {
		if f.Alarms == 1 {
			return map[string]any{"count": "1 new alarm stands"}
		}
		return map[string]any{"count": fmt.Sprintf("%d new alarms stand", f.Alarms)}
	}},
	Invited: {news: 7 * day, page: "/in"},
	// Its news is over when the account is.
	Leaves: {page: "/you/leave", values: func(f facts) map[string]any {
		return map[string]any{"at": f.At.UTC().Format("2 January 2006 at 15:04") + " UTC"}
	}},
	Opened: {news: 3 * day, key: "opened", values: func(f facts) map[string]any { return map[string]any{"what": opens[f.What]} }},
}

// long is after how many minutes a payment gets a word about its time.
const long = 5

// how says what there is to know about a payment. The last two sentences stand on the receipt too.
func how(f news.Facts) string {
	var said []string
	if f.Minutes >= long {
		took := count(f.Minutes, "minute")
		if f.Minutes >= 120 {
			took = count(f.Minutes/60, "hour")
		}
		said = append(said, "It took "+took+" instead of one minute. Nothing was lost.")
	}
	if f.Late {
		said = append(said, "Your payment came after its time, and it counts all the same.")
	}
	if f.Test {
		said = append(said, "It was a test payment: nobody was charged.")
	}
	return strings.Join(said, " ")
}

// opens says of each thing that people can wait for that it is there.
var opens = map[string]string{
	"vpn":   "The VPN is open",
	"small": "There is work for small computers",
	"box":   "Containers are open",
	"gpu":   "Graphics power is open",
	"home":  "Internet for companies is open",
}

var errFacts = errors.New("mails: something that stands in this mail is missing")

// complete reports whether everything is there that the words need.
func (f facts) complete(k string) bool {
	switch k {
	case news.Low:
		return f.Minutes > 0
	case news.Kept, news.Wallet:
		_, err := time.Parse(time.DateOnly, f.Day)
		return err == nil
	case news.Alarm:
		return f.Alarms > 0
	case Opened:
		return opens[f.What] != "" && page.MatchString(f.Page)
	case Leaves:
		return !f.At.IsZero()
	}
	return true
}

var page = regexp.MustCompile(`^/[a-z0-9/-]*$`)

func count(n int, what string) string {
	if n == 1 {
		return "1 " + what
	}
	return fmt.Sprintf("%d %ss", n, what)
}

func dayOf(d string) string {
	t, err := time.Parse(time.DateOnly, d)
	if err != nil {
		return d
	}
	return t.Format("2 January")
}

// write returns the values that go into the words of a mail.
func write(name string, f facts, site *url.URL) (map[string]any, error) {
	k, ok := kinds[name]
	if !ok || !f.complete(name) {
		return nil, errFacts
	}
	values := map[string]any{}
	if k.values != nil {
		values = k.values(f)
	}
	to := k.page
	if name == Opened {
		to = f.Page
	}
	if to != "" {
		link := site.JoinPath(to)
		if f.In.Workspace != uuid.Nil {
			link.RawQuery = "workspace=" + f.In.Workspace.String()
		}
		values["page"] = link.String()
	}
	if k.key != "" && name != Opened { // after that one no other comes
		link := site.JoinPath("/you")
		link.Fragment = "mails"
		values["choose"] = link.String()
	}
	return values, nil
}
