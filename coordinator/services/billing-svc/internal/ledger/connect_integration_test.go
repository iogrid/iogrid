//go:build integration

package ledger

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/store"
	"github.com/iogrid/iogrid/coordinator/shared/db"
	"github.com/iogrid/iogrid/coordinator/shared/payoutwallet"
)

func connecting(t *testing.T) *Ledger {
	limits := wide
	limits.WalletWait, limits.PingConnect = 24*time.Hour, "cash://connect"
	return fresh(t, limits)
}

var linkForm = regexp.MustCompile(`^cash://connect\?to=iogrid&ask=([A-Za-z0-9]{32})$`)

// asksPing presses the button and returns what the page holds and what stands in the link.
func (l *Ledger) asksPing(t *testing.T, owner uuid.UUID) (uuid.UUID, string) {
	t.Helper()
	c, err := l.AskPing(t.Context(), owner)
	if err != nil {
		t.Fatal(err)
	}
	link := linkForm.FindStringSubmatch(c.Link)
	if link == nil || c.State != AskWaits || c.StartsWith+c.EndsIn != "" || strings.Contains(c.Link, c.ID.String()) {
		t.Fatalf("%+v", c)
	}
	return c.ID, link[1]
}

// proof is what Ping sends for a wallet.
func (w aWallet) proof(ask string) Proof {
	text := payoutwallet.PingText(wide.Site, w.address, Network, ask, "2026-12-26T06:00:00.000Z", "2026-12-26T06:10:00.000Z")
	return Proof{Ask: ask, Network: Network, Address: w.address, Message: text, Signature: w.sign(text)}
}

func (l *Ledger) proves(t *testing.T, p Proof, code string) {
	t.Helper()
	refused(t, l.TakeProof(t.Context(), p), code, "")
}

func (l *Ledger) state(t *testing.T, owner, id uuid.UUID, state, shows string) Connecting {
	t.Helper()
	c, err := l.Connecting(t.Context(), owner, id)
	if err != nil || c.State != state || c.StartsWith+c.EndsIn != shows || (c.Link != "") != (state == AskWaits) {
		t.Errorf("%+v, %v; want %q and %q", c, err, state, shows)
	}
	return c
}

// connects goes the whole way with a wallet.
func (l *Ledger) connects(t *testing.T, owner uuid.UUID, w aWallet) Wallet {
	t.Helper()
	id, ask := l.asksPing(t, owner)
	l.proves(t, w.proof(ask), "")
	refused(t, l.ConnectPing(t.Context(), owner, id, mailTo), "", "")
	return l.has1(t, owner, w.address)
}

// eight is what the page shows of a wallet: its first four characters and its last four.
func eight(address string) string { return address[:4] + address[len(address)-4:] }

func TestAPingWalletIsConnected(t *testing.T) {
	l := connecting(t)
	owner, w := uuid.New(), newWallet()
	id, ask := l.asksPing(t, owner)
	c := l.state(t, owner, id, AskWaits, "")
	if left := time.Until(c.Until); left < 9*time.Minute || left > 10*time.Minute+10*time.Second {
		t.Errorf("the ask is good for %v", left)
	}

	// Proven is not connected: nothing is his before his yes. Ping may say it more than once.
	for range 2 {
		l.proves(t, w.proof(ask), "")
	}
	l.state(t, owner, id, AskProven, eight(w.address))
	l.has1(t, owner, "")
	if n := l.count(t, `payout_wallet`) + l.count(t, `payout_wallet_of`) + l.count(t, `payout_wallet_mail`); n != 0 {
		t.Errorf("%d rows before the yes", n)
	}

	for range 2 { // the answer was lost
		refused(t, l.ConnectPing(t.Context(), owner, id, mailTo), "", "")
	}
	l.state(t, owner, id, AskConnected, eight(w.address))
	now := l.has1(t, owner, w.address)
	if now.Usable || !now.Ping || now.Before != "" || now.UsableAt.Sub(now.SetAt) != 24*time.Hour {
		t.Errorf("%+v", now)
	}
	// He may want it only to send to: where his earnings go he says himself.
	if to, has, err := l.GoesTo(t.Context(), owner); err != nil || to != ToBalance || !has {
		t.Errorf("his earnings go to %q, wallet %v, %v", to, has, err)
	}
	if n := l.count(t, `payout_wallet_mail WHERE address = $1 AND text LIKE '%' || $2 || '%'`, mailTo, w.address); n != 1 {
		t.Errorf("%d mails", n)
	}
	l.proves(t, w.proof(ask), "") // and Ping, once more
	l.proves(t, newWallet().proof(ask), AskAnswered)

	// It can be undone like any other one while it waits, and then a signed one takes its place.
	refused(t, l.UndoWallet(t.Context(), owner, now.ID, ""), "", "")
	l.has1(t, owner, "")
	if signed := l.set(t, owner, w); signed.Ping {
		t.Errorf("%+v", signed)
	}

	// Without the setting nobody asks.
	l.limits.PingConnect = ""
	_, err := l.AskPing(t.Context(), owner)
	refused(t, err, NotOffered, "")
}

