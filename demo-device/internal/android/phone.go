// Package android has the phone with Android of this machine: Android 14 from its open sources in a container, in a Linux
// machine that is there for one order (ADR 0007). It starts and stops it, closes it, installs an app, sees what is on the glass
// and touches it. The program for tests (cmd/iogrid-phone) and the one that shows a phone to a visitor both use it.
//
// The container is no border, the machine is. What is closed here is closed against an app that behaves as Android lets it.
package android

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/iogrid/iogrid/demo-device/internal/command"
)

// What the machine has, by the contract (docs/contracts/builds-v1, section 5).
const (
	Image  = "iogrid-android-phone:14"
	Serial = "127.0.0.1:5555" // ANDROID_SERIAL
	port   = "5555"
	name   = "iogrid-phone" // of the container
	shell  = 2000           // the user of Android who may look at the glass and touch it
)

// Where the phone keeps its files on the machine. The second folder is in memory. Others in tests.
var (
	Data  = "/var/lib/iogrid-phone"
	Share = "/run/iogrid-phone"
)

// Errors that have an exit code of their own.
var (
	ErrNoPhone = errors.New("this machine has no phone with Android")
	ErrOpen    = errors.New("the phone cannot be closed, so there is no phone")
	// ErrNoStart: the container is there and Android in it does not come up.
	ErrNoStart = errors.New("Android does not start")
)

// Form is what a phone looks like.
type Form struct{ Width, Height, DPI, FPS int }

// Usual is the phone of the contract.
var Usual = Form{Width: 720, Height: 1280, DPI: 320, FPS: 30}

func (f Form) String() string { return fmt.Sprintf("%dx%dx%dx%d", f.Width, f.Height, f.DPI, f.FPS) }

// Phone is the one phone of this machine.
type Phone struct {
	Form
	Style
	// Programs is the folder with what we bring along: inside, phone.apk, the encoder and the look.
	Programs string
	Log      func(format string, args ...any)
	// Signer is the key for an app that nobody has signed (app.go). A phone whose data is kept has had it since its first day.
	Signer []byte
	// Listed are the names of the apps that the phone of an owner shall have. They go with its data.
	Listed []string

	// Placed are those of them that have got their icon, and Grid is the home screen where they have it. That goes with the data, too.
	Placed []string
	Grid   Grid

	home    string // the home screen that is in front when no app is
	address string // of the container
	pid     int
}

func docker(ctx context.Context, most time.Duration, args ...string) (string, error) {
	return command.Run(ctx, most, "", "docker", args...)
}

func sudo(ctx context.Context, most time.Duration, args ...string) (string, error) {
	return command.Run(ctx, most, "", "sudo", append([]string{"-n"}, args...)...)
}

// Root does something in the phone as its root. Only for words of ours: nothing that an app has said goes in unquoted.
func (p *Phone) Root(ctx context.Context, most time.Duration, script string) (string, error) {
	return docker(ctx, most, "exec", name, "/system/bin/sh", "-c", "export PATH=/system/bin\n"+script)
}

func adb(ctx context.Context, most time.Duration, args ...string) (string, error) {
	return command.Run(ctx, most, "", "adb", append([]string{"-s", Serial}, args...)...)
}

// Start starts the phone, closes it, and returns when an app can be installed. One that runs already stays as it is,
// when it looks as this one should. After an error there is no phone.
func (p *Phone) Start(ctx context.Context) (err error) {
	if err := p.has(ctx); err != nil {
		return err
	}
	defer func() {
		if err != nil {
			_ = p.Stop(context.WithoutCancel(ctx), false)
		}
	}()
	form, running := p.running(ctx)
	if !running || form != p.String() {
		if err := p.run(ctx); err != nil {
			return err
		}
		p.again(ctx)
	}
	// It is closed before Android has started, so no app of an earlier start was ever quicker.
	if err := p.close(ctx); err != nil {
		return fmt.Errorf("%w: %w", ErrOpen, err)
	}
	if err := p.boots(ctx); err != nil {
		return err
	}
	if err := p.reaches(ctx, ToBeReached, time.Minute); err != nil {
		return err
	}
	if err := p.proof(ctx); err != nil {
		return fmt.Errorf("%w: %w", ErrOpen, err)
	}
	// So that nothing of the phone lies over an app: no lock, no sleep.
	_, err = adb(ctx, time.Minute, "shell", "svc power stayon true; locksettings set-disabled true; wm dismiss-keyguard; "+
		"settings put system screen_off_timeout 2147483647; settings put secure immersive_mode_confirmations confirmed")
	return err
}

