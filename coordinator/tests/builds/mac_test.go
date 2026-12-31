//go:build integration

package builds

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/iogrid/iogrid/coordinator/shared/freeport"
	"github.com/iogrid/iogrid/coordinator/shared/providerauth"
)

// mac is a Mac of a provider: the real iogridd with a home folder of its own. In the
// same folder are the stand-ins for Tart and for the programs of macOS, and all they
// know: a virtual machine is the folder vms/<name>.
type mac struct {
	w       *world
	dir, id string
	cred    string
	owner   user
	cmd     *exec.Cmd
	out     output
}

// mac sets a Mac up with the commands of the installer. Up to so many builds run on
// it at the same time.
func (w *world) mac(t *testing.T, builds int) *mac {
	t.Helper()
	// Two machines with one name and one owner would be the same one.
	return w.macOf(t, w.user(t), builds)
}

func (w *world) macOf(t *testing.T, owner user, builds int) *mac {
	t.Helper()
	m := &mac{w: w, dir: t.TempDir(), owner: owner}
	for _, name := range []string{"tart", "softnet", "sudo", "ifconfig", "df", "launchctl"} {
		if err := os.Symlink(w.standIn, filepath.Join(m.dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	for _, dir := range []string{"vms", "tmp"} {
		if err := os.Mkdir(filepath.Join(m.dir, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write(t, m.dir, "images", "")
	write(t, m.dir, "calls", "")
	write(t, m.dir, "free-gb", "500")

	m.pair(t)
	m.run(t, "--ios-runner", "tart", "--ios-max-builds", strconv.Itoa(builds), "configure")
	m.settle(t)
	return m
}

// settle gives a machine addresses of its own, for several run on this host, and reads its credential.
func (m *mac) settle(t *testing.T) {
	t.Helper()
	config, err := os.ReadFile(filepath.Join(m.dir, ".iogrid", "config.toml"))
	if err != nil {
		t.Fatal(err)
	}
	for _, address := range []string{"127.0.0.1:7777", "127.0.0.1:7878"} {
		if !bytes.Contains(config, []byte(address)) {
			t.Fatalf("%s is not in config.toml:\n%s", address, config)
		}
		config = bytes.Replace(config, []byte(address), []byte(freeport.Addr(t)), 1)
	}
	write(t, m.dir, ".iogrid/config.toml", string(config))

	raw, err := os.ReadFile(filepath.Join(m.dir, ".iogrid", "key.pem"))
	if err != nil {
		t.Fatal(err)
	}
	block, _ := pem.Decode(raw)
	key, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	if m.cred, err = providerauth.Token(m.id, key.(*ecdsa.PrivateKey)); err != nil {
		t.Fatal(err)
	}
}

// pair puts the Mac into the account of its owner, with a new code.
func (m *mac) pair(t *testing.T) {
	t.Helper()
	code, body := call(t, http.DefaultClient, "POST", m.w.providers.url()+"/iogrid.providers.v1.ProviderRegistrationService/IssuePairingToken",
		m.w.serviceToken, `{"ownerUserId":{"value":"`+m.owner.id+`"}}`)
	var pairing struct{ PairingToken string }
	if err := json.Unmarshal([]byte(body), &pairing); code != 200 || err != nil {
		t.Fatalf("pairing token: %d %s", code, body)
	}
	m.pairWith(t, pairing.PairingToken)
}

// onlyBuilds pairs the Mac once more, with a code for builds for the iPhone and nothing else (docs/RUNBOOKS.md 13).
func (m *mac) onlyBuilds(t *testing.T) {
	t.Helper()
	cmd := exec.Command(filepath.Join(m.w.bin, m.w.providers.name), "pair-code", "--owner", m.owner.id, "--only", "ios_build")
	cmd.Env = m.w.providers.env
	code, err := cmd.Output()
	if err != nil {
		t.Fatalf("pair-code: %v", err)
	}
	was := m.id
	if m.pairWith(t, strings.TrimSpace(string(code))); m.id != was {
		t.Fatalf("the Mac was %s and is %s", was, m.id)
	}
}

func (m *mac) pairWith(t *testing.T, code string) {
	t.Helper()
	paired := m.run(t, "pair", code, "--coordinator-url", m.w.api)
	id := regexp.MustCompile(`provider_id=(\S+)`).FindStringSubmatch(paired)
	if id == nil {
		t.Fatalf("pair: %s", paired)
	}
	m.id = id[1]
}

func (m *mac) command(args ...string) *exec.Cmd {
	cmd := exec.Command(filepath.Join(m.w.bin, "iogridd"), args...)
	cmd.Env = []string{"HOME=" + m.dir, "TMPDIR=" + filepath.Join(m.dir, "tmp"), "PATH=" + m.dir + ":/usr/bin:/bin",
		"IOGRID_TEST_CA=" + m.w.ca, "CURL_CA_BUNDLE=" + m.w.ca, "IOGRID_TEST_PLACE=made-up",
		"IOGRID_TEST_UPDATE_SAID=" + filepath.Join(m.dir, "update.json")}
	// What it starts belongs to this machine too.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	return cmd
}

// run runs a short command of iogridd and returns what it printed.
func (m *mac) run(t *testing.T, args ...string) string {
	t.Helper()
	out, err := m.command(args...).CombinedOutput()
	if err != nil {
		t.Fatalf("iogridd %s: %v\n%s", args, err, out)
	}
	return string(out)
}

// publicKey is what "iogridd signing-key > file" saves: the standard output alone.
func (m *mac) publicKey(t *testing.T) string {
	t.Helper()
	out, err := m.command("signing-key").Output()
	if err != nil {
		t.Fatalf("iogridd signing-key: %v\n%s", err, out)
	}
	return string(out)
}

// start switches the Mac on. It ends with the test, by itself.
func (m *mac) start(t *testing.T) {
	t.Helper()
	m.cmd = m.command("run")
	m.cmd.Stdout, m.cmd.Stderr = &m.out, &m.out
	if err := m.cmd.Start(); err != nil {
		t.Fatal(err)
	}
	cmd := m.cmd
	t.Cleanup(func() {
		if m.cmd != cmd {
			return // it was switched off
		}
		late := time.AfterFunc(time.Minute, func() { _ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) })
		_ = cmd.Process.Signal(syscall.SIGTERM)
		if err := cmd.Wait(); err != nil {
			t.Errorf("iogridd did not end by itself within a minute: %v", err)
		}
		late.Stop()
		if t.Failed() {
			out := m.out.String()
			t.Logf("--- iogridd of %s\n%s", m.id, out[max(0, len(out)-20_000):])
		}
	})
	eventually(t, "iogridd to run", func() bool { return m.command("status").Run() == nil })
}

// switchOff ends everything on the Mac without a word, also in its virtual machines.
func (m *mac) switchOff() {
	_ = syscall.Kill(-m.cmd.Process.Pid, syscall.SIGKILL)
	_ = m.cmd.Wait()
	m.cmd = nil
	// What runs in its virtual machines has a group of its own, and here it would live on.
	for range 5 {
		all, _ := filepath.Glob("/proc/[0-9]*")
		for _, p := range all {
			for _, link := range []string{"cwd", "exe"} {
				if at, err := os.Readlink(filepath.Join(p, link)); err == nil && strings.HasPrefix(at, m.dir+"/") {
					if pid, err := strconv.Atoi(filepath.Base(p)); err == nil {
						_ = syscall.Kill(pid, syscall.SIGKILL)
					}
				}
			}
		}
		time.Sleep(20 * time.Millisecond) // one that has just begun another one
	}
}

// call is a call with the credential of this Mac.
func (m *mac) call(t *testing.T, method, path, body string) (int, string) {
	t.Helper()
	return call(t, m.w.client, method, m.w.api+"/v1/providers/"+m.id+"/assigned-workloads"+path, m.cred, body)
}

// trust marks the Mac as trusted until the end of the test.
func (m *mac) trust(t *testing.T) {
	t.Helper()
	m.trusted(t, true)
	t.Cleanup(func() { m.trusted(t, false) })
}

func (m *mac) trusted(t *testing.T, is bool) {
	t.Helper()
	code, body := call(t, http.DefaultClient, "PUT", m.w.providers.url()+"/internal/v1/providers/"+m.id+"/build-trust", m.w.serviceToken,
		fmt.Sprintf(`{"trusted":%v,"by":"%s","reason":"test"}`, is, admin))
	if code != 200 {
		t.Fatalf("trust: %d %s", code, body)
	}
}

// ofABuild is a call that makes the virtual machine of a build. An image gets copies too, when
// its iPhone starts for the first time, and one of them is made from another copy.
var ofABuild = regexp.MustCompile(`(?m)^clone iogridd-image-\S+ iogridd-ios-`)

// begun is how many virtual machines were made for builds.
func (m *mac) begun(t *testing.T) int {
	t.Helper()
	calls, err := os.ReadFile(filepath.Join(m.dir, "calls"))
	if err != nil {
		t.Fatal(err)
	}
	return len(ofABuild.FindAll(calls, -1))
}

// vms returns the folders of the virtual machines that are there.
func (m *mac) vms(t *testing.T) []string {
	t.Helper()
	found, err := filepath.Glob(filepath.Join(m.dir, "vms", "*"))
	if err != nil {
		t.Fatal(err)
	}
	// They are links. The copy that has become an image has another name now.
	return slices.DeleteFunc(found, func(vm string) bool {
		_, err := os.Stat(vm)
		return errors.Is(err, fs.ErrNotExist)
	})
}

// ofAttempt is the end of the name of a virtual machine, whatever phone it is for.
var ofAttempt = regexp.MustCompile(`[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$`)

// vm waits for the virtual machine in which this file of a project is, and returns
// the project folder there and the id of the attempt.
func (m *mac) vm(t *testing.T, name, content string) (project, attempt string) {
	t.Helper()
	eventually(t, "the virtual machine of a build", func() bool {
		for _, vm := range m.vms(t) {
			project = filepath.Join(vm, "home", "build", "repo")
			got, err := os.ReadFile(filepath.Join(project, name))
			if err == nil && string(got) == content {
				attempt = ofAttempt.FindString(vm)
				return true
			}
		}
		return false
	})
	return project, attempt
}

// nothingLeft checks that no virtual machine is there, and that none of the texts is
// in a file of this Mac or in what iogridd printed.
func (m *mac) nothingLeft(t *testing.T, texts ...string) {
	t.Helper()
	eventually(t, "the virtual machines to be deleted", func() bool { return len(m.vms(t)) == 0 })
	has := func(content string) bool {
		return slices.ContainsFunc(texts, func(s string) bool { return strings.Contains(content, s) })
	}
	if has(m.out.String()) {
		t.Error("iogridd printed the customer's code or secret")
	}
	err := filepath.WalkDir(m.dir, func(path string, d fs.DirEntry, err error) error {
		var raw []byte
		if err == nil && d.Type().IsRegular() {
			raw, err = os.ReadFile(path)
		}
		if has(string(raw)) {
			t.Errorf("the customer's code or secret is in %s", path)
		}
		if errors.Is(err, fs.ErrNotExist) {
			return nil // iogridd runs, and has just deleted it
		}
		return err
	})
	if err != nil {
		t.Error(err)
	}
}