func TestAProofIsRefused(t *testing.T) {
	l := connecting(t)
	owner, w, other := uuid.New(), newWallet(), newWallet()
	id, ask := l.asksPing(t, owner)
	good := w.proof(ask)
	with := func(change func(*Proof)) Proof {
		p := good
		change(&p)
		return p
	}
	signed := func(text string) Proof {
		return with(func(p *Proof) { p.Message, p.Signature = text, w.sign(text) })
	}
	for name, c := range map[string]struct {
		p    Proof
		code string
	}{
		"an ask of nobody":        {w.proof(strings.Repeat("a", 32)), UnknownAsk},
		"no ask":                  {with(func(p *Proof) { p.Ask = "" }), UnknownAsk},
		"another network":         {with(func(p *Proof) { p.Network = "mainnet" }), BadProof},
		"no network":              {with(func(p *Proof) { p.Network = "" }), BadProof},
		"the wallet of another":   {with(func(p *Proof) { p.Address = other.address }), BadProof},
		"signed by another":       {with(func(p *Proof) { p.Signature = other.sign(p.Message) }), BadProof},
		"not signed":              {with(func(p *Proof) { p.Signature = "" }), BadProof},
		"no wallet":               {with(func(p *Proof) { p.Address = "nobody" }), BadProof},
		"the proof of an old ask": {with(func(p *Proof) { p.Message = w.proof(strings.Repeat("b", 32)).Message; p.Signature = w.sign(p.Message) }), BadProof},
		"for another site":        {signed(strings.ReplaceAll(good.Message, wide.Site, "grid.example")), BadProof},
		"for another chain":       {signed(strings.Replace(good.Message, "Chain ID: devnet", "Chain ID: mainnet", 1)), BadProof},
		"with a line more":        {signed(good.Message + "\nResources:"), BadProof},
		"a sign-in elsewhere":     {signed("Sign in"), BadProof},
	} {
		if err := l.TakeProof(t.Context(), c.p); refusalOf(err) != c.code {
			t.Errorf("%s: %v, want %s", name, err, c.code)
		}
	}
	l.state(t, owner, id, AskWaits, "")

	// Ten minutes by our clock, whatever the phone says.
	l.exec(t, `UPDATE wallet_connect SET made_at = now() - interval '9 minutes 50 seconds'`)
	l.proves(t, good, "")
	l.exec(t, `UPDATE wallet_connect SET made_at = now() - interval '10 minutes 1 second'`)
	l.proves(t, good, AskExpired)
	l.state(t, owner, id, AskProven, eight(w.address)) // his yes has its own ten minutes

	id, ask = l.asksPing(t, owner)
	l.exec(t, `UPDATE wallet_connect SET made_at = now() - interval '10 minutes 1 second'`)
	l.proves(t, w.proof(ask), AskExpired)
	l.state(t, owner, id, AskTooOld, "")
	refused(t, l.ConnectPing(t.Context(), owner, id, ""), AskExpired, "")

	// The ask before the last one is dead, on the page as well.
	first, old := l.asksPing(t, owner)
	_, ask = l.asksPing(t, owner)
	l.proves(t, w.proof(old), UnknownAsk)
	l.state(t, owner, first, AskTooOld, "")
	l.proves(t, w.proof(ask), "")
	l.has1(t, owner, "")
}

