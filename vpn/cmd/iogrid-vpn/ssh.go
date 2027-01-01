package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/iogrid/iogrid/vpn/computer"
)

var errNotAgreed = errors.New("nothing has changed. To switch it on without this question: iogrid-vpn on --yes")

// agree asks whoever would cut their own connection to this computer. Without an answer it stays as it is.
func agree(ctx context.Context, c computer.Client, proc string, in io.Reader, out io.Writer) error {
	if !isFromAfar(proc) {
		return nil
	}
	// When it is on already, there is nothing left to lose. What is wrong with the service is said by who asks it next.
	if s, err := c.Status(ctx); err != nil || s.State != computer.Off && s.State != computer.Failed {
		return nil
	}
	_, _ = fmt.Fprint(out, "When the VPN goes on, this connection over ssh ends, and you reach this computer again only from its own network "+
		"or after it has restarted.\nSwitch it on? [y/N] ")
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

// isFromAfar: this command was given over ssh, by somebody whose connection goes into the tunnel too.
func isFromAfar(proc string) bool {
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
