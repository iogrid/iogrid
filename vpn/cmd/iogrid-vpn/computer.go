package main

import (
	"bufio"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"runtime"
	"strings"
	"time"

	"github.com/iogrid/iogrid/vpn/account"
	"github.com/iogrid/iogrid/vpn/computer"
)

// version is set when it is built: -ldflags "-X main.version=...".
var version = "dev"

// isThere is set in the container of the VPN (docs/adr/0037-the-vpn-as-a-container.md).
const isThere = "IOGRID_VPN_CONTAINER"

var computerUsage = `
  iogrid-vpn on [place] [--yes]
                               everything of this computer goes out at another one of ioGrid. A country is a
                               place too: iogrid-vpn on de. When somebody is here over ssh it asks first,
                               because that connection ends; with --yes it does not
  iogrid-vpn off
  iogrid-vpn status [--json]
  iogrid-vpn places [--json]
` + people() + `  iogrid-vpn version

` + installing + ` uninstall [--forget]
                               takes it away again. Was a month paid on this computer before there were
                               accounts, its number stays for the next time; --forget takes that away too`

// isContained: nobody sits there who could sign in. It has a number, and a month can be paid on that.
func isContained() bool { return os.Getenv(isThere) != "" }

// hasSignIn: on a Mac the app does it.
func hasSignIn() bool { return !isContained() && runtime.GOOS != "darwin" }

func people() string {
	if hasSignIn() {
		return `  iogrid-vpn sign-in           asks for your email, and then for the code from the mail
  iogrid-vpn sign-out
`
	}
	if !isContained() {
		return ""
	}
	return `  iogrid-vpn month             uses a month that another device has paid: it asks for the code
  iogrid-vpn month-off [device]
                               takes this computer off that month, or another device
`
}

// orders are for the installer of a system, and no usage names them.
var orders = map[string]func(args []string) error{}

// client asks the service of this computer, or of this container.
func client() computer.Client {
	return computer.Client{Socket: cmp.Or(os.Getenv("IOGRID_VPN_SOCKET"), computer.Socket)}
}

// whole are the commands for the VPN of the whole computer. They ask its service; only "serve" is the service itself.
func whole(ctx context.Context, args []string, out io.Writer) (isOne bool, err error) {
	if do, ok := orders[args[0]]; ok {
		return true, do(args[1:])
	}
	if strings.HasPrefix(args[0], "month") && !isContained() || strings.HasPrefix(args[0], "sign-") && !hasSignIn() {
		return false, nil
	}
	flags := flag.NewFlagSet(args[0], flag.ContinueOnError)
	c := client()
	isJSON, forget, isOff, isYes := false, false, false, false
	switch args[0] {
	case "status", "places":
		flags.BoolVar(&isJSON, "json", false, "for programs (docs/contracts/vpn-computer-v1.md)")
	case "uninstall":
		flags.BoolVar(&forget, "forget", false, "also the number of this computer, and with it a month that was paid on it")
	case "put-back": // for what starts the service, after it has ended
		flags.BoolVar(&isOff, "off", false, "and the next service does not go on")
	case "on":
		flags.BoolVar(&isYes, "yes", false, "do not ask, also over ssh")
	case "off", "sign-in", "sign-out", "month", "month-off", "version", "install":
	case "guard": // the service starts it when it hands over to its next version
		if err := flags.Parse(args[1:]); err != nil {
			return true, err
		}
		return true, computer.Guard(os.Stdin, flags.Arg(0))
	case "container":
		return true, container(ctx, args)
	case "serve":
		// For a trial. The service that is installed uses none of them.
		server := flags.String("server", "https://api.iogrid.org", "the address of the service")
		folder := flags.String("folder", computer.Folder, "where it keeps the number of this computer")
		if err := flags.Parse(args[1:]); err != nil {
			return true, err
		}
		return true, computer.AsService(ctx, func(ctx context.Context, to *os.File) error { return serve(ctx, *server, *folder, to) })
	default:
		return false, nil
	}
	which, err := parse(flags, args[1:], args[0] == "on" || args[0] == "month-off")
	if err != nil {
		return true, err
	}
	switch args[0] {
	case "on":
		if !isYes {
			if err := agree(ctx, c, signs{"/proc", loginctl}, os.Stdin, os.Stderr); err != nil {
				return true, err
			}
		}
		if hasSignIn() {
			if err := settle(ctx, c); err != nil {
				return true, err
			}
		}
		return true, on(ctx, c, which, out)
	case "sign-in", "sign-out":
		a, err := account.Mine(c)
		if err != nil {
			return true, err
		}
		if args[0] == "sign-out" {
			return true, signOut(ctx, a, out)
		}
		return true, signIn(ctx, a, os.Stdin, out)
	case "off":
		return true, off(ctx, c, out)
	case "status":
		s, err := c.Status(ctx)
		if err != nil {
			return true, err
		}
		if isJSON {
			return true, json.NewEncoder(out).Encode(s)
		}
		return true, say(out, sentenceOf(s))
	case "places":
		all, err := c.Places(ctx)
		if err != nil {
			return true, err
		}
		if isJSON {
			return true, json.NewEncoder(out).Encode(all)
		}
		for _, p := range all.Places {
			if err := say(out, fmt.Sprintf("%-20s %s", p.ID, computer.Name(p.ID))); err != nil {
				return true, err
			}
		}
		return true, nil
	case "month":
		// Not behind the command: there every account of this computer could read it.
		if err := say(out, "The code of the month:"); err != nil {
			return true, err
		}
		code, err := bufio.NewReader(io.LimitReader(os.Stdin, 200)).ReadString('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return true, err
		}
		if code = strings.TrimSpace(code); code == "" {
			return true, computer.NoMonth
		}
		return true, month(ctx, c, code, out)
	case "month-off":
		s, err := c.MonthOff(ctx, which)
		if err != nil {
			return true, err
		}
		if which != "" {
			return true, say(out, "That device is off the month.")
		}
		return true, say(out, here(s, "This computer is off the month.")+"\n"+paidOf(s))
	case "version":
		return true, say(out, version)
	case "install":
		return true, computer.Install()
	case "put-back":
		return true, computer.PutBack(isOff)
	default:
		return true, computer.Uninstall(forget, func() { takeOut(out) })
	}
}