func refusalOf(err error) string {
	if no, ok := err.(*Refusal); ok {
		return no.Code
	}
	return ""
}

// Only the one who asked, on the page that asked, and only what he was shown.
func TestTheYes(t *testing.T) {
	l := connecting(t)
	owner, thief, w := uuid.New(), uuid.New(), newWallet()
	id, ask := l.asksPing(t, owner)
	yes := func(as, id uuid.UUID, code string) {
		t.Helper()
		refused(t, l.ConnectPing(t.Context(), as, id, ""), code, "")
	}
	yes(owner, id, NotProven)
	l.proves(t, w.proof(ask), "")
	yes(thief, id, AskExpired)
	yes(owner, uuid.New(), AskExpired) // another browser of the same person
	l.state(t, thief, id, AskTooOld, "")
	refused(t, l.DropPing(t.Context(), thief, id), "", "")
	l.state(t, owner, id, AskProven, eight(w.address))

	// He says no: nothing is left of it, and Ping hears that the code is no longer good.
	for range 2 {
		refused(t, l.DropPing(t.Context(), owner, id), "", "")
	}
	l.state(t, owner, id, AskTooOld, "")
	yes(owner, id, AskExpired)
	l.proves(t, w.proof(ask), UnknownAsk)
	if n := l.count(t, `wallet_connect`); n != 0 {
		t.Errorf("%d asks are kept", n)
	}

	// Too late for the yes.
	id, ask = l.asksPing(t, owner)
	l.proves(t, w.proof(ask), "")
	l.exec(t, `UPDATE wallet_connect SET proven_at = now() - interval '10 minutes 1 second'`)
	l.state(t, owner, id, AskTooOld, eight(w.address))
	yes(owner, id, AskExpired)
	l.has1(t, owner, "")

	// After the yes there is no no any more.
	id, ask = l.asksPing(t, owner)
	l.proves(t, w.proof(ask), "")
	yes(owner, id, "")
	refused(t, l.DropPing(t.Context(), owner, id), "", "")
	l.state(t, owner, id, AskConnected, eight(w.address))
	l.has1(t, owner, w.address)

	// A wallet serves one account, and a proof of it does not change that.
	id, ask = l.asksPing(t, thief)
	l.proves(t, w.proof(ask), "")
	yes(thief, id, WalletTaken)
	l.has1(t, thief, "")
}

// The one he has already keeps the wait that it has stood.
func TestTheSameWalletThroughPing(t *testing.T) {
	l := connecting(t)
	owner, w := uuid.New(), newWallet()
	was := l.setUsable(t, owner, w)
	if now := l.connects(t, owner, w); now.ID != was.ID || !now.Usable {
		t.Errorf("%+v, want %+v", now, was)
	}
	// Another one waits, and Undo leads back.
	now := l.connects(t, owner, newWallet())
	if now.Usable || now.Before != w.address {
		t.Errorf("%+v", now)
	}
	refused(t, l.UndoWallet(t.Context(), owner, now.ID, ""), "", "")
	if back := l.has1(t, owner, w.address); !back.Usable {
		t.Errorf("%+v", back)
	}
}

// Everybody who sees the code answers it at the same time.
func TestOneWalletForOneAsk(t *testing.T) {
	l := connecting(t)
	for range 5 {
		owner := uuid.New()
		id, ask := l.asksPing(t, owner)
		wallets := make([]aWallet, 20)
		for i := range wallets {
			wallets[i] = newWallet()
		}
		first := ""
		for i, err := range l.atOnce(t, len(wallets), func(i int) error {
			return l.TakeProof(context.Background(), wallets[i].proof(ask))
		}) {
			if err != nil {
				refused(t, err, AskAnswered, "")
				continue
			}
			if first != "" {
				t.Error("two wallets have answered one ask")
			}
			first = wallets[i].address
		}
		if first == "" {
			t.Fatal("no wallet has answered")
		}
		// He presses Yes in two tabs, while he presses the button again in a third one.
		l.state(t, owner, id, AskProven, eight(first))
		for i, err := range l.atOnce(t, 3, func(i int) error {
			if i == 2 {
				_, err := l.AskPing(context.Background(), owner)
				return err
			}
			return l.ConnectPing(context.Background(), owner, id, mailTo)
		}) {
			if code := refusalOf(err); err != nil && (i == 2 || code != AskExpired) {
				t.Error(err)
			}
		}
		if n := l.count(t, `payout_wallet WHERE owner_user_id = $1`, owner); n > 1 {
			t.Errorf("%d wallets", n)
		}
	}
}

