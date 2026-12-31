package notice_test

import (
	"errors"
	"math/big"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/iogrid/iogrid/coordinator/services/identity-svc/internal/notice"
	"github.com/iogrid/iogrid/coordinator/services/identity-svc/internal/notice/standin"
)

func hello() notice.Type {
	return notice.Type{
		DefaultLanguage: "en",
		Values: map[string]notice.Rule{
			"page": {Type: "link", Hosts: []string{"site.example"}},
			"name": {Type: "string", Pattern: "[a-z]{1,10}"},
		},
		Texts: map[string]notice.Text{"en": {Subject: "Hello from {{caller}}", Text: "Hello {{name}}.\n\nOpen the page:\n{{page}}"}},
	}
}

func client(t *testing.T, s *standin.Service) *notice.Client {
	t.Helper()
	c, err := notice.New(s.URL, s.TokenFile)
	if err != nil {
		t.Fatal(err)
	}
	c.Hurry()
	return c
}

func one() notice.Notice {
	return notice.Notice{
		Type: "hello", To: "ada@example.com", Key: notice.KeyOf(uuid.New()), Ends: time.Now().Add(time.Hour),
		Values: map[string]any{"page": "https://site.example/you?a=b", "name": "ada"},
	}
}

func registered(t *testing.T) (*standin.Service, *notice.Client) {
	t.Helper()
	s := standin.New(t)
	c := client(t, s)
	if err := errors.Join(c.Call(t.Context(), "ioGrid"), c.Register(t.Context(), "hello", hello())); err != nil {
		t.Fatal(err)
	}
	return s, c
}

func TestSend(t *testing.T) {
	s, c := registered(t)
	n := one()
	for range 2 { // the second time is a repeat, and the service says the same
		if got, err := c.Send(t.Context(), n); err != nil || got.State != notice.Sent || got.ID == "" {
			t.Fatalf("Send = %+v, %v", got, err)
		}
	}
	mails := s.Mails()
	if len(mails) != 1 || mails[0].To != "ada@example.com" || mails[0].Subject != "Hello from ioGrid" ||
		!strings.HasPrefix(mails[0].Text, "Hello ada.\n\nOpen the page:\nhttps://site.example/you?a=b\n") {
		t.Errorf("mails = %+v, want one", mails)
	}
}

// What the service says decides whether the same mail may be sent again, so each answer has its own word.
func TestSendSaysWhatBecameOfIt(t *testing.T) {
	for name, test := range map[string]struct {
		how  standin.How
		want notice.State
	}{
		"it waits":                   {standin.How{State: "queued"}, notice.Waits},
		"it has arrived":             {standin.How{State: "delivered"}, notice.Sent},
		"the mailbox says no":        {standin.How{State: "failed", Reason: "recipient-refused"}, notice.Refused},
		"the operator holds it":      {standin.How{State: "failed", Reason: "recipient-suppressed"}, notice.Refused},
		"it was too old":             {standin.How{State: "failed", Reason: "expired"}, notice.Late},
		"the mail server says no":    {standin.How{State: "failed", Reason: "channel-unavailable"}, notice.Refused},
		"a word that we do not know": {standin.How{State: "thinking"}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			s, c := registered(t)
			s.Set(test.how)
			got, err := c.Send(t.Context(), one())
			if got.State != test.want || (err != nil) != (test.want == "") || got.Reason != test.how.Reason {
				t.Errorf("Send = %+v, %v", got, err)
			}
			if errors.Is(err, notice.ErrNotThere) || errors.Is(err, notice.ErrNotAsked) {
				t.Errorf("%v says that there is no such notice", err)
			}
		})
	}
}

