package mails

import (
	"bytes"
	"errors"
	"fmt"
	"html/template"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/google/uuid"

	"github.com/iogrid/iogrid/coordinator/shared/news"
)

// The kinds that begin here and not in another service.
const (
	Invited = "invited"
	Opened  = "opened"
	Leaves  = "leaves" // somebody who looks after ioGrid has set an account to be deleted. store.KeepFor has the word too
)

// kind is what is the same for all mails of a kind.
type kind struct {
	// news is for how long it is news. An older event is not taken, and a mail that could not leave
	// until then does not leave any more.
	news time.Duration
	// rest is how long nothing more of this kind is written about the same computer or workspace.
	rest time.Duration
	// key is the name in users.notification_prefs that stops it. Without one it cannot be stopped,
	// because it is about money or about access, or somebody has asked for this very one.
	key   string
	words func(facts) letter
}

// facts are those that another service tells, and those of the mails that begin here.
type facts struct {
	news.Facts
	What string  `json:"what,omitempty"` // that opened
	Page string  `json:"page,omitempty"` // of the website, where it is
	In   balance `json:"-"`              // that a payment went into

	At time.Time `json:"at,omitzero"` // when the account is deleted
}

// balance is one that whoever gets the mail can open, or none.
type balance struct {
	Workspace uuid.UUID
	Name      string // somebody has typed it
	Own       bool   // the first one of the person: the page calls it so, and shows no name
}

// where says it in a sentence.
func (b balance) where() string {
	switch {
	case b.Workspace == uuid.Nil:
		return "The receipt is in your balance."
	case b.Own:
		return "They are in your own balance, and so is the receipt."
	}
	name := strings.Join(strings.FieldsFunc(b.Name, func(r rune) bool { return unicode.IsSpace(r) || !unicode.IsGraphic(r) }), " ")
	return "They are in the balance of \"" + name + "\", and so is the receipt."
}

// button opens it. "My" would be wrong for the one of a team.
func (b balance) button() string {
	if b.Workspace == uuid.Nil || b.Own {
		return "Open my balance"
	}
	return "Open this balance"
}

// letter is one mail: one thing to know, and at most one button.
type letter struct {
	Subject string
	Head    string
	Text    []string
	Button  string
	Page    string
	In      uuid.UUID // the workspace that the page shows, where somebody can have several
	Note    string
}

