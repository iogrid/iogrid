//go:build integration

package ledger

import (
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
)

const gb = int64(bytesInGB)

// device is a key of the VPN in a workspace.
func (l *Ledger) device(t *testing.T, ws uuid.UUID) (key uuid.UUID) {
	t.Helper()
	if err := l.pool.QueryRow(t.Context(), `INSERT INTO api_key (workspace_id, label, key_hash, last_four, tier, scope)
		VALUES ($1, 'a phone', $2, '', '', 'vpn') RETURNING id`, ws, uuid.NewString()).Scan(&key); err != nil {
		t.Fatal(err)
	}
	return key
}

// used tells how much a connection has used, and checks what is left.
func (l *Ledger) used(t *testing.T, u VPNUse, left int64) VPNBalance {
	t.Helper()
	b, err := l.ChargeVPN(t.Context(), u)
	if err != nil {
		t.Fatal(err)
	}
	if b.Available != left || b.Price != Grid {
		t.Errorf("after %d bytes there is %d at %d a GB, want %d", u.Bytes, b.Available, b.Price, left)
	}
	return b
}

func TestTheVPNIsPaidByTheGigabyte(t *testing.T) {
	l := fresh(t, wide)
	l.Credits(&others{})
	ws := uuid.New()
	if given, err := l.StartVPN(t.Context(), uuid.New(), ws); err != nil || !given {
		t.Fatalf("the first GRID: %v, %v", given, err)
	}
	phone := VPNUse{Connection: uuid.New(), Workspace: ws, Key: l.device(t, ws)}
	at := func(u VPNUse, bytes int64) VPNUse { u.Bytes = bytes; return u }

	l.used(t, at(phone, 0), 2*Grid)
	l.used(t, at(phone, gb/2), 3*Grid/2)
	l.used(t, at(phone, gb/2), 3*Grid/2) // the same count again
	l.used(t, at(phone, gb/4), 3*Grid/2) // and one that comes late
	l.used(t, at(phone, gb), Grid)
	l.used(t, at(phone, gb+gb/100-1), Grid) // less than a part

	// What is less than a part is not lost with its connection.
	second := VPNUse{Connection: uuid.New(), Workspace: ws, Key: l.device(t, ws)}
	l.used(t, at(second, 2), Grid-Grid/100)

	// A month that is paid, and an account that we have stopped: it is counted, and is not charged afterwards either.
	free := at(second, gb/4)
	free.Free = true
	l.used(t, free, Grid-Grid/100)
	if err := l.Freeze(t.Context(), ws, true, "op", "a test"); err != nil {
		t.Fatal(err)
	}
	if b := l.used(t, at(second, gb/2), Grid-Grid/100); !b.Frozen {
		t.Error("nobody says that the account is stopped")
	}
	if err := l.Freeze(t.Context(), ws, false, "op", "a test"); err != nil {
		t.Fatal(err)
	}
	l.used(t, at(second, gb/2), Grid-Grid/100)

	// One line for the day, and nobody can change it in another way.
	b, err := l.Balance(t.Context(), ws)
	if err != nil || len(b.Lines) != 2 || b.Lines[0].Kind != "vpn_gb" || b.Lines[0].Amount != -Grid-Grid/100 || !b.Lines[0].At.Equal(b.Lines[0].At.Truncate(24*time.Hour)) {
		t.Errorf("the lines are %+v, %v", b.Lines, err)
	}
	for _, sql := range []string{
		`UPDATE credit_entry SET available = available + 1 WHERE kind = 'vpn_gb'`,
		`UPDATE credit_entry SET available = available - 1, who = 'x' WHERE kind = 'vpn_gb'`,
		`UPDATE credit_entry SET available = available - 1 WHERE kind = 'grant'`,
		`DELETE FROM credit_entry WHERE kind = 'vpn_gb'`,
		`TRUNCATE credit_entry`,
	} {
		if _, err := l.pool.Exec(t.Context(), sql); err == nil {
			t.Errorf("the ledger took: %s", sql)
		}
	}

	// More than there is: all of it goes, nothing is owed, and both devices hear it.
	if b := l.used(t, at(phone, 9*gb), 0); !b.Empty {
		t.Error("nobody says that the balance is empty")
	}
	if b, err := l.VPNBalance(t.Context(), ws); err != nil || !b.Empty || b.Available != 0 || b.Price != Grid {
		t.Errorf("the balance is %+v, %v", b, err)
	}
	if err := l.Grant(t.Context(), uuid.New(), ws, Grid, "op", "more"); err != nil {
		t.Fatal(err)
	}
	if b := l.used(t, at(phone, 9*gb), Grid); b.Empty || b.KeyEnded {
		t.Errorf("after more GRID came: %+v", b)
	}

	// Somebody signs the phone out: its last bytes are paid, and its connection has to end.
	if _, err := l.pool.Exec(t.Context(), `UPDATE api_key SET revoked_at = now() WHERE id = $1`, phone.Key); err != nil {
		t.Fatal(err)
	}
	if b := l.used(t, at(phone, 9*gb+gb/2), Grid/2); !b.KeyEnded {
		t.Error("nobody says that the key has ended")
	}
	_, err = l.ChargeVPN(t.Context(), VPNUse{Connection: phone.Connection, Workspace: l.funded(t, 2), Key: phone.Key, Bytes: 10 * gb})
	refused(t, err, OtherContent, "")

	// Nobody gets an account by a count.
	nobody := VPNUse{Connection: uuid.New(), Workspace: uuid.New(), Key: uuid.New(), Bytes: gb}
	if b := l.used(t, nobody, 0); !b.Empty || !b.KeyEnded {
		t.Errorf("of an account that is not there: %+v", b)
	}
	if n := l.count(t, `credit_account WHERE workspace_id = $1`, nobody.Workspace) + l.count(t, `vpn_use WHERE workspace_id = $1`, nobody.Workspace); n != 0 {
		t.Errorf("a count has made %d rows", n)
	}
}

