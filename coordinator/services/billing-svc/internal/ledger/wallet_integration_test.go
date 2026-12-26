//go:build integration

package ledger

import (
	"context"
	"crypto/ed25519"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/iogrid/iogrid/coordinator/shared/payoutwallet"
)

const mailTo = "owner@example.org"

// aWallet is a key that lives as long as its test.
type aWallet struct {
	address string
	key     ed25519.PrivateKey
}

func newWallet() aWallet {
	pub, key, _ := ed25519.GenerateKey(nil)
	return aWallet{payoutwallet.Base58(pub), key}
}

func (w aWallet) sign(text string) string {
	return payoutwallet.Base58(ed25519.Sign(w.key, []byte(text)))
}

func (l *Ledger) asked(t *testing.T, owner uuid.UUID, w aWallet) Ask {
	t.Helper()
	a, err := l.AskWallet(t.Context(), owner, w.address)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

// set gives an owner a wallet, as the page does it.
func (l *Ledger) set(t *testing.T, owner uuid.UUID, w aWallet) Wallet {
	t.Helper()
	a := l.asked(t, owner, w)
	if err := l.SetWallet(t.Context(), owner, w.address, a.Number, w.sign(a.Text), mailTo); err != nil {
		t.Fatal(err)
	}
	return l.has1(t, owner, w.address)
}

// setUsable gives him one that has stood its wait, and to which his earnings go.
func (l *Ledger) setUsable(t *testing.T, owner uuid.UUID, w aWallet) Wallet {
	t.Helper()
	wait := l.limits.WalletWait
	l.limits.WalletWait = 0
	defer func() { l.limits.WalletWait = wait }()
	has := l.set(t, owner, w)
	l.chooses(t, owner, ToWallet)
	return has
}

func (l *Ledger) chooses(t *testing.T, owner uuid.UUID, to string) {
	t.Helper()
	if err := l.Choose(t.Context(), owner, to); err != nil {
		t.Fatal(err)
	}
}

// has1 checks which wallet an owner has.
func (l *Ledger) has1(t *testing.T, owner uuid.UUID, address string) Wallet {
	t.Helper()
	now, err := l.WalletOf(t.Context(), owner)
	if err != nil {
		t.Fatal(err)
	}
	if now.Address != address {
		t.Errorf("the wallet is %q, want %q", now.Address, address)
	}
	return now
}

func waiting(t *testing.T) *Ledger {
	limits := wide
	limits.WalletWait = 24 * time.Hour
	return fresh(t, limits)
}

func TestAWalletIsProven(t *testing.T) {
	l := waiting(t)
	owner, other, mine := uuid.New(), uuid.New(), newWallet()
	l.has1(t, owner, "")
	a := l.asked(t, owner, mine)
	if left := time.Until(a.Until); left < 4*time.Minute || left > 5*time.Minute+10*time.Second {
		t.Errorf("the number is good for %v", left)
	}
	set := func(as uuid.UUID, wallet, number, signature, code string) {
		t.Helper()
		refused(t, l.SetWallet(t.Context(), as, wallet, number, signature, ""), code, "")
	}
	// What the same wallet signs to come in, and what somebody else has signed.
	set(owner, mine.address, a.Number, mine.sign("iogrid.org wants you to sign in with your Solana account: "+mine.address+"\n\nNonce: "+a.Number), BadSignature)
	set(owner, mine.address, a.Number, newWallet().sign(a.Text), BadSignature)
	set(owner, mine.address, a.Number, "", BadSignature)
	set(owner, "nobody", a.Number, mine.sign(a.Text), BadWallet)
	// A signature for one account, network or number is none for another.
	set(other, mine.address, a.Number, mine.sign(a.Text), BadSignature)
	set(owner, mine.address, a.Number, mine.sign(payoutwallet.Text(l.limits.Site, owner, mine.address, "mainnet-beta", a.Number)), BadSignature)
	set(owner, mine.address, a.Number, mine.sign(payoutwallet.Text("grid.example", owner, mine.address, Network, a.Number)), BadSignature)
	set(owner, mine.address, strings.Repeat("0", 64), mine.sign(a.Text), BadSignature)
	// A number that nobody asked for, and the number of another account and of another wallet.
	set(owner, mine.address, strings.Repeat("0", 64), mine.sign(payoutwallet.Text(l.limits.Site, owner, mine.address, Network, strings.Repeat("0", 64))), NumberExpired)
	set(other, mine.address, a.Number, mine.sign(payoutwallet.Text(l.limits.Site, other, mine.address, Network, a.Number)), NumberExpired)
	second := newWallet()
	set(owner, second.address, a.Number, second.sign(payoutwallet.Text(l.limits.Site, owner, second.address, Network, a.Number)), NumberExpired)
	l.has1(t, owner, "")

	// The right one, and the same call again because the answer was lost.
	for range 2 {
		set(owner, mine.address, a.Number, mine.sign(a.Text), "")
	}
	now := l.has1(t, owner, mine.address)
	if wait := now.UsableAt.Sub(now.SetAt); now.Usable || wait != 24*time.Hour || now.Before != "" {
		t.Errorf("%+v", now)
	}
	if n := l.count(t, `payout_wallet`); n != 1 {
		t.Errorf("%d wallets", n)
	}

	// Its number is used up, for a later change back too.
	l.set(t, owner, second)
	set(owner, mine.address, a.Number, mine.sign(a.Text), NumberExpired)
	l.has1(t, owner, second.address)

	// Too late, and one that was asked for before the last one.
	late := l.asked(t, owner, mine)
	l.exec(t, `UPDATE payout_wallet_ask SET made_at = now() - interval '5 minutes 1 second'`)
	set(owner, mine.address, late.Number, mine.sign(late.Text), NumberExpired)
	first := l.asked(t, owner, mine)
	l.asked(t, owner, mine)
	set(owner, mine.address, first.Number, mine.sign(first.Text), NumberExpired)
	l.has1(t, owner, second.address)

	if _, err := l.AskWallet(t.Context(), owner, mine.address+"11111"); err == nil {
		t.Error("a number for no wallet")
	}
}

func TestAWalletWaitsAndIsUndone(t *testing.T) {
	l := waiting(t)
	owner, old, thief, thief2 := uuid.New(), newWallet(), newWallet(), newWallet()
	undo := func(id int64, code string) {
		t.Helper()
		refused(t, l.UndoWallet(t.Context(), owner, id, mailTo), code, "")
	}

	// The first one waits as well, and can be undone to none.
	first := l.set(t, owner, newWallet())
	undo(first.ID, "")
	undo(first.ID, "") // once more, because the answer was lost
	l.has1(t, owner, "")
	refused(t, l.UndoWallet(t.Context(), uuid.New(), first.ID, ""), NothingToUndo, "")

	was := l.setUsable(t, owner, old)
	if !was.Usable {
		t.Errorf("%+v", was)
	}
	undo(was.ID, NothingToUndo)

	// The same wallet again does not wait again.
	if again := l.set(t, owner, old); again.ID != was.ID || !again.Usable {
		t.Errorf("%+v, want %+v", again, was)
	}

	// The one before comes back, as usable as it was. While the new one waits, the old
	// one is not used either.
	now := l.set(t, owner, thief)
	if now.Usable || now.Before != old.address {
		t.Errorf("%+v", now)
	}
	undo(was.ID, NothingToUndo)
	refused(t, l.UndoWallet(t.Context(), uuid.New(), now.ID, ""), NothingToUndo, "")
	l.has1(t, owner, thief.address)
	undo(now.ID, "")
	if back := l.has1(t, owner, old.address); back.ID != was.ID || !back.Usable || back.Before != "" {
		t.Errorf("%+v", back)
	}

	// Who sets two, one after the other, does not get the first one back by an undo.
	l.set(t, owner, thief)
	if now = l.set(t, owner, thief2); now.Before != old.address {
		t.Errorf("%+v", now)
	}
	undo(now.ID, "")
	l.has1(t, owner, old.address)

	// The wait ends by itself.
	l.exec(t, `INSERT INTO payout_wallet_of (wallet, owner_user_id) VALUES ('later', $1)`, owner)
	l.exec(t, `INSERT INTO payout_wallet (owner_user_id, wallet, network, number, signature, set_at, usable_at)
		VALUES ($1, 'later', 'devnet', 'n', 's', now() - interval '1 day', now() + interval '300 milliseconds')`, owner)
	if l.has1(t, owner, "later").Usable {
		t.Error("usable too early")
	}
	time.Sleep(400 * time.Millisecond)
	if !l.has1(t, owner, "later").Usable {
		t.Error("the wait does not end")
	}
}

func TestOneWalletForOneAccount(t *testing.T) {
	l := waiting(t)
	shared := newWallet()
	owners := make([]uuid.UUID, 20)
	asks := make([]Ask, len(owners))
	for i := range owners {
		owners[i] = uuid.New()
		asks[i] = l.asked(t, owners[i], shared)
	}
	var got []uuid.UUID
	for i, err := range l.atOnce(t, len(owners), func(i int) error {
		return l.SetWallet(context.Background(), owners[i], shared.address, asks[i].Number, shared.sign(asks[i].Text), "")
	}) {
		if err == nil {
			got = append(got, owners[i])
		} else {
			refused(t, err, WalletTaken, "")
		}
	}
	if len(got) != 1 {
		t.Fatalf("%d accounts have the wallet", len(got))
	}
	// It stays his, also when he has another one.
	l.set(t, got[0], newWallet())
	late := uuid.New()
	a := l.asked(t, late, shared)
	refused(t, l.SetWallet(t.Context(), late, shared.address, a.Number, shared.sign(a.Text), ""), WalletTaken, "")
}

// Many changes of one owner at the same time: his last number is the only one that is good.
func TestChangesAtTheSameTime(t *testing.T) {
	l := waiting(t)
	for range 5 {
		owner, before := uuid.New(), newWallet()
		l.setUsable(t, owner, before)
		wallets := []aWallet{newWallet(), newWallet(), newWallet(), newWallet()}
		for _, err := range l.atOnce(t, 16, func(i int) error {
			w := wallets[i%len(wallets)]
			a, err := l.AskWallet(context.Background(), owner, w.address)
			if err != nil {
				return err
			}
			return l.SetWallet(context.Background(), owner, w.address, a.Number, w.sign(a.Text), "")
		}) {
			if err != nil {
				refused(t, err, NumberExpired, "")
			}
		}
		now, err := l.WalletOf(t.Context(), owner)
		if err != nil || now.Usable || now.Before != before.address {
			t.Errorf("%+v, %v", now, err)
		}
		if n := l.count(t, `payout_wallet w WHERE owner_user_id = $1 AND usable_at > now()
			AND NOT EXISTS (SELECT FROM payout_wallet_undone u WHERE u.wallet_id = w.id)`, owner); n != 1 {
			t.Errorf("%d wallets wait at the same time", n)
		}
	}
}

// An undo and a new wallet at the same time: one of them comes first, and none fails.
func TestAnUndoAndANewWallet(t *testing.T) {
	l := waiting(t)
	for range 20 {
		owner, next := uuid.New(), newWallet()
		first := l.set(t, owner, newWallet())
		a := l.asked(t, owner, next)
		errs := l.atOnce(t, 2, func(i int) error {
			if i == 0 {
				return l.UndoWallet(context.Background(), owner, first.ID, mailTo)
			}
			return l.SetWallet(context.Background(), owner, next.address, a.Number, next.sign(a.Text), mailTo)
		})
		for _, err := range errs {
			refused(t, err, "", "")
		}
		if now := l.has1(t, owner, next.address); now.Before != "" {
			t.Errorf("%+v", now)
		}
	}
}

func TestTheOwnerIsMailed(t *testing.T) {
	l := waiting(t)
	owner, first, second := uuid.New(), newWallet(), newWallet()
	l.set(t, owner, first)
	a := l.asked(t, owner, first)
	for range 2 { // no change, no mail
		refused(t, l.SetWallet(t.Context(), owner, first.address, a.Number, first.sign(a.Text), mailTo), "", "")
	}
	now := l.set(t, owner, second)
	refused(t, l.UndoWallet(t.Context(), owner, now.ID, mailTo), "", "")
	refused(t, l.UndoWallet(t.Context(), owner, now.ID, mailTo), "", "")

	var mails []string
	down := errors.New("the mail server is down")
	fail := down
	send := func(_ context.Context, to, subject, text string) error {
		if fail != nil {
			return fail
		}
		mails = append(mails, to+" "+subject+" "+text)
		return nil
	}
	if err := l.mailOwners(t.Context(), nil); err != nil {
		t.Error(err)
	}
	if err := l.mailOwners(t.Context(), send); !errors.Is(err, down) {
		t.Errorf("%v", err)
	}
	fail = nil
	for range 2 {
		if err := l.mailOwners(t.Context(), send); err != nil {
			t.Error(err)
		}
	}
	if len(mails) != 2 { // the one that failed is due in a minute
		t.Fatalf("%d mails: %q", len(mails), mails)
	}
	l.exec(t, `UPDATE payout_wallet_mail SET next_at = now()`)
	if err := l.mailOwners(t.Context(), send); err != nil {
		t.Error(err)
	}
	all := strings.Join(mails, "\n")
	if len(mails) != 3 || strings.Count(all, mailTo+" ioGrid: a new wallet") != 2 || !strings.Contains(all, first.address) ||
		strings.Count(all, second.address) != 2 || !strings.Contains(all, "was undone") {
		t.Errorf("%d mails: %s", len(mails), all)
	}
	if n := l.count(t, `payout_wallet_mail`); n != 0 {
		t.Errorf("%d addresses are kept", n)
	}

	// What does not leave: an alarm after a day, and the address goes after a week.
	l.set(t, uuid.New(), newWallet())
	l.exec(t, `UPDATE payout_wallet_mail SET made_at = now() - interval '25 hours'`)
	for range 2 {
		if err := l.mailOwners(t.Context(), nil); err != nil {
			t.Error(err)
		}
	}
	if n := l.count(t, `alarm WHERE kind = 'owner_not_mailed'`); n != 1 {
		t.Errorf("%d alarms", n)
	}
	if n := l.count(t, `alarm WHERE text LIKE '%' || $1 || '%'`, mailTo); n != 0 {
		t.Error("the address stands in an alarm")
	}
	l.exec(t, `UPDATE payout_wallet_mail SET made_at = now() - interval '8 days'`)
	if err := l.mailOwners(t.Context(), nil); err != nil {
		t.Error(err)
	}
	if n := l.count(t, `payout_wallet_mail`); n != 0 {
		t.Errorf("%d addresses are kept", n)
	}
}

func TestTheDatabaseGuardsTheWallets(t *testing.T) {
	l := waiting(t)
	owner, w := uuid.New(), newWallet()
	now := l.setUsable(t, owner, w)
	l.set(t, owner, newWallet())
	l.set(t, owner, newWallet())
	insert := func(wallet, number, usable string) string {
		return `INSERT INTO payout_wallet (owner_user_id, wallet, network, number, signature, usable_at)
		        VALUES (gen_random_uuid(), '` + wallet + `', 'devnet', '` + number + `', 's', now() + interval '` + usable + `')`
	}
	for _, sql := range []string{
		insert(w.address, "n", "1 day"), // the wallet of another account
		insert("unknown", "n", "1 day"),
		`INSERT INTO payout_wallet (owner_user_id, wallet, network, number, signature, usable_at)
		   SELECT owner_user_id, wallet, network, number, signature, usable_at FROM payout_wallet LIMIT 1`, // a number twice
		`INSERT INTO payout_wallet (owner_user_id, wallet, network, number, signature, usable_at)
		   SELECT owner_user_id, wallet, network, 'n', signature, now() - interval '1 day' FROM payout_wallet LIMIT 1`,
		`INSERT INTO payout_wallet_undone (wallet_id, why) SELECT id, 'undone' FROM payout_wallet WHERE usable_at <= now()`,
		`UPDATE payout_wallet SET usable_at = now()`, `UPDATE payout_wallet SET wallet = wallet`, `DELETE FROM payout_wallet`,
		`UPDATE payout_wallet_of SET owner_user_id = gen_random_uuid()`, `DELETE FROM payout_wallet_of`,
		`UPDATE payout_wallet_undone SET why = 'undone'`, `DELETE FROM payout_wallet_undone`,
		`TRUNCATE payout_wallet CASCADE`, `TRUNCATE payout_wallet_of CASCADE`, `TRUNCATE payout_wallet_undone`,
	} {
		if _, err := l.pool.Exec(t.Context(), sql); err == nil {
			t.Errorf("the database took %s", sql)
		}
	}
	if n := l.count(t, `payout_wallet WHERE id = $1 AND usable_at <= now()`, now.ID); n != 1 {
		t.Error("the first wallet has changed")
	}
}