func serve(ctx context.Context, server, folder string, to *os.File) error {
	l, err := computer.NewLog(to)
	if err != nil {
		return err
	}
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	e, err := engine(ctx, server, folder, l)
	if err != nil {
		return err
	}
	ended := make(chan error, 1)
	go func() {
		ended <- e.Serve(ctx, client().Socket)
		stop() // without the socket nobody could switch it off
	}()
	e.Run(ctx)
	stop()
	err = <-ended
	e.Close()
	return err
}

// parse reads the flags, and which place or which device where one may stand: before them or after them. It can be empty,
// as a script hands it on that has none.
func parse(flags *flag.FlagSet, args []string, hasOne bool) (which string, err error) {
	if err := flags.Parse(args); err != nil {
		return "", err
	}
	if hasOne && flags.NArg() > 0 {
		which = flags.Arg(0)
		if err := flags.Parse(flags.Args()[1:]); err != nil {
			return "", err
		}
	}
	if flags.NArg() > 0 {
		return "", errors.New(usage)
	}
	return which, nil
}

// patience is for a try that says nothing new.
const patience = 20 * time.Second

// isBare: it is wanted, and for now this computer is on its own connection, or a container has none.
func isBare(s computer.Status) bool {
	return s.State == computer.Connecting && s.Since == "" && s.Reason != ""
}

// on waits until it is on, or has not worked.
func on(ctx context.Context, c computer.Client, place string, out io.Writer) error {
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	s, err := c.On(ctx, place)
	// Where it has been waiting already, the first answers still say why, and the next try has only begun.
	why, old, begun := computer.NoAnswer, s.Reason, time.Now()
	for ; err == nil; s, err = c.Status(ctx) {
		if s.Reason != "" {
			why = s.Reason
		}
		switch {
		case s.State == computer.On && s.IsAt(place) && s.Reason == "":
			return say(out, sentenceOf(s))
		case s.State == computer.On:
			return fmt.Errorf("%w It stays on in %s.", why, computer.Name(s.Place))
		case s.State == computer.Failed, s.State == computer.Off:
			return toDo(why)
		case isBare(s) && (s.Reason != old || time.Since(begun) > patience):
			if s.Closed {
				return errors.New(sentenceOf(s))
			}
			if why == computer.SignIn {
				return why
			}
			return fmt.Errorf("%w The VPN goes on trying until you switch it off. This computer is on its own connection until then.", why)
		}
		if wait(ctx) != nil {
			return why
		}
	}
	return err
}