func TestSendFails(t *testing.T) {
	for name, test := range map[string]struct {
		how  standin.How
		n    func(*notice.Notice)
		want error // nil: nobody knows whether the service has it
	}{
		"no answer":              {how: standin.How{Status: 1}},
		"taken without a word":   {how: standin.How{Silent: true}},
		"not now":                {how: standin.How{Status: 503}},
		"no rights":              {how: standin.How{Status: 403}, want: notice.ErrNotAsked},
		"the token is not taken": {how: standin.How{Status: 401}, want: notice.ErrNotAsked},
		"too many":               {how: standin.How{Status: 429}, want: notice.ErrNotThere},
		"a value is wrong":       {n: func(n *notice.Notice) { n.Values["name"] = "Ada" }, want: notice.ErrNotThere},
		"a link to elsewhere":    {n: func(n *notice.Notice) { n.Values["page"] = "https://other.example/" }, want: notice.ErrNotThere},
		"an unknown type":        {n: func(n *notice.Notice) { n.Type = "bye" }, want: notice.ErrUnknownType},
		"no address":             {n: func(n *notice.Notice) { n.To = "ada" }, want: notice.ErrNoMailbox},
		"it has ended":           {n: func(n *notice.Notice) { n.Ends = time.Now().Add(-time.Minute) }, want: notice.ErrNotThere},
	} {
		t.Run(name, func(t *testing.T) {
			s, c := registered(t)
			s.Set(test.how)
			n := one()
			if test.n != nil {
				test.n(&n)
			}
			_, err := c.Send(t.Context(), n)
			if err == nil || strings.Contains(err.Error(), "ada") || strings.Contains(err.Error(), "other.example") {
				t.Fatalf("Send = %v, want an error without the address and the values", err)
			}
			nothing := errors.Is(err, notice.ErrNotThere) || errors.Is(err, notice.ErrNotAsked)
			if test.want == nil && nothing || test.want != nil && (!nothing || !errors.Is(err, test.want)) {
				t.Errorf("Send = %v, want %v", err, test.want)
			}
		})
	}
	t.Run("another notice of this key", func(t *testing.T) {
		_, c := registered(t)
		n := one()
		_, first := c.Send(t.Context(), n)
		n.To = "eve@example.com"
		if _, err := c.Send(t.Context(), n); first != nil || !errors.Is(err, notice.ErrOther) || errors.Is(err, notice.ErrNotThere) {
			t.Errorf("Send = %v, then %v", first, err)
		}
	})
	t.Run("nobody is there", func(t *testing.T) {
		c, err := notice.New("http://127.0.0.1:1", standin.New(t).TokenFile)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = c.Send(t.Context(), one()); !errors.Is(err, notice.ErrNotAsked) {
			t.Errorf("Send = %v, want ErrNotAsked", err)
		}
	})
}

func TestRegister(t *testing.T) {
	s, c := registered(t)
	wrong := hello()
	wrong.Values = map[string]notice.Rule{"page": wrong.Values["page"]}
	if err := c.Register(t.Context(), "hello", wrong); err == nil || !strings.Contains(err.Error(), "texts.en.text") || errors.Is(err, notice.ErrNoTypes) {
		t.Errorf("Register = %v, want the field that is wrong", err)
	}
	s.Set(standin.How{Status: 503})
	if err := c.Register(t.Context(), "hello", hello()); err == nil || errors.Is(err, notice.ErrNoTypes) {
		t.Errorf("Register = %v, want an error that passes", err)
	}
	s.Set(standin.How{Old: true})
	if err := c.Register(t.Context(), "hello", hello()); !errors.Is(err, notice.ErrNoTypes) {
		t.Errorf("Register = %v, want ErrNoTypes", err)
	}
	if err := c.Call(t.Context(), "ioGrid"); !errors.Is(err, notice.ErrNoTypes) {
		t.Errorf("Call = %v, want ErrNoTypes", err)
	}
}

