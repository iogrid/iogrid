package main

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"os/user"
	"strconv"
	"syscall"
	"time"

	"github.com/iogrid/iogrid/vpn/account"
	"github.com/iogrid/iogrid/vpn/computer"
)

// Before the VPN is taken away this computer leaves the account of whoever has signed in here. Only their own sign-in can do
// that, and it lies in their home. So root starts this program once more as that person, with nothing of root's.

func init() {
	orders["take-out"] = func([]string) error { // the package says it
		takeOut(os.Stdout)
		return nil
	}
	orders["take-out-mine"] = func(args []string) error {
		if len(args) != 1 {
			return errors.New(usage)
		}
		a, err := account.Mine(client())
		if err != nil {
			return err
		}
		return a.TakeOut(context.Background(), args[0])
	}
}

func takeOut(out io.Writer) {
	who, device := computer.Owner()
	if device == "" {
		return // nobody is signed in
	}
	soon, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	_ = off(soon, client(), io.Discard) // then the way to our server is the one of this computer
	cancel()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if asPerson(ctx, who, "take-out-mine", device) != nil {
		_ = say(out, account.StillIn.Error())
	}
}

func asPerson(ctx context.Context, who string, words ...string) error {
	p, err := user.LookupId(who)
	if err != nil {
		return err
	}
	self, err := os.Executable()
	if err != nil {
		return err
	}
	uid, err := strconv.ParseUint(p.Uid, 10, 32)
	gid, err2 := strconv.ParseUint(p.Gid, 10, 32)
	if err := errors.Join(err, err2); err != nil {
		return err
	}
	c := exec.CommandContext(ctx, self, words...)
	c.Dir, c.Env = "/", []string{"HOME=" + p.HomeDir}
	for _, name := range []string{"IOGRID_VPN_SERVER", "IOGRID_VPN_SOCKET"} { // of a trial
		if value := os.Getenv(name); value != "" {
			c.Env = append(c.Env, name+"="+value)
		}
	}
	// A session of its own: without that the person could type into the terminal of root through it.
	c.SysProcAttr = &syscall.SysProcAttr{Credential: &syscall.Credential{Uid: uint32(uid), Gid: uint32(gid)}, Setsid: true}
	return c.Run()
}
