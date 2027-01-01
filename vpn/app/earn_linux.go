package app

import (
	"bufio"
	"encoding/json"
	"log"
	"os"
	"os/exec"
	"slices"
	"strings"
	"syscall"

	"github.com/iogrid/iogrid/vpn/earn"
)

// asks is how the system asks for the administrator, and who it is asked for (installer/linux/vpn/org.iogrid.vpn.earn.policy).
var asks = []string{"/usr/bin/pkexec", "--disable-internal-agent", "/usr/bin/iogrid-vpn", "earn"}

func earning() *Earning {
	return &Earning{Daemon: earn.Daemon{Socket: earn.Socket}, Here: earn.Here, Open: earn.Open, Parts: earn.Parts, IsReady: earn.IsReady, IsAwaited: earn.IsAwaited,
		IsRemovable: earn.IsRemovable, Off: earn.Off, Change: asAdministrator, Browse: browse}
}

func asAdministrator(words []string, tell func(earn.Step)) error {
	line := append(append(slices.Clone(asks), words...), "--lines")
	c := exec.Command(line[0], line[1:]...) //nolint:gosec // words from the list of the package earn
	// pkexec refuses a person whose shell is not in /etc/shells. We need none.
	c.Env = slices.DeleteFunc(os.Environ(), func(one string) bool { return strings.HasPrefix(one, "SHELL=") })
	c.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	var said strings.Builder
	c.Stderr = &said
	out, err := c.StdoutPipe()
	if err != nil {
		return err
	}
	if c.Start() != nil {
		return earn.NoDialog
	}
	var last earn.Step
	for lines := bufio.NewScanner(out); lines.Scan(); {
		var s earn.Step
		if json.Unmarshal(lines.Bytes(), &s) != nil {
			continue
		}
		if last = s; s.Step != "" && s.Step != earn.Done {
			tell(s)
		}
	}
	err = c.Wait()
	if last.Error == "" && last.Step == earn.Done && err == nil {
		return nil
	}
	log.Print(strings.Join(line, " "), ": ", err, "\n", said.String())
	switch code := c.ProcessState.ExitCode(); { // those above 125 are pkexec's own
	case last.Error != "":
		return last.Error
	case code == 126:
		return errDismissed
	case code == 127 && strings.Contains(said.String(), "No authentication agent"):
		return earn.NoDialog
	case code == 127:
		return earn.NotAllowed
	}
	return earn.Broken
}