// The same counts of two connections arrive in twenty calls at once, in any order.
func TestTheSameBytesArePaidOnce(t *testing.T) {
	l := fresh(t, wide)
	ws := l.funded(t, 20) // 10 GRID
	key, both := l.device(t, ws), []uuid.UUID{uuid.New(), uuid.New()}
	for _, err := range l.atOnce(t, 40, func(i int) error {
		_, err := l.ChargeVPN(t.Context(), VPNUse{Connection: both[i%2], Workspace: ws, Key: key, Bytes: int64(i/2%4+1) * gb})
		return err
	}) {
		if err != nil {
			t.Error(err)
		}
	}
	if b, err := l.VPNBalance(t.Context(), ws); err != nil || b.Available != 2*Grid {
		t.Errorf("there is %+v, %v; want 2 GRID", b, err)
	}
}

// A connection that is still for a month, and then goes on: our row of it has gone.
func TestWhatWasCountedLongAgoIsNotPaidAgain(t *testing.T) {
	l := fresh(t, wide)
	ws := l.funded(t, 10) // 5 GRID
	phone := VPNUse{Connection: uuid.New(), Workspace: ws, Key: l.device(t, ws), Bytes: 2 * gb}
	l.used(t, phone, 3*Grid)
	if _, err := l.pool.Exec(t.Context(), `DELETE FROM vpn_use`); err != nil {
		t.Fatal(err)
	}
	phone.Counted = 2 * gb
	l.used(t, phone, 3*Grid)
	phone.Bytes = 3 * gb
	l.used(t, phone, 2*Grid)
	l.used(t, phone, 2*Grid) // now the row counts
}

func TestAPersonGetsTheFirstGRIDOnce(t *testing.T) {
	limits := wide
	limits.VPNStartsPerDay = 5 * Grid
	l := fresh(t, limits)
	l.Credits(&others{})
	person, spaces := uuid.New(), []uuid.UUID{uuid.New(), uuid.New()}
	for _, err := range l.atOnce(t, 20, func(i int) error {
		given, err := l.StartVPN(t.Context(), person, spaces[i%2])
		if err == nil && !given {
			t.Error("the first GRID has to wait")
		}
		return err
	}) {
		if err != nil {
			t.Error(err)
		}
	}
	if n := l.count(t, `credit_entry WHERE kind = 'grant' AND available = $1`, vpnStart); n != 1 {
		t.Errorf("the person got it %d times", n)
	}
	// The limit of the day holds: the third person waits, and nothing is lost for them.
	for i, want := range []bool{true, false} {
		if given, err := l.StartVPN(t.Context(), uuid.New(), uuid.New()); err != nil || given != want {
			t.Errorf("person %d: %v, %v; want %v", i+2, given, err, want)
		}
	}
}

