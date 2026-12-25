package android

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/iogrid/iogrid/demo-device/internal/command"
)

// adb has no password in this phone: whoever reaches it rules Android, and from there the machine is one step away. So no app may reach
// it, and none may reach any other service of the machine (ADR 0007, section 2). It is closed in three places, and then it is tried
// from the place of an app.
//
//   - in the network of the phone: nothing goes to adb from the phone itself, whichever of its own addresses is asked;
//   - at the machine: it answers the phone when the machine has begun, and takes nothing that the phone begins;
//   - past the network: the container cannot make a socket from machine to machine (noVsock).

const (
	chain  = "IOGRID_PHONE"
	bridge = "docker0" // the machine's end of the phone's cable
	cable  = "eth0"    // the phone's own
)

func (p *Phone) close(ctx context.Context) error {
	if net.ParseIP(p.address) == nil {
		return errors.New("the phone has no address")
	}
	atMachine := rules("-s "+p.address+" -m conntrack --ctstate ESTABLISHED,RELATED -j ACCEPT", "-s "+p.address+" -j REJECT")
	if err := filter(ctx, atMachine, "iptables"); err != nil {
		return err
	}
	// The phone is given no address of IPv6. Two ends of one cable can speak it all the same.
	if err := filter(ctx, rules("-i "+bridge+" -j REJECT"), "ip6tables"); err != nil {
		p.Log("no rule for IPv6 at the machine: %v", err)
	}
	inPhone := rules("-i lo -p tcp -m tcp --dport " + port + " -j REJECT --reject-with tcp-reset")
	there := []string{"nsenter", "--target", strconv.Itoa(p.pid), "--net"}
	if err := filter(ctx, inPhone, append(there, "iptables")...); err != nil {
		return err
	}
	if err := filter(ctx, inPhone, append(there, "ip6tables")...); err != nil {
		// A machine may have no IPv6. If it has, the proof finds out what this means.
		p.Log("no rule for IPv6 in the phone: %v", err)
	}
	return nil
}

// opens takes the rules at the machine away: the next container with this address is not the phone.
func opens(ctx context.Context) {
	for _, program := range []string{"iptables", "ip6tables"} {
		_, _ = command.Run(ctx, time.Minute, rules(), "sudo", "-n", program+"-restore", "--wait", "20", "--noflush")
	}
}

func rules(all ...string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "*filter\n:%s - [0:0]\n", chain) // makes it, or empties it
	for _, rule := range all {
		fmt.Fprintf(&b, "-A %s %s\n", chain, rule)
	}
	b.WriteString("COMMIT\n")
	return b.String()
}

// filter lays our chain in front of all that comes in. A second time it changes nothing.
func filter(ctx context.Context, rules string, program ...string) error {
	tables := func(stdin, suffix string, args ...string) error {
		all := slices.Concat([]string{"-n"}, program[:len(program)-1], []string{program[len(program)-1] + suffix, "--wait", "20"}, args)
		_, err := command.Run(ctx, time.Minute, stdin, "sudo", all...)
		return err
	}
	if err := tables(rules, "-restore", "--noflush"); err != nil {
		return err
	}
	if tables("", "", "--check", "INPUT", "--jump", chain) == nil {
		return nil
	}
	return tables("", "", "--insert", "INPUT", "1", "--jump", chain)
}

// proof tries it from the place of an app: as a user of an app, in the phone's own container. The answer counts only when the
// same program reaches something that is open, and when adb is there to be reached.
func (p *Phone) proof(ctx context.Context) error {
	services, err := listening("/proc/net/tcp", "/proc/net/tcp6")
	if err != nil {
		return err
	}
	addresses, err := machine()
	if err != nil {
		return err
	}
	targets := []string{"127.0.0.1:" + port, "[::1]:" + port, net.JoinHostPort(p.address, port)}
	for _, address := range addresses {
		for _, service := range services {
			targets = append(targets, net.JoinHostPort(address, strconv.Itoa(service)))
		}
	}
	from := time.Now()
	said, err := docker(ctx, time.Minute, append([]string{"exec", "--user", "19999:19999", name, reachInside}, targets...)...)
	if err != nil {
		return err
	}
	open, err := verdict(said, len(targets))
	if err != nil {
		return err
	}
	if len(open) > 0 {
		return fmt.Errorf("an app reaches %s", strings.Join(open, ", "))
	}
	p.Log("no app reaches adb or a service of this machine, %d places tried: %.1f s", len(targets), time.Since(from).Seconds())
	return nil
}

// verdict reads what our program says: one line for each place, and two for itself.
func verdict(said string, places int) (open []string, err error) {
	works, shut := false, 0
	for line := range strings.Lines(said) {
		what, which, _ := strings.Cut(strings.TrimSpace(line), " ")
		switch what {
		case "works":
			works = true
		case "open":
			open = append(open, which)
		case "shut":
			shut++
		}
	}
	// The places, and the two that every phone is asked about: the socket past the network, and being root.
	if !works || shut+len(open) != places+2 {
		return nil, errors.New("the proof itself did not work")
	}
	return open, nil
}

// listening gives the ports on which somebody listens at this machine.
func listening(files ...string) ([]int, error) {
	var all []int
	for _, file := range files {
		f, err := os.Open(file)
		if errors.Is(err, os.ErrNotExist) {
			continue // no IPv6
		}
		if err != nil {
			return nil, err
		}
		for lines := bufio.NewScanner(f); lines.Scan(); {
			words := strings.Fields(lines.Text())
			const listens = "0A"
			if len(words) < 4 || words[3] != listens {
				continue
			}
			_, digits, _ := strings.Cut(words[1], ":")
			if n, err := strconv.ParseUint(digits, 16, 16); err == nil && !slices.Contains(all, int(n)) {
				all = append(all, int(n))
			}
		}
		_ = f.Close()
	}
	slices.Sort(all)
	return all, nil
}

// machine gives the addresses under which the phone could ask this machine. Another one in tests.
var machine = func() ([]string, error) {
	addresses, err := net.InterfaceAddrs()
	var all []string
	for _, a := range addresses {
		ip, _, err := net.ParseCIDR(a.String())
		switch {
		case err != nil || ip.IsLoopback():
		case ip.IsLinkLocalUnicast() && ip.To4() == nil:
			all = append(all, ip.String()+"%"+cable)
		default:
			all = append(all, ip.String())
		}
	}
	return all, err
}
