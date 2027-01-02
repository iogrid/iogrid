package earn

import (
	"bytes"
	"context"
	"errors"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// packages is the package manager of the system. It fetches, and it proves that what comes is ours. What we say to it names
// two packages of ours and nothing that a caller could choose.
type packages interface {
	// source is the entry that leads to our repository: one that is there, or ours.
	source(s *system) (from source, isOurs bool)
	has(ctx context.Context, s *system, name string) bool
	// isHalf: the program is here, or a half of it. isLeft: that, or only its settings.
	isHalf(ctx context.Context, s *system, name string) bool
	isLeft(ctx context.Context, s *system, name string) bool
	// list asks for our list alone.
	list(ctx context.Context, s *system, from source, b bar) error
	// fetch brings the packages with what they need, and installs nothing.
	fetch(ctx context.Context, s *system, from source, b bar) error
	install(ctx context.Context, s *system, b bar) error
	// remove takes away these and no others: it fails when something else needs one of them.
	remove(ctx context.Context, s *system, gone []string, b bar) error
}

type source struct {
	file string // where it stands
	id   string // its name for dnf
	lay  []file // what has to be put there when it is ours, in this order
}

type file struct {
	to   string
	text []byte
}

// packages is the one that has brought the package iogrid-vpn, or nil. Some systems have both programs.
func (s *system) packages() packages {
	switch {
	case s.isThere("/usr/bin/apt-get") && s.isThere("/var/lib/dpkg/info/iogrid-vpn.list") && s.isThere(came+"/iogrid.sources"):
		return apt{}
	case s.isThere("/usr/bin/dnf") && s.isThere("/usr/bin/rpm") && s.isThere(came+"/iogrid.repo"):
		return dnf{}
	}
	return nil
}

// find looks for an entry with the address of ours. The first word of a line that counts is not "#".
func (s *system) find(address string, where ...string) (file, before string) {
	for _, pattern := range where {
		all, _ := filepath.Glob(s.at(pattern))
		for _, file := range all {
			text, err := os.ReadFile(file)
			if err != nil {
				continue
			}
			at := 0
			for line := range strings.Lines(string(text)) {
				if !strings.HasPrefix(strings.TrimSpace(line), "#") && strings.Contains(line, address) {
					return file, string(text[:at])
				}
				at += len(line)
			}
		}
	}
	return "", ""
}

// after is what stands behind the word at the beginning of a line.
func after(text []byte, word string) string {
	for line := range strings.Lines(string(text)) {
		if value, ok := strings.CutPrefix(line, word); ok {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

// reason is the code for what a package manager has said.
func reason(said string) Problem {
	for _, r := range []struct {
		why   Problem
		signs []string
	}{
		{Busy, []string{"Could not get lock", "is another process using it", "lock was locked by another process", "Unable to lock", "Unable to acquire"}},
		{NotSigned, []string{"is not signed", "NO_PUBKEY", "BADSIG", "signatures couldn't be verified", "signature", "GPG check FAILED", "not trusted", "unauthenticated", "Hash Sum mismatch"}},
		{NoRoom, []string{"enough free space", "No space left", "more space needed", "needed on the"}},
		{NotHere, []string{"unmet dependencies", "nothing provides", "held broken packages"}},
		{Offline, []string{"Could not resolve", "Temporary failure resolving", "Could not connect", "Unable to connect", "Failed to fetch", "timed out", "Cannot download", "Failed to download", "Couldn't resolve", "Curl error"}},
	} {
		if slices.ContainsFunc(r.signs, func(sign string) bool { return strings.Contains(said, sign) }) {
			return r.why
		}
	}
	return Broken
}

func failed(line []string, said string) Problem {
	log.Printf("%s:\n%s", strings.Join(line, " "), said)
	return reason(said)
}

// MARK: apt

type apt struct{}

const aptEntry = "/etc/apt/sources.list.d/iogrid.sources"

func (apt) source(s *system) (source, bool) {
	text, _ := os.ReadFile(s.at(came + "/iogrid.sources")) // it is there: packages
	if address := after(text, "URIs:"); address != "" {
		if file, _ := s.find(address, "/etc/apt/sources.list", "/etc/apt/sources.list.d/*.list", "/etc/apt/sources.list.d/*.sources"); file != "" {
			return source{file: file}, false
		}
	}
	if s.isThere(aptEntry) {
		return source{file: s.at(aptEntry)}, false
	}
	return source{file: s.at(aptEntry), lay: []file{{aptEntry, text}}}, true
}

func (a apt) has(ctx context.Context, s *system, name string) bool {
	return a.state(ctx, s, name) == "installed"
}

func (a apt) isHalf(ctx context.Context, s *system, name string) bool {
	state := a.state(ctx, s, name)
	return state != "" && state != "not-installed" && state != "config-files"
}

func (a apt) isLeft(ctx context.Context, s *system, name string) bool {
	state := a.state(ctx, s, name)
	return state != "" && state != "not-installed"
}

func (apt) state(ctx context.Context, s *system, name string) string {
	said, err := s.run(ctx, nil, "dpkg-query", "-W", "-f", "${db:Status-Status}", name)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(said)
}

func (a apt) list(ctx context.Context, s *system, from source, b bar) error {
	return a.get(ctx, s, b, "update", "-o", "Dir::Etc::sourcelist="+from.file, "-o", "Dir::Etc::sourceparts=-",
		"-o", "APT::Get::List-Cleanup=0", "-o", "APT::Update::Error-Mode=any")
}

func (a apt) fetch(ctx context.Context, s *system, _ source, b bar) error {
	line := append([]string{"install", "--download-only", "--no-remove", "--no-install-recommends"}, names...)
	err := a.get(ctx, s, b, line...)
	if !errors.Is(err, Broken) && !errors.Is(err, NotHere) && !errors.Is(err, Offline) {
		return err
	}
	// What ours need comes from the system's own list, which may be old, or not there on a system that is quite new.
	if a.get(ctx, s, b, "update") != nil {
		return err
	}
	return a.get(ctx, s, b, line...)
}

func (a apt) install(ctx context.Context, s *system, b bar) error {
	return a.get(ctx, s, b, append([]string{"install", "--no-download", "--no-remove", "--no-install-recommends"}, names...)...)
}

// remove asks dpkg itself: apt would take along what needs them. With that word it takes a half one too, which would keep apt
// from everything else.
func (a apt) remove(ctx context.Context, s *system, gone []string, b bar) error {
	return a.do(ctx, s, b, append([]string{"dpkg", "--force-remove-reinstreq", "--purge"}, gone...)...)
}

func (a apt) get(ctx context.Context, s *system, b bar, more ...string) error {
	return a.do(ctx, s, b, append([]string{"apt-get", "-q", "-y", "-o", "APT::Status-Fd=1", "-o", "Dpkg::Use-Pty=0"}, more...)...)
}

// do waits while another program installs something, and finishes first what a fall of the power has left.
func (apt) do(ctx context.Context, s *system, b bar, line ...string) error {
	isRepaired := false
	for end := time.Now().Add(s.others); ; {
		b.at(0)
		said, err := s.run(ctx, func(heard string) {
			if percent, ok := aptPercent(heard); ok {
				b.at(percent)
			}
		}, line...)
		switch {
		case err == nil:
			return nil
		case ctx.Err() != nil:
			return ctx.Err()
		case strings.Contains(said, "dpkg was interrupted") && !isRepaired:
			isRepaired = true
			if said, err := s.run(ctx, nil, "dpkg", "--configure", "-a"); err != nil && reason(said) != Busy {
				return failed([]string{"dpkg --configure -a"}, said)
			}
		case reason(said) == Busy && time.Now().Before(end):
			b.waits()
			if err := s.wait(ctx); err != nil {
				return err
			}
		default:
			return failed(line, said)
		}
	}
}

// aptPercent reads "dlstatus:1:12.5000:Retrieving file 1 of 2" and "pmstatus:iogrid:40.0000:Unpacking iogrid".
func aptPercent(line string) (percent float64, ok bool) {
	for _, kind := range []string{"dlstatus:", "pmstatus:"} {
		if i := strings.Index(line, kind); i >= 0 {
			for _, field := range strings.Split(line[i+len(kind):], ":") {
				if percent, err := strconv.ParseFloat(field, 64); err == nil && strings.Contains(field, ".") {
					return min(max(percent, 0), 100), true
				}
			}
		}
	}
	return 0, false
}

// MARK: dnf

type dnf struct{}

const (
	dnfEntry = "/etc/yum.repos.d/iogrid.repo"
	dnfKey   = "/etc/pki/rpm-gpg/RPM-GPG-KEY-iogrid"
)

func (dnf) source(s *system) (source, bool) {
	text, _ := os.ReadFile(s.at(came + "/iogrid.repo"))
	key, _ := os.ReadFile(s.at(came + "/iogrid.asc"))
	idOf := func(before string) string {
		ids := regexp.MustCompile(`(?m)^\[([^\]]+)\]`).FindAllStringSubmatch(before, -1)
		if ids == nil {
			return "iogrid"
		}
		return ids[len(ids)-1][1]
	}
	if address := after(text, "baseurl="); address != "" {
		if file, before := s.find(address, "/etc/yum.repos.d/*.repo"); file != "" {
			return source{file: file, id: idOf(before)}, false
		}
	}
	if s.isThere(dnfEntry) {
		return source{file: s.at(dnfEntry), id: "iogrid"}, false
	}
	// The key first: whoever finds the entry finds it too.
	return source{file: s.at(dnfEntry), id: "iogrid", lay: []file{{dnfKey, key}, {dnfEntry, text}}}, true
}

func (dnf) has(ctx context.Context, s *system, name string) bool {
	_, err := s.run(ctx, nil, "rpm", "-q", name)
	return err == nil
}

func (d dnf) isHalf(ctx context.Context, s *system, name string) bool { return d.has(ctx, s, name) }

func (d dnf) isLeft(ctx context.Context, s *system, name string) bool { return d.has(ctx, s, name) }

func only(from source) []string { return []string{"--disablerepo=*", "--enablerepo=" + from.id} }

func (d dnf) list(ctx context.Context, s *system, from source, b bar) error {
	return d.do(ctx, s, b, append(only(from), "--setopt="+from.id+".skip_if_unavailable=0", "--refresh", "makecache")...)
}

func (d dnf) fetch(ctx context.Context, s *system, from source, b bar) error {
	// dnf says how far it is only to a screen. So the files are looked at while they grow.
	said, _ := s.run(ctx, nil, append(append([]string{"dnf", "-q"}, only(from)...), append([]string{"repoquery", "--latest-limit=1", "--qf", "%{downloadsize}\n"}, names...)...)...)
	all := int64(0)
	for _, one := range strings.Fields(said) {
		size, _ := strconv.ParseInt(one, 10, 64)
		all += size
	}
	looking, stop := context.WithCancel(ctx)
	var looks sync.WaitGroup
	looks.Go(func() {
		for all > 0 && s.wait(looking) == nil {
			if there := s.fetched(); there > 0 {
				b.at(min(100, 100*float64(there)/float64(all)))
			}
		}
	})
	defer looks.Wait()
	defer stop()
	return d.do(ctx, s, b, append([]string{"install", "--downloadonly", "--setopt=install_weak_deps=0"}, names...)...)
}

func (s *system) fetched() (size int64) {
	for _, pattern := range []string{"/var/cache/dnf/*/packages/iogrid*.rpm", "/var/cache/libdnf5/*/packages/iogrid*.rpm"} {
		all, _ := filepath.Glob(s.at(pattern))
		for _, file := range all {
			if is, err := os.Stat(file); err == nil && !strings.Contains(filepath.Base(file), "iogrid-vpn") {
				size += is.Size()
			}
		}
	}
	return size
}

func (d dnf) install(ctx context.Context, s *system, b bar) error {
	return d.do(ctx, s, b, append([]string{"install", "--setopt=install_weak_deps=0"}, names...)...)
}

// remove asks rpm itself: dnf would take along what needs them. An update that was broken off leaves two of one name.
func (dnf) remove(ctx context.Context, s *system, gone []string, _ bar) error {
	line := append([]string{"rpm", "-e", "--allmatches"}, gone...)
	if said, err := s.run(ctx, nil, line...); err != nil {
		return failed(line, said)
	}
	return nil
}

var nOfM = regexp.MustCompile(`\b(\d+)/(\d+)\b`)

// do waits while another program installs something, as dnf does by itself, but not for ever.
func (dnf) do(ctx context.Context, s *system, b bar, more ...string) error {
	line := append([]string{"dnf", "-y"}, more...)
	b.at(0)
	within, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	var late *time.Timer
	said, err := s.run(within, func(heard string) {
		if late != nil {
			late.Stop()
			late = nil
			b.at(0)
		}
		if strings.Contains(heard, "Waiting for process with pid") {
			b.waits()
			late = time.AfterFunc(s.others, func() { stop(Busy) })
		}
		if m := nOfM.FindStringSubmatch(heard); m != nil && b.step == Installing {
			n, _ := strconv.ParseFloat(m[1], 64)
			if all, _ := strconv.ParseFloat(m[2], 64); all > 0 && n > 0 && n <= all {
				b.at(100 * (n - 1) / all)
			}
		}
	}, line...)
	switch {
	case err == nil:
		return nil
	case within.Err() != nil:
		return context.Cause(within)
	}
	return failed(line, said)
}

// MARK: running a command

const mostSaid = 16 << 10

// run does one command of the system and hands on each line that it says. It gets nothing of the surroundings of who has
// called us.
func run(ctx context.Context, heard func(string), line ...string) (string, error) {
	folders := []string{"/usr/sbin/", "/usr/bin/", "/sbin/", "/bin/"}
	i := slices.IndexFunc(folders, func(folder string) bool {
		_, err := os.Stat(folder + line[0])
		return err == nil
	})
	if i < 0 {
		return "", errors.New("this system has no " + line[0])
	}
	c := exec.CommandContext(ctx, folders[i]+line[0], line[1:]...) //nolint:gosec // all words are ours
	c.Dir = "/"
	c.Env = []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "LC_ALL=C", "HOME=/root", "DEBIAN_FRONTEND=noninteractive",
		"NEEDRESTART_SUSPEND=1", "APT_LISTCHANGES_FRONTEND=none"}
	said := &listener{heard: heard}
	c.Stdout, c.Stderr = said, said
	// A group of its own: Ctrl-C in a terminal reaches us, and we say what has to end.
	c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	c.Cancel = func() error { return syscall.Kill(-c.Process.Pid, syscall.SIGTERM) }
	c.WaitDelay = 10 * time.Second // what it has started may hold on to its output
	err := c.Run()
	if errors.Is(err, exec.ErrWaitDelay) {
		err = nil
	}
	return string(said.all), err
}

// listener cuts into lines what a program says, and keeps the end of it.
type listener struct {
	heard func(string)
	line  []byte
	all   []byte
}

func (l *listener) Write(b []byte) (int, error) {
	l.all = append(l.all, b...)
	l.all = l.all[max(0, len(l.all)-mostSaid):]
	l.line = append(l.line, b...)
	for {
		i := bytes.IndexAny(l.line, "\r\n")
		if i < 0 {
			l.line = l.line[max(0, len(l.line)-mostSaid):]
			return len(b), nil
		}
		if l.heard != nil && i > 0 {
			l.heard(string(l.line[:i]))
		}
		l.line = l.line[i+1:]
	}
}