// Each spelling of an address is a person of its own, and so is an account that was deleted and made again.
func TestAMailboxGetsTheFirstGRIDOnce(t *testing.T) {
	l := fresh(t, wide)
	kate, tagged, before, wallet := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	o := &others{boxes: map[uuid.UUID]string{kate: "kate", tagged: "kate", before: "before", wallet: ""}}
	l.Credits(o)
	// Somebody has it from the time when it was for the id of the person.
	if err := l.Grant(t.Context(), uuid.NewSHA1(vpnStartOf, before[:]), uuid.New(), vpnStart, vpnGiver, vpnStartWhy); err != nil {
		t.Fatal(err)
	}
	gets := func(who string, person uuid.UUID, given bool, got int64) {
		t.Helper()
		ws := uuid.New()
		for range 2 {
			is, err := l.StartVPN(t.Context(), person, ws)
			if err != nil || is != given {
				t.Errorf("%s: %v, %v; want %v", who, is, err, given)
			}
		}
		if b, err := l.VPNBalance(t.Context(), ws); err != nil || b.Available != got {
			t.Errorf("%s has %d, %v; want %d", who, b.Available, err, got)
		}
	}
	o.away = errors.New("no answer")
	gets("while identity-svc is away", kate, false, 0)
	o.away = nil
	gets("the first address", kate, true, vpnStart)
	gets("another spelling of it", tagged, true, 0)
	gets("somebody who has it already", before, true, 0)
	gets("somebody with a wallet alone", wallet, false, 0)
}

// The day of what new people get is another one than that of what operators give.
func TestTheFirstGRIDUsesUpNoOtherGrant(t *testing.T) {
	limits := wide
	limits.VPNStartsPerDay, limits.GrantsPerDay = 2*Grid, 3*Grid
	l := fresh(t, limits)
	l.Credits(&others{})
	for i, want := range []bool{true, false} {
		if given, err := l.StartVPN(t.Context(), uuid.New(), uuid.New()); err != nil || given != want {
			t.Errorf("person %d: %v, %v; want %v", i+1, given, err, want)
		}
	}
	if err := l.Grant(t.Context(), uuid.New(), uuid.New(), 3*Grid, who, "a test"); err != nil {
		t.Errorf("an operator can give nothing any more: %v", err)
	}
	refused(t, l.Grant(t.Context(), uuid.New(), uuid.New(), 1, who, "a test"), GrantsUsedUp, "")
}

// What a new person gets is for the services. To a wallet goes only what came on top.
func TestTheFirstGRIDGoesToNoWallet(t *testing.T) {
	l := sending(t, 100, 1000)
	l.Credits(&others{})
	ws, by, w := l.someone(t, 3)
	can := func(most int64) {
		t.Helper()
		if s := l.can(t, ws, by); s.Most != most {
			t.Errorf("%d can be sent, want %d", s.Most, most)
		}
	}
	can(3 * Grid)
	if given, err := l.StartVPN(t.Context(), by, ws); err != nil || !given {
		t.Fatal(given, err)
	}
	can(3 * Grid)
	_, err := l.Send(t.Context(), uuid.New(), ws, by, 4*Grid, w.ID)
	refused(t, err, NotPossible, "")
	l.used(t, VPNUse{Connection: uuid.New(), Workspace: ws, Key: l.device(t, ws), Bytes: gb}, 4*Grid)
	can(3 * Grid) // the VPN takes of the present first
	l.used(t, VPNUse{Connection: uuid.New(), Workspace: ws, Key: l.device(t, ws), Bytes: 2 * gb}, 2*Grid)
	can(2 * Grid)
	l.sends(t, ws, by, 2, w)
}