// has looks for the image. Docker may still be on its way when the machine is young.
func (p *Phone) has(ctx context.Context) error {
	for end := time.Now().Add(dockerTime); ; wait(ctx, time.Second) {
		_, err := docker(ctx, 20*time.Second, "image", "inspect", "-f", "{{.Id}}", Image)
		switch {
		case err == nil:
			return nil
		case ctx.Err() != nil:
			return ctx.Err()
		case strings.Contains(strings.ToLower(err.Error()), "no such image"):
			return ErrNoPhone
		case time.Now().After(end):
			return err
		}
	}
}

var dockerTime = time.Minute // another one in tests

// running looks at the container that is there.
func (p *Phone) running(ctx context.Context) (form string, is bool) {
	said, err := docker(ctx, 20*time.Second, "inspect", "-f",
		`{{.State.Running}} {{.State.Pid}} {{index .Config.Labels "iogrid.form"}} {{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}`, name)
	if err != nil {
		return "", false
	}
	words := strings.Fields(said)
	if len(words) != 4 || words[0] != "true" {
		return "", false
	}
	pid, err := strconv.Atoi(words[1])
	if err != nil {
		return "", false
	}
	p.pid, p.address = pid, words[3]
	return words[2], true
}

func (p *Phone) run(ctx context.Context) error {
	if err := p.Stop(ctx, true); err != nil {
		return err
	}
	if _, err := sudo(ctx, 30*time.Second, "modprobe", "binder_linux", "devices=binder,hwbinder,vndbinder"); err != nil {
		return fmt.Errorf("the kernel of this machine has no binder: %w", err)
	}
	if _, err := sudo(ctx, 30*time.Second, "chmod", "0666", "/dev/binder", "/dev/hwbinder", "/dev/vndbinder"); err != nil {
		return err
	}
	if err := p.folders(ctx); err != nil {
		return err
	}
	// The image says how Android begins. Our program goes before that, and becomes it.
	said, err := docker(ctx, 20*time.Second, "image", "inspect", "-f", "{{json .Config.Entrypoint}}", Image)
	if err != nil {
		return err
	}
	var begins []string
	if err := json.Unmarshal([]byte(said), &begins); err != nil || len(begins) == 0 {
		return fmt.Errorf("the image does not say how it begins: %q", command.Tail(said, 100))
	}
	look, beginLook := p.wears()
	if _, err = docker(ctx, 2*time.Minute, slices.Concat([]string{"run", "--detach", "--name", name, "--label", "iogrid.form=" + p.String(),
		"--privileged", "--publish", "127.0.0.1:" + port + ":" + port, "--volume", Data + ":/data", "--volume", Share + ":" + share,
		"--volume", filepath.Join(p.Programs, "inside") + ":" + insideThere + ":ro"}, look, []string{"--entrypoint", insideThere, Image, "begin"}, begins, []string{
		"androidboot.redroid_width=" + strconv.Itoa(p.Width), "androidboot.redroid_height=" + strconv.Itoa(p.Height),
		"androidboot.redroid_dpi=" + strconv.Itoa(p.DPI), "androidboot.redroid_fps=" + strconv.Itoa(p.FPS),
		"androidboot.redroid_gpu_mode=guest", "androidboot.use_memfd=1"}, beginLook)...); err != nil {
		return err
	}
	if _, is := p.running(ctx); !is {
		return p.over(ctx)
	}
	return nil
}

// Runs is for whoever wants something of a phone that somebody has started. The form is then that of this phone.
func (p *Phone) Runs(ctx context.Context) error {
	said, running := p.running(ctx)
	if !running {
		if err := p.has(ctx); err != nil {
			return err
		}
		return errors.New("the phone is not started")
	}
	var f Form
	if _, err := fmt.Sscanf(said, "%dx%dx%dx%d", &f.Width, &f.Height, &f.DPI, &f.FPS); err != nil {
		return fmt.Errorf("a phone that this program has not started: %q", said)
	}
	p.Form = f
	return nil
}

// Where the container has our folder and our program for the proof.
const (
	share       = "/iogrid"
	insideThere = "/iogrid-inside"
)

func (p *Phone) glassFile() string { return filepath.Join(Share, "glass") }

// most is the size of the largest picture, also when the phone lies on its side. Android may put some room behind each row.
func (p *Phone) most() int64 { return int64(p.Width+64) * int64(p.Height+64) * 4 }

