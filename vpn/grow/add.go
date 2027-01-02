//go:build unix

package grow

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/iogrid/iogrid/vpn/computer"
	"github.com/iogrid/iogrid/vpn/earn"
)

// alone lets one run at a time change something. The kernel opens it again however this one ends.
func (m *Mac) alone() (open func(), err error) {
	if err := os.MkdirAll(m.at(Folder), 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(m.at(lock), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil { //nolint:gosec // a small number
		return nil, errors.Join(earn.Busy, f.Close())
	}
	to, err := os.OpenFile(m.at(notes), os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, errors.Join(err, f.Close())
	}
	m.log = log.New(to, "", log.LstdFlags|log.LUTC)
	return func() { _ = errors.Join(to.Close(), f.Close()) }, nil
}

// Add brings the whole ioGrid to a Mac that has the VPN alone. It switches nothing on, and the VPN stays as it is. It runs as
// root and takes nothing from who has called it: which package it is stands in this program.
func (m *Mac) Add(ctx context.Context) (err error) {
	open, err := m.alone()
	if err != nil {
		return err
	}
	defer open()
	defer func() {
		if err == nil {
			m.tell(Work{Step: earn.Done})
			return
		}
		m.log.Print("it ends: ", err)
		no := Refusal(err)
		m.tell(Work{Error: no.Code, Words: no.Words})
	}()
	m.tell(Work{Step: earn.Fetching})
	// What answers is there and well. What does not answer although it is there is put right by the same package.
	if _, err := m.Daemon.Modules(ctx); err == nil && m.isInstalled() {
		return nil
	}
	if m.isNewer(ctx) {
		return fmt.Errorf("%w The whole ioGrid here is newer than this program, and does not answer", earn.Broken)
	}
	return m.install(ctx)
}

// isNewer: an older package over a newer one could not read its settings any more.
func (m *Mac) isNewer(ctx context.Context) bool {
	return computer.IsNewer(m.version(ctx, program), m.Own)
}

// version is what an iogridd on this Mac says of itself. What somebody else can have put there is not started to ask it. The
// installer says then whose the folder has to be.
func (m *Mac) version(ctx context.Context, its string) string {
	if !m.isThere(its) || m.foreign(its) != "" {
		return ""
	}
	var said string
	_ = m.Run(ctx, func(line string) { said += line + "\n" }, m.at(its), "version")
	if words := strings.Fields(said); len(words) > 1 && words[0] == "iogridd" {
		return words[1]
	}
	return ""
}

func (m *Mac) install(ctx context.Context) (err error) {
	last := int64(-1)
	file, err := m.Whole.Fetch(ctx, func(share float64) {
		if done := int64(share * 100); done != last {
			last = done
			m.tell(Work{Step: earn.Fetching, Done: done * PackageBytes / 100, Of: PackageBytes})
		}
	})
	defer func() {
		if e := m.Whole.Forget(); e != nil {
			m.log.Print("what was fetched is still there: ", e)
		}
	}()
	switch {
	case errors.Is(err, computer.ErrNotSigned):
		return errors.Join(earn.NotSigned, err)
	case errors.Is(err, computer.ErrNoRoom):
		return errors.Join(earn.NoRoom, err)
	case errors.Is(err, computer.ErrOffline):
		return errors.Join(earn.Offline, err)
	case err != nil:
		return err
	}

	// From here on nobody breaks it off: Apple's installer would go on without us.
	ctx = context.WithoutCancel(ctx)
	if err := os.Remove(m.at(why)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	m.tell(Work{Step: earn.Installing, Of: 100})
	last = 0
	err = m.Run(ctx, func(line string) {
		m.log.Print(line)
		said, isOne := strings.CutPrefix(line, "installer:")
		if !isOne {
			return
		}
		if strings.Contains(said, "Waiting for other") {
			m.tell(Work{Step: earn.Waiting})
			return
		}
		share, err := strconv.ParseFloat(strings.TrimPrefix(said, "%"), 64)
		if done := int64(share); err == nil && done > last && done <= 100 {
			last = done
			m.tell(Work{Step: earn.Installing, Done: done, Of: 100})
		}
	}, "/usr/sbin/installer", "-verboseR", "-pkg", file, "-target", "/")
	if err != nil {
		text, _ := os.ReadFile(m.at(why))
		return errors.Join(No{earn.Broken, strings.TrimSpace(string(text))}, err)
	}

	m.tell(Work{Step: earn.Starting})
	if !m.isInstalled() {
		return fmt.Errorf("the package is there, and brings no service: %w", earn.Broken)
	}
	_, err = m.settled(ctx)
	return err
}

// Order does one command of macOS. It gets nothing of the surroundings of who has called us, and whoever ends that one does
// not end this.
func Order(ctx context.Context, heard func(line string), command ...string) error {
	c := exec.CommandContext(ctx, command[0], command[1:]...) //nolint:gosec // all words are ours
	c.Dir, c.Env = "/", []string{"LC_ALL=C", "PATH=/usr/bin:/bin:/usr/sbin:/sbin", "HOME=/var/root"}
	c.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	c.WaitDelay = 10 * time.Second
	said, err := c.StdoutPipe()
	if err != nil {
		return err
	}
	c.Stderr = c.Stdout
	if err := c.Start(); err != nil {
		return err
	}
	lines := bufio.NewScanner(said)
	for lines.Scan() {
		if line := strings.TrimSpace(lines.Text()); line != "" && heard != nil {
			heard(line)
		}
	}
	// The scanner gives up at a line that is too long. Whoever is not read any more waits for ever.
	_, _ = io.Copy(io.Discard, said)
	return c.Wait()
}