func off(ctx context.Context, c computer.Client, out io.Writer) error {
	s, err := c.Off(ctx)
	for ; err == nil && s.State != computer.Off; s, err = c.Status(ctx) {
		if s.State == computer.Failed {
			return s.Reason // the network could not be put back
		}
		if err := wait(ctx); err != nil {
			return err
		}
	}
	if err != nil {
		return err
	}
	return say(out, here(s, "Off. This computer is on its own connection."))
}

func month(ctx context.Context, c computer.Client, code string, out io.Writer) error {
	s, err := c.Month(ctx, code)
	var no computer.Refusal
	if errors.As(err, &no) && len(no.Devices) > 0 {
		for _, d := range no.Devices {
			if err := say(out, fmt.Sprintf("%-18s %s", d.ID, d.Kind)); err != nil {
				return err
			}
		}
		return fmt.Errorf("%w\n  iogrid-vpn month-off <device>", err)
	}
	if err != nil {
		return err
	}
	return say(out, paidOf(s))
}

// paidUntil is the last day of a paid month, or "".
func paidUntil(s computer.Status) string {
	until, err := time.Parse(time.RFC3339, s.PaidUntil)
	if err != nil {
		return ""
	}
	return until.Add(-time.Second).Format("2 January")
}

// paidOf says what this container has.
func paidOf(s computer.Status) string {
	day := paidUntil(s)
	if day == "" {
		left := max(s.Free, s.Used) - s.Used
		return fmt.Sprintf("Free this month: %.2f of %.0f GB left.", float64(left)/(1<<30), float64(s.Free)/(1<<30))
	}
	line := "No limit. Paid until " + day + "."
	if s.Devices > 0 {
		line += fmt.Sprintf(" %d of 5 devices.", s.Devices)
	}
	return line
}

func wait(ctx context.Context) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(200 * time.Millisecond):
		return nil
	}
}

func say(out io.Writer, line string) error {
	_, err := fmt.Fprintln(out, line)
	return err
}

// inContainer: there is no internet there without the VPN, and nobody sits at it.
var inContainer = strings.NewReplacer(
	"Off. This computer is on its own connection.", "Off. The containers here have no internet until you switch it on.",
	"Not protected now. This computer is on its own connection, and the VPN goes on trying.", "Not connected now. The containers here have no internet, and the VPN goes on trying.",
	"This computer goes out in", "The containers here go out in",
	"nothing leaves this one past the VPN", "nothing gets out of the containers here",
	"You are not protected until then. After that the VPN goes on by itself.", "Do that at a computer that is in it. After that the VPN goes on by itself.",
	"restart the computer", "restart the container",
	"This computer is off the month", "This container is off the month",
	"This computer was taken off", "This container was taken off",
)

// here says a sentence as it is true where the service runs.
func here(s computer.Status, line string) string {
	if s.Closed {
		return inContainer.Replace(line)
	}
	return line
}

func sentenceOf(s computer.Status) string {
	line := "Off. This computer is on its own connection."
	switch s.State {
	case computer.On:
		line = "On. This computer goes out in " + computer.Name(s.Place) + "."
	case computer.Connecting:
		line = "Connecting."
		if s.Since != "" {
			line = "Looking for another computer. Until then nothing leaves this one past the VPN."
		} else if isBare(s) {
			line = "Not protected now. This computer is on its own connection, and the VPN goes on trying."
		}
	}
	if s.Reason != "" {
		line += "\n" + toDo(s.Reason).Error()
	}
	if s.Closed && s.Free > 0 {
		line += "\n" + paidOf(s)
	} else if day := paidUntil(s); day != "" {
		line += "\nPaid until " + day + "."
	}
	if left := balanceOf(s.Available); left != "" {
		line += "\n" + left
	}
	if s.MonthReason != "" {
		line += "\n" + s.MonthReason.Error()
	}
	return here(s, line)
}
