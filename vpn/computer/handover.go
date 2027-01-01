package computer

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"syscall"
	"time"
)

// From one version to the next the process stays, and with it the one job that the system keeps running: it only becomes
// another program (exec). The old one stays in its place on the disk until the new one has shown that it works. So whatever
// happens before that, a crash or a power cut, leads back to the old one without anybody doing anything.
//
// Who decides that is a child that the old version leaves behind, the guard. It is the old program too, and the only one
// that puts the new one into its place.

const (
	trust  = time.Minute      // so long the new version has to show that it works
	steady = 10 * time.Second // and so long it has to work without a break
	// So long it has to run without ending before it gets its place: until its own first look (renew), and then long enough
	// for a package. One that ends sooner each time would never hear of its repair.
	proven = 3 * time.Minute
	// So long nothing gets past the VPN while it changes hands, whether the new one goes on or the old one is back.
	shutFor = trust + 30*time.Second
)

// handover is what the old version writes down for whoever runs next. Its names stay for ever, and so does what the guard
// asks: "status" at the same socket, and in the answer the version and the state.
type handover struct {
	From    string    `json:"from"`
	To      string    `json:"to"`
	Program string    `json:"program"` // the new one, until the guard puts it into its place
	Guard   int       `json:"guard"`   // its number
	Boot    string    `json:"boot"`
	At      time.Time `json:"at"`
	On      bool      `json:"on"`
	// With On: since when, what the firewall has meanwhile, and whether the tunnel was in disguise.
	Since     string `json:"since"`
	Rules     string `json:"rules"`
	Disguised bool   `json:"disguised"`
}

var errNotNow = errors.New("not now")

func (u *updates) note() string { return filepath.Join(u.folder, "handover.json") }

// isInPlace: this program is the one that the system starts.
func (u *updates) isInPlace(mine os.FileInfo) bool {
	there, err := os.Stat(u.places.program)
	return err == nil && mine != nil && os.SameFile(there, mine)
}

// begin finds out how this run of the service has begun. before is the hand-over that it is a part of: this is the new
// version, or the old one is back. isOpen: this version has come, and what belongs to it may not be there yet.
func (u *updates) begin(version, boot, self string) (before *handover, isOpen bool) {
	h := &handover{}
	if b, err := os.ReadFile(u.note()); err != nil || json.Unmarshal(b, h) != nil {
		h = nil
	}
	switch {
	case h == nil || h.To != version:
		u.clear()
		if h != nil && h.Boot != boot {
			h = nil // the computer was restarted in the middle
		}
		return h, false
	case h.Program == self:
		return h, true
	}
	return nil, true
}

// clear: without the note the rest means nothing, so that goes first.
func (u *updates) clear() {
	_ = os.Remove(u.note())
	_ = os.RemoveAll(u.folder)
}

// handOver gives the service to the next version. With an error this one goes on: its tunnel is still there, and the next
// step of the loop puts the network back to it.
func (e *Engine) handOver(n *successor) error {
	if !e.asking.TryLock() { // somebody is just entering the code of a month
		return errNotNow
	}
	defer e.asking.Unlock()
	h := handover{From: e.status.Version, To: n.version.String(), Program: n.program, Boot: e.sys.boot(), At: wall(), On: e.way != nil, Disguised: e.disguised}
	e.mu.Lock()
	h.Since = e.status.Since
	// Somebody is just switching it on, or it looks for another computer. Where none can be had it goes on trying for ever,
	// and the next version may be what helps.
	isBare := e.way == nil && e.status.Reason != ""
	isBusy := e.wish.n != e.n || e.status.State == Connecting && !isBare
	var err error
	if !isBusy {
		// Before anything else: whatever comes now, the next try is a day later.
		e.memory.Look = h.At.Add(day)
		if err = e.memory.save(); err == nil && h.On {
			e.status.State = Connecting
		}
	}
	e.mu.Unlock()
	if isBusy {
		return errNotNow
	}
	if err != nil {
		return err
	}
	guard, tell, err := e.updates.leave()
	if err != nil {
		return err
	}
	defer func() { // only where this program is still there
		_ = tell.Close()
		_ = guard.Process.Kill()
		_ = guard.Wait()
		_ = os.Remove(e.updates.note())
	}()
	h.Guard = guard.Process.Pid
	if h.On {
		if h.Rules, err = e.sys.(renewed).shut(); err != nil {
			return err
		}
	}
	b, err := json.Marshal(h)
	if err != nil {
		return err
	}
	if err := write(e.updates.note(), b); err != nil {
		return err
	}
	// From here on nobody can say anything to this program any more.
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.wish.n != e.n {
		return errNotNow
	}
	e.log.Printf("%s: %s takes over", h.From, h.To)
	if _, err := tell.Write(b); err != nil {
		return err
	}
	if err := tell.Close(); err != nil {
		return err
	}
	return syscall.Exec(h.Program, os.Args, os.Environ())
}