func TestAWalletIsDisconnected(t *testing.T) {
	l := connecting(t)
	owner, before, w := uuid.New(), newWallet(), newWallet()
	end := func(as uuid.UUID, id int64, code string) {
		t.Helper()
		refused(t, l.EndWallet(t.Context(), as, id, mailTo), code, "")
	}
	end(owner, 0, NothingToUndo)
	old := l.setUsable(t, owner, before)
	l.limits.WalletWait = 0
	now := l.connects(t, owner, w)
	l.limits.WalletWait = 24 * time.Hour
	if !now.Usable {
		t.Fatalf("%+v", now)
	}
	end(uuid.New(), now.ID, NothingToUndo)
	end(owner, old.ID, NothingToUndo)
	l.has1(t, owner, w.address)
	mails := l.count(t, `payout_wallet_mail`)
	for range 2 {
		end(owner, now.ID, "")
	}
	l.has1(t, owner, "") // and not the one before
	if n := l.count(t, `payout_wallet_mail`) - mails; n != 1 {
		t.Errorf("%d mails", n)
	}

	// Again, it waits again. Undone it is gone, and what he disconnected stays so.
	again := l.connects(t, owner, w)
	if again.ID == now.ID || again.Usable || again.Before != "" {
		t.Errorf("%+v", again)
	}
	refused(t, l.UndoWallet(t.Context(), owner, again.ID, ""), "", "")
	l.has1(t, owner, "")

	// While it waits: then he has none either.
	waits := l.connects(t, owner, before)
	end(owner, waits.ID, "")
	l.has1(t, owner, "")
	next := l.set(t, owner, newWallet())
	if next.Before != "" {
		t.Errorf("%+v", next)
	}
	refused(t, l.UndoWallet(t.Context(), owner, next.ID, ""), "", "")
	l.has1(t, owner, "")
}

func TestOldAsksAreForgotten(t *testing.T) {
	l := connecting(t)
	old, now := uuid.New(), uuid.New()
	l.connects(t, old, newWallet())
	l.exec(t, `UPDATE wallet_connect SET made_at = now() - interval '61 minutes'`)
	id, _ := l.asksPing(t, now)
	if err := l.forgetAsks(t.Context()); err != nil {
		t.Fatal(err)
	}
	if n := l.count(t, `wallet_connect`); n != 1 {
		t.Errorf("%d asks", n)
	}
	l.state(t, now, id, AskWaits, "")
}

func TestTheDatabaseGuardsWhatWasConnected(t *testing.T) {
	l := connecting(t)
	now := l.connects(t, uuid.New(), newWallet())
	refused(t, l.EndWallet(t.Context(), l.ownerOf(t, now.ID), now.ID, ""), "", "")
	for _, sql := range []string{
		`UPDATE payout_wallet_message SET message = 'x'`, `DELETE FROM payout_wallet_message`, `TRUNCATE payout_wallet_message`,
		`UPDATE payout_wallet_ended SET at = now()`, `DELETE FROM payout_wallet_ended`, `TRUNCATE payout_wallet_ended`,
		`INSERT INTO payout_wallet_ended (wallet_id) SELECT id FROM payout_wallet`,
		`UPDATE wallet_connect SET wallet = NULL`, `UPDATE wallet_connect SET ask = 'short'`,
	} {
		if _, err := l.pool.Exec(t.Context(), sql); err == nil {
			t.Errorf("the database took %s", sql)
		}
	}

	// The version before would pay to a wallet that was disconnected: there is no way back then.
	file, err := fs.ReadFile(store.Migrations, "migrations/0020_connect_wallet.sql")
	if err != nil {
		t.Fatal(err)
	}
	_, down, _ := strings.Cut(string(file), "-- +goose Down")
	_, err = l.pool.Exec(t.Context(), down)
	says(t, err, "0020 is not taken back")

	l = connecting(t)
	owner, w := uuid.New(), newWallet()
	l.setUsable(t, owner, w)
	l.exec(t, down)
	if n := l.count(t, `payout_wallet_now WHERE owner_user_id = $1 AND usable`, owner); n != 1 {
		t.Error("the wallet from before is gone")
	}
}