// kinds have the words. They go through the filters of spam with the sign-in codes behind them, from
// the same sender. So none of them may read like an advertisement: words_test.go has the list.
var kinds = map[string]kind{
	news.Ready: {news: 24 * time.Hour, key: "computer_ready", words: func(facts) letter {
		return letter{
			Subject: "Your computer is ready", Head: "Your computer is ready.",
			Text:   []string{"We looked at it, and everything works. From now on it takes work by itself. One press pauses it, from any device."},
			Button: "See my computers", Page: "/macs",
		}
	}},
	news.First: {news: 24 * time.Hour, key: "computer_ready", words: func(facts) letter {
		return letter{
			Subject: "Your computer did its first work", Head: "Your computer did its first work.",
			Text:   []string{"What it brought you is in your balance."},
			Button: "Open my balance", Page: "/balance",
		}
	}},
	news.Silent: {news: 3 * time.Hour, rest: 7 * 24 * time.Hour, key: "computer_silent", words: func(facts) letter {
		return letter{
			Subject: "Your computer is silent", Head: "Your computer is silent.",
			Text: []string{
				"There was no sign of it for an hour. It sleeps, is switched off, or has no internet.",
				"What it brought you is safe. When it is back, it goes on by itself. If you have more than one, the page says which one it is.",
			},
			Button: "See my computers", Page: "/macs", Note: "We write once, not every hour.",
		}
	}},
	news.Low: {news: 10 * time.Minute, rest: 24 * time.Hour, key: "grid_low", words: func(f facts) letter {
		left := count(f.Minutes, "minute")
		return letter{
			Subject: "Your GRID last for " + left, Head: "Your GRID last for " + left + ".",
			Text:   []string{"A phone is open. When your GRID are used up it pauses, and everything on it is kept."},
			Button: f.In.button(), Page: "/balance", In: f.In.Workspace, Note: "We write this at most once a day.",
		}
	}},
	// "At least": nothing is deleted on that day by itself.
	news.Kept: {news: 24 * time.Hour, rest: 7 * 24 * time.Hour, words: func(f facts) letter {
		title := "Your phone is kept until at least " + day(f.Day)
		return letter{
			Subject: title, Head: title + ".",
			Text:   []string{"Your GRID are used up, so nothing is taken for what the phone keeps. With new GRID it goes on where it was."},
			Button: f.In.button(), Page: "/balance", In: f.In.Workspace,
		}
	}},
	news.Paid: {news: 24 * time.Hour, words: func(f facts) letter {
		l := letter{Subject: "Your GRID are here", Head: "Your GRID are here.", Button: f.In.button(), Page: "/balance", In: f.In.Workspace}
		if f.Minutes >= long {
			took := count(f.Minutes, "minute")
			if f.Minutes >= 120 {
				took = count(f.Minutes/60, "hour")
			}
			l.Text = append(l.Text, "It took "+took+" instead of one minute. Nothing was lost.")
		}
		// These two sentences stand on the receipt too.
		if f.Late {
			l.Text = append(l.Text, "Your payment came after its time, and it counts all the same.")
		}
		if f.Test {
			l.Text = append(l.Text, "It was a test payment: nobody was charged.")
		}
		l.Text = append(l.Text, f.In.where())
		return l
	}},
	// It pauses after 15 minutes when nobody comes (build-gateway, demos.comesWithin). After that nothing opens any more.
	news.Opens: {news: 15 * time.Minute, words: func(facts) letter {
		return letter{
			Subject: "Your phone is opening", Head: "Your phone is opening.",
			Text: []string{
				"A computer that can run it is here. If you do not come within 15 minutes it closes, and only these minutes cost GRID.",
				"You asked us to tell you. This was the one mail about it.",
			},
			Button: "Open my phones", Page: "/phones",
		}
	}},
	Invited: {news: 7 * 24 * time.Hour, words: func(facts) letter {
		return letter{
			Subject: "You are invited", Head: "You are invited.",
			Text:   []string{"Sign in to ioGrid with this address. We send you a code, there is no password."},
			Button: "Come in", Page: "/in", Note: "You did not ask? Then do nothing.",
		}
	}},
	// Its news is over when the account is.
	Leaves: {words: func(f facts) letter {
		return letter{
			Subject: "Your account will be deleted", Head: "Your account will be deleted.",
			Text: []string{
				"We were asked to erase what we have about you, and will do it on " + f.At.UTC().Format("2 January 2006 at 15:04") + " UTC. Nothing changes before.",
				"If you did not ask for it, or want to stay, sign in before that moment and keep your account. After it nobody can bring it back.",
			},
			Button: "Keep my account", Page: "/you/leave", Note: "When that page names no day any more, your account stays.",
		}
	}},
	Opened: {news: 3 * 24 * time.Hour, key: "opened", words: func(f facts) letter {
		is := opens[f.What]
		return letter{
			Subject: is, Head: is + ".",
			Text:   []string{"You asked us to tell you. This was the one mail about it."},
			Button: "Have a look", Page: f.Page, Note: "You did not ask? Then do nothing.",
		}
	}},
}

// long is after how many minutes a payment gets a word about its time.
const long = 5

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
	case news.Kept:
		_, err := time.Parse(time.DateOnly, f.Day)
		return err == nil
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

func day(d string) string {
	t, err := time.Parse(time.DateOnly, d)
	if err != nil {
		return d
	}
	return t.Format("2 January")
}

// written is a mail as it leaves.
type written struct{ Subject, Text, HTML string }