// leave starts the guard. It waits until it hears of the hand-over, and ends when nobody tells it.
func (u *updates) leave() (*exec.Cmd, io.WriteCloser, error) {
	guard := exec.Command(u.places.program, "guard", strconv.Itoa(os.Getpid()))
	guard.Stderr = os.Stderr
	tell, err := guard.StdinPipe()
	if err != nil {
		return nil, nil, err
	}
	return guard, tell, guard.Start()
}

// watch is the guard. The new version works when it answers, and when the VPN is on again if it was: somebody may have
// switched it off meanwhile. Otherwise the guard ends it the hard way, so that the firewall stays as it is, and the system
// starts the old one.
func watch(in io.Reader, parent int, c Client, program string, trust, steady, proven time.Duration) error {
	var h handover
	if err := json.NewDecoder(in).Decode(&h); err != nil {
		return err
	}
	works := func() bool {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		s, err := c.Status(ctx)
		return err == nil && s.Version == h.To && (!h.On || s.State == On || s.State == Off)
	}
	begun := time.Now()
	since := begun
	hasWorked := false
	// Without its parent there is nothing to decide: the system has started the old one already.
	for ; os.Getppid() == parent; time.Sleep(min(500*time.Millisecond, steady/4)) {
		now := time.Now()
		switch {
		case hasWorked: // from here on another network or a person may change what it says
			if now.Sub(begun) < proven {
				continue
			}
			if err := os.Rename(h.Program, program); err != nil {
				return errors.Join(err, kill(parent))
			}
			return nil
		case !works():
			since = time.Now()
			if now.Sub(begun) > trust {
				return kill(parent)
			}
		case now.Sub(since) > steady:
			hasWorked = true
		}
	}
	return nil
}

func kill(process int) error {
	p, err := os.FindProcess(process)
	if err != nil {
		return err
	}
	return p.Kill()
}

// keepUp finishes the hand-over that this run is a part of, and then looks for the next version.
func (e *Engine) keepUp(ctx context.Context) {
	u, b := e.updates, e.before
	switch {
	case b == nil:
	case b.To != e.status.Version:
		e.log.Printf("%s did not work here, so %s goes on. The next try is in a day", b.To, e.status.Version)
	default:
		// The guard is a child of this process since before this was its program.
		if guard, err := os.FindProcess(b.Guard); err == nil {
			_, _ = guard.Wait()
		}
		if !u.isInPlace(e.mine) {
			e.log.Printf("%s has not come to its place, so %s goes on", b.To, b.From)
			os.Exit(1)
		}
		e.log.Printf("%s has taken over from %s", b.To, b.From)
		e.lookIn(u.pace)
	}
	if own, isOne := releaseOf(e.status.Version); e.isOpen && isOne {
		if err := u.settle(own); err != nil {
			e.log.Print("beside the program: ", err)
		}
		u.clear()
	}
	e.renew(ctx)
}