// The version before still sets wallets and pays to them while 0020 changes the view. Here the
// change comes before each of its statements in turn: both come through, and nothing is lost.
func TestTheVersionBeforeSetsAWalletWhileTheViewChanges(t *testing.T) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL is not set")
	}
	const lock = `SELECT pg_advisory_xact_lock(hashtextextended('payout_wallet:' || $1::text, 0))`
	const now = `SELECT n.id, n.usable, coalesce((SELECT b.wallet FROM payout_wallet b
		WHERE b.owner_user_id = n.owner_user_id AND b.network = n.network AND b.id < n.id AND NOT n.usable
		  AND NOT EXISTS (SELECT FROM payout_wallet_undone u WHERE u.wallet_id = b.id)
		ORDER BY b.id DESC LIMIT 1), '') FROM payout_wallet_now n WHERE n.owner_user_id = $1::uuid`
	set := func(wallet, wait string) []string {
		return []string{lock, now, `DELETE FROM payout_wallet_ask WHERE owner_user_id = $1::uuid`,
			`INSERT INTO payout_wallet_of (wallet, owner_user_id) VALUES ('` + wallet + `', $1::uuid)`,
			`INSERT INTO payout_wallet (owner_user_id, wallet, network, number, signature, usable_at)
			 VALUES ($1::uuid, '` + wallet + `', 'devnet', 'n-` + wallet + `', 's', now() + interval '` + wait + `')`,
			`INSERT INTO payout_wallet_mail (address, subject, text) VALUES ('ada@example.org', 's', $1::text)`}
	}
	life := [][]string{
		set("one", "0"),
		{`SELECT w.wallet FROM owner_payout p LEFT JOIN payout_wallet_now w ON w.owner_user_id = p.owner_user_id WHERE p.owner_user_id = $1::uuid FOR UPDATE OF p`, now},
		set("two", "1 hour"),
		{lock, now, `INSERT INTO payout_wallet_undone (wallet_id, why) SELECT max(id), 'undone' FROM payout_wallet WHERE owner_user_id = $1::uuid`},
		{now},
	}
	look := connect(t, nil)
	for stop := 1; ; stop++ {
		if _, err := look.Exec(t.Context(), `DROP SCHEMA public CASCADE; CREATE SCHEMA public`); err != nil {
			t.Fatal(err)
		}
		migrate(t, upTo(t, "0020"))
		owner, came, count := uuid.New(), make(chan error, 1), 0
		for _, statements := range life {
			if err := pgx.BeginFunc(t.Context(), look, func(tx pgx.Tx) error {
				for _, sql := range statements {
					if count++; count == stop {
						go func() { came <- db.MigrateUpFS(context.Background(), dsn, upTo(t, "0021"), "migrations") }()
						for waits := false; !waits && len(came) == 0; time.Sleep(2 * time.Millisecond) {
							if err := look.QueryRow(t.Context(), `SELECT EXISTS (SELECT 1 FROM pg_stat_activity
								WHERE datname = current_database() AND wait_event_type = 'Lock')`).Scan(&waits); err != nil {
								return err
							}
						}
					}
					if _, err := tx.Exec(t.Context(), sql, owner); err != nil {
						return fmt.Errorf("%s: %w", sql, err)
					}
				}
				return nil
			}); err != nil {
				t.Fatalf("before statement %d: %v", stop, err)
			}
		}
		if count < stop {
			break
		}
		if err := <-came; err != nil {
			t.Fatalf("before statement %d: the change: %v", stop, err)
		}
		if is, err := New(look, wide).WalletOf(t.Context(), owner); err != nil || is.Address != "one" || !is.Usable {
			t.Errorf("before statement %d: %+v, %v", stop, is, err)
		}
	}
}

func (l *Ledger) ownerOf(t *testing.T, id int64) (owner uuid.UUID) {
	t.Helper()
	if err := l.pool.QueryRow(t.Context(), `SELECT owner_user_id FROM payout_wallet WHERE id = $1`, id).Scan(&owner); err != nil {
		t.Fatal(err)
	}
	return owner
}