// write puts the words of a mail into both of its forms. They say the same.
func write(name string, f facts, site string) (written, error) {
	k, ok := kinds[name]
	if !ok || !f.complete(name) {
		return written{}, errFacts
	}
	l := k.words(f)
	link, err := url.JoinPath(site, l.Page)
	if err != nil {
		return written{}, err
	}
	if l.In != uuid.Nil {
		link += "?workspace=" + l.In.String()
	}
	in := struct {
		letter
		Link, Stop string
	}{letter: l, Link: link}
	if k.key != "" && name != Opened { // after that one no other comes
		in.Stop = strings.TrimRight(site, "/") + "/you#mails"
	}
	var text strings.Builder
	fmt.Fprintf(&text, "%s\n\n%s\n\n%s:\n%s\n\n", l.Head, strings.Join(l.Text, "\n\n"), l.Button, link)
	if l.Note != "" {
		fmt.Fprintf(&text, "%s\n\n", l.Note)
	}
	if in.Stop != "" {
		fmt.Fprintf(&text, "%s\n%s\n\n", stops, in.Stop)
	}
	fmt.Fprintf(&text, "%s\n", replies)
	var html bytes.Buffer
	if err := form.Execute(&html, in); err != nil {
		return written{}, err
	}
	return written{Subject: l.Subject, Text: text.String(), HTML: html.String()}, nil
}

const (
	stops   = "You choose which of these mails you get:"
	replies = "Replies to this mail are not read."
)

// form is the form of the mail with the sign-in code, and the same at night. A mail program that
// knows nothing of the night takes the colours that stand in the tags.
var form = template.Must(template.New("mail").Parse(`<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<meta name="color-scheme" content="light dark">
<meta name="supported-color-schemes" content="light dark">
<title>{{.Subject}}</title>
<style>
:root { color-scheme: light dark; }
@media (prefers-color-scheme: dark) {
  .page { background: #15191d !important; color: #e6e9ec !important; }
  .card { background: #1e2429 !important; border-color: #38424b !important; }
  .soft, .soft a { color: #a9b4be !important; }
  .key { background: #e6e9ec !important; }
  .key a { color: #15191d !important; }
}
</style>
</head>
<body class="page" style="margin:0;padding:0;background:#f4f5f7;color:#1f2933;font-family:-apple-system,'Segoe UI',Roboto,Helvetica,Arial,sans-serif">
<table role="presentation" class="page" width="100%" cellpadding="0" cellspacing="0" style="background:#f4f5f7;color:#1f2933">
<tr><td align="center" style="padding:32px 16px">
<table role="presentation" class="card" width="480" cellpadding="0" cellspacing="0" style="width:100%;max-width:480px;background:#ffffff;border:1px solid #d9dee4;border-radius:8px">
<tr><td style="padding:32px;text-align:left;overflow-wrap:anywhere">
<h1 style="margin:0 0 16px;font-size:18px;line-height:26px;font-weight:600">{{.Head}}</h1>
{{- range .Text}}
<p style="margin:0 0 16px;font-size:15px;line-height:22px">{{.}}</p>
{{- end}}
<table role="presentation" cellpadding="0" cellspacing="0" style="margin:8px 0 24px"><tr><td class="key" style="background:#1f2933;border-radius:6px"><a href="{{.Link}}" style="display:inline-block;padding:12px 16px;font-size:15px;line-height:22px;color:#ffffff;text-decoration:none">{{.Button}}</a></td></tr></table>
{{- with .Note}}
<p class="soft" style="margin:0 0 8px;font-size:13px;line-height:20px;color:#52606d">{{.}}</p>
{{- end}}
{{- with .Stop}}
<p class="soft" style="margin:0 0 8px;font-size:13px;line-height:20px;color:#52606d">` + stops + `<br><a href="{{.}}" style="color:#52606d">{{.}}</a></p>
{{- end}}
<p class="soft" style="margin:0;font-size:13px;line-height:20px;color:#52606d">` + replies + `</p>
</td></tr>
</table>
</td></tr>
</table>
</body>
</html>
`))