// folders makes the two folders. What is in the shared one is for Android's shell and for us, not for an app.
func (p *Phone) folders(ctx context.Context) error {
	for _, args := range [][]string{
		{"install", "-d", "-m", "0771", "-o", "1000", "-g", "1000", Data}, // Android's own form of /data
		{"install", "-d", "-m", "0711", "-o", strconv.Itoa(shell), "-g", strconv.Itoa(shell), Share},
		{"install", "-m", "0660", "-o", strconv.Itoa(shell), "-g", strconv.Itoa(os.Getgid()), "/dev/null", p.glassFile()},
		{"install", "-m", "0644", filepath.Join(p.Programs, ourAPK), filepath.Join(Share, ourAPK)},
	} {
		if _, err := sudo(ctx, 30*time.Second, args...); err != nil {
			return err
		}
	}
	return os.Truncate(p.glassFile(), p.most())
}

// over says why the container has ended.
func (p *Phone) over(ctx context.Context) error {
	out, wrong, _ := command.All(ctx, 20*time.Second, "", "docker", "logs", "--tail", "15", name)
	return fmt.Errorf("the phone has ended: %s", command.Tail(out+wrong, 600))
}

// BootTime is for Android to start. Another one in tests.
var BootTime = 5 * time.Minute

// boots waits until Android says that it has started.
func (p *Phone) boots(ctx context.Context) error {
	from := time.Now()
	for n := 1; ; n++ {
		said, err := docker(ctx, 10*time.Second, "exec", name, "/system/bin/getprop", "sys.boot_completed")
		if err == nil && strings.TrimSpace(said) == "1" {
			p.Log("Android has started: %.1f s", time.Since(from).Seconds())
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if n%10 == 0 {
			if _, is := p.running(ctx); !is {
				return fmt.Errorf("%w: %w", ErrNoStart, p.over(ctx))
			}
		}
		if time.Since(from) > BootTime {
			return fmt.Errorf("%w: it has not started after %v", ErrNoStart, BootTime)
		}
		wait(ctx, 300*time.Millisecond)
	}
}

// ToBeReached is for adb to answer, before we take it for switched off. Another one in tests.
var ToBeReached = 5 * time.Second

// Reached is asked before the last save: when he has switched adb off during his visit, the apps could not be told to write what they have.
func (p *Phone) Reached(ctx context.Context) error { return p.reaches(ctx, 0, 10*time.Second) }

// reaches connects adb with the phone. Its owner can switch "USB debugging" off in the settings, and his phone has to open all the same.
// When adb has not answered for so long as patience it is switched on, and after most this is given up.
func (p *Phone) reaches(ctx context.Context, patience, most time.Duration) error {
	from, asked := time.Now(), false
	for end := from.Add(most); ; wait(ctx, 300*time.Millisecond) {
		said, err := adb(ctx, 10*time.Second, "get-state")
		if err == nil && strings.TrimSpace(said) == "device" {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if time.Now().After(end) {
			return fmt.Errorf("Android has started, and adb does not reach it: %w", err)
		}
		if !asked && time.Since(from) >= patience {
			asked = true
			_, err := p.Root(ctx, 30*time.Second, "settings put global adb_enabled 1\nsetprop ctl.start adbd")
			p.Log("adb does not answer, so it is switched on (%v)", err)
		}
		_, _ = command.Run(ctx, 10*time.Second, "", "adb", "connect", Serial)
	}
}

// Stop ends the phone. What was installed stays, so the next start is quick. Android gets the time to write that down, unless nobody
// needs it any more.
func (p *Phone) Stop(ctx context.Context, keep bool) error {
	if _, err := docker(ctx, 20*time.Second, "inspect", "-f", "{{.Id}}", name); err != nil {
		return nil // there is none
	}
	_, _ = command.Run(ctx, 10*time.Second, "", "adb", "disconnect", Serial)
	var stopped error
	if keep {
		_, stopped = docker(ctx, time.Minute, "stop", "--time", "2", name)
	}
	_, err := docker(ctx, time.Minute, "rm", "--force", name)
	opens(ctx)
	return errors.Join(stopped, err)
}

// Picture writes what is on the glass into a PNG file.
func (p *Phone) Picture(ctx context.Context, file string) error {
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		return err
	}
	png, err := adb(ctx, 30*time.Second, "exec-out", "screencap", "-p")
	if err != nil {
		return err
	}
	if !strings.HasPrefix(png, "\x89PNG") {
		return errors.New("the phone gave no picture")
	}
	return os.WriteFile(file, []byte(png), 0o644)
}

func wait(ctx context.Context, long time.Duration) {
	select {
	case <-ctx.Done():
	case <-time.After(long):
	}
}
