package main

import (
	"bufio"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/iogrid/iogrid/vpn/computer"
)

var errNotAgreed = errors.New("nothing has changed. To switch it on without this question: iogrid-vpn on --yes")

// signs are where one sees who is connected to this computer.
type signs struct {
	proc     string
	sessions func(context.Context) string // as loginctl writes them
}

// agree asks where the VPN would cut somebody's connection to this computer, mostly the own one. Without an answer it stays
// as it is.
func agree(ctx context.Context, c computer.Client, s signs, in io.Reader, out io.Writer) error {
	if !s.isFromAfar(ctx) {
		return nil
	}
	// When it is on already, there is nothing left to lose. What is wrong with the service is said by who asks it next.
	if s, err := c.Status(ctx); err != nil || s.State != computer.Off && s.State != computer.Failed {
		return nil
	}
	_, _ = fmt.Fprint(out, "Somebody is on this computer over ssh, from outside its own network. That may be you. When the VPN goes on, this "+
		"connection ends, and the computer can be reached again only from its own network or after it has restarted.\nSwitch it on? [y/N] ")
	said := make(chan string, 1)
	go func() {
		line, _ := bufio.NewReader(in).ReadString('\n')
		said <- strings.ToLower(strings.TrimSpace(line))
	}()
	select {
	case <-ctx.Done():
	case line := <-said:
		if line == "y" || line == "yes" {
			return nil
		}
	}
	return errNotAgreed
}

// isFromAfar: somebody is here over ssh, and their connection would go into the tunnel too. What a shell knows of itself can
// be old: one in tmux was there before its person came back from elsewhere. So it counts as well who is connected now. That
// may be somebody else, and then it asks once too often.
func (s signs) isFromAfar(ctx context.Context) bool {
	return hasShellFromAfar(s.proc) || hasConnection(s.proc) || hasSession(s.sessions(ctx))
}

// hasShellFromAfar: this command itself was given over ssh.
func hasShellFromAfar(proc string) bool {
	who := os.Getenv("SSH_CONNECTION") // "<address of the other one> <port> <address of this one> <port>"
	// sudo and su keep it from what they start, and have it themselves.
	for pid := os.Getppid(); who == "" && pid > 1; pid = parentOf(proc, pid) {
		text, _ := os.ReadFile(filepath.Join(proc, strconv.Itoa(pid), "environ"))
		for _, one := range strings.Split(string(text), "\x00") {
			if value, isIt := strings.CutPrefix(one, "SSH_CONNECTION="); isIt {
				who = value
			}
		}
	}
	address, _, _ := strings.Cut(who, " ")
	ip, err := netip.ParseAddr(address)
	return err == nil && !computer.IsNear(ip)
}

// hasConnection: one from afar stands at the port of ssh. The lines are "0: <this end> <the other end> 01 ...", 01 for one
// that stands, and an end is "0100007F:0016".
func hasConnection(proc string) bool {
	for _, table := range []string{"net/tcp", "net/tcp6"} {
		text, _ := os.ReadFile(filepath.Join(proc, table))
		for _, line := range strings.Split(string(text), "\n") {
			p := strings.Fields(line)
			if len(p) < 4 || p[3] != "01" || !strings.HasSuffix(p[1], ":0016") {
				continue
			}
			address, _, _ := strings.Cut(p[2], ":")
			b, _ := hex.DecodeString(address)
			for i := 0; i+4 <= len(b); i += 4 {
				slices.Reverse(b[i : i+4]) // it writes numbers of 32 bits, and our processors begin with the small end
			}
			if ip, _ := netip.AddrFromSlice(b); !computer.IsNear(ip) {
				return true
			}
		}
	}
	return false
}

// hasSession: somebody from afar is signed in, also where ssh has another port.
func hasSession(all string) bool {
	return slices.ContainsFunc(strings.Split(all, "\n\n"), func(one string) bool {
		lines := strings.Split(one, "\n")
		if !slices.Contains(lines, "Remote=yes") || slices.Contains(lines, "State=closing") { // that one has gone, and left a program
			return false
		}
		return !slices.ContainsFunc(lines, func(line string) bool {
			address, _ := strings.CutPrefix(line, "RemoteHost=")
			ip, err := netip.ParseAddr(address)
			return err == nil && computer.IsNear(ip)
		})
	})
}

// loginctl has the sessions of this computer, or "" where there is no such program.
func loginctl(ctx context.Context) string {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	list, _ := exec.CommandContext(ctx, "loginctl", "list-sessions", "--no-legend", "--no-pager").Output()
	line := []string{"show-session", "--no-pager", "--property=Remote", "--property=RemoteHost", "--property=State", "--"}
	none := len(line)
	for _, one := range strings.Split(string(list), "\n") {
		if words := strings.Fields(one); len(words) > 0 {
			line = append(line, words[0])
		}
	}
	if len(line) == none {
		return "" // without a name it would speak of itself
	}
	all, _ := exec.CommandContext(ctx, "loginctl", line...).Output() //nolint:gosec // names from loginctl itself
	return string(all)
}

// parentOf reads "<pid> (<name>) <state> <parent> ...", where the name may have anything in it. 0 where there is no /proc.
func parentOf(proc string, pid int) int {
	text, _ := os.ReadFile(filepath.Join(proc, strconv.Itoa(pid), "stat"))
	words := strings.Fields(string(text[strings.LastIndexByte(string(text), ')')+1:]))
	if len(words) < 2 {
		return 0
	}
	parent, _ := strconv.Atoi(words[1])
	return parent
}