// The service has a notice for a sign-in code of its own, until it is a newer one. Whoever asks for a code in that moment
// gets it, and so does everybody after them, also when the older one comes back.
func TestTheServiceEndsItsOwnCode(t *testing.T) {
	office := standin.New(t)
	c, err := notice.New(office.URL, office.TokenFile)
	if err != nil {
		t.Fatal(err)
	}
	var calls int
	step := func(what string, how standin.How, kind string, want ...string) {
		t.Helper()
		office.Set(how)
		if err := c.SendCode(t.Context(), "ann@example.org", "012345", 10*time.Minute); err != nil {
			t.Fatalf("%s: %v", what, err)
		}
		all := office.Mails()
		if m := all[len(all)-1]; m.Type != kind || !strings.Contains(m.Text, "Your sign-in code: 012345") || !strings.Contains(m.Text, "10 minutes") {
			t.Errorf("%s: %+v, want a mail of the type %s", what, m, kind)
		}
		if got := office.Calls()[calls:]; !slices.Equal(got, want) {
			t.Errorf("%s: %q, want %q", what, got, want)
		}
		calls = len(office.Calls())
	}
	old, now := standin.How{Old: true}, standin.How{}
	step("an older service", old, "sign-in-code", "POST notices")
	step("a newer one", now, "code", "POST notices", "PUT caller", "PUT notice-types/code", "POST notices")
	step("it is known now", now, "code", "POST notices")
	office.ForgetTypes()
	step("it has lost our type", now, "code", "POST notices", "PUT caller", "PUT notice-types/code", "POST notices")
	step("the older one is back", old, "sign-in-code", "POST notices", "PUT caller", "POST notices")
	step("and known", old, "sign-in-code", "POST notices")
	if n := len(office.Mails()); n != 6 {
		t.Errorf("%d mails, want 6", n)
	}
	if m := office.Mails()[1]; m.Caller != "ioGrid" || m.Subject != "Your sign-in code for ioGrid" {
		t.Errorf("the mail is %+v", m)
	}
}

// The first person who asks for a code at a newer service waits while our type is registered there. One call that
// fails does not cost her the code. One that is refused does, and the next question tries again.
func TestTheFirstCodeWhenRegisteringFails(t *testing.T) {
	const post, name, kind = "POST notices", "PUT caller", "PUT notice-types/code"
	for what, test := range map[string]struct {
		puts  []int
		mails int
		calls []string
	}{
		"the name fails once":    {[]int{503}, 1, []string{post, name, name, kind, post}},
		"the type fails once":    {[]int{0, 503}, 1, []string{post, name, kind, kind, post}},
		"it fails twice":         {[]int{0, 503, 503}, 0, []string{post, name, kind, kind}},
		"the type is refused":    {[]int{0, 422}, 0, []string{post, name, kind}},
		"ours may not call":      {[]int{403}, 0, []string{post, name}},
		"nothing goes wrong":     {nil, 1, []string{post, name, kind, post}},
		"both fail once, in all": {[]int{503, 0, 503}, 1, []string{post, name, name, kind, kind, post}},
	} {
		t.Run(what, func(t *testing.T) {
			office := standin.New(t)
			c := client(t, office)
			office.Set(standin.How{Puts: test.puts})
			err := c.SendCode(t.Context(), "ann@example.org", "012345", 10*time.Minute)
			if (err == nil) != (test.mails == 1) || len(office.Mails()) != test.mails {
				t.Errorf("SendCode = %v, %d mails, want %d", err, len(office.Mails()), test.mails)
			}
			if got := office.Calls(); !slices.Equal(got, test.calls) {
				t.Errorf("%q, want %q", got, test.calls)
			}
			if err := c.SendCode(t.Context(), "ann@example.org", "543210", 10*time.Minute); err != nil || len(office.Mails()) != test.mails+1 {
				t.Errorf("the next question: %v, %d mails", err, len(office.Mails()))
			}
		})
	}
}

func TestKeyOf(t *testing.T) {
	const letters = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"
	for _, id := range []uuid.UUID{{}, uuid.Max, uuid.New(), uuid.New()} {
		key := notice.KeyOf(id)
		n := new(big.Int)
		for _, c := range key {
			n.Add(n.Lsh(n, 5), big.NewInt(int64(strings.IndexRune(letters, c))))
		}
		if len(key) != 26 || key[0] > '7' || n.Cmp(new(big.Int).SetBytes(id[:])) != 0 {
			t.Errorf("KeyOf(%s) = %s", id, key)
		}
	}
}
