package main

import (
	"bufio"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// Stand-ins for Apple's programs and for the screen program, so that a whole demo runs without a Mac.
// They are this test program under another name. What they are asked goes into the file "calls".

const standInFolder = "STAND_IN_FOLDER"

var standIns = map[string]func(args []string) error{
	"xcrun": xcrun, "ditto": ditto, "plutil": plutil, "codesign": nothing, "lipo": nothing, "screen": fakeScreen,
}

func TestMain(m *testing.M) {
	if act := standIns[filepath.Base(os.Args[0])]; act != nil {
		if err := act(os.Args[1:]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(3)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func note(line string) error {
	f, err := os.OpenFile(filepath.Join(os.Getenv(standInFolder), "calls"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	if os.Getenv("DEMO_DEVICE_KEY") != "" {
		line = "THE KEY IS IN THE ENVIRONMENT " + line
	}
	_, err = f.WriteString(line + "\n")
	return err
}

func nothing(args []string) error {
	return note(filepath.Base(os.Args[0]) + " " + strings.Join(args, " "))
}

func xcrun(args []string) error {
	if err := nothing(args); err != nil {
		return err
	}
	if slices.Contains(args, "swiftc") {
		if said := os.Getenv("STAND_IN_COMPILER"); said != "" {
			return errors.New(said)
		}
		long, _ := time.ParseDuration(os.Getenv("STAND_IN_COMPILE"))
		time.Sleep(long)
		self, err := os.Executable()
		return errors.Join(err, os.Symlink(self, args[len(args)-1]), note("compiled "+args[len(args)-3]))
	}
	switch args[1] {
	case "bootstatus":
		long, _ := time.ParseDuration(os.Getenv("STAND_IN_BOOT"))
		time.Sleep(long)
		return note("iOS is ready")
	case "install":
		calls, err := os.ReadFile(filepath.Join(os.Getenv(standInFolder), "calls"))
		if os.Getenv("STAND_IN_INSTALL") == "late" && !strings.Contains(string(calls), "iOS is ready") {
			return errors.Join(err, errors.New("no installer yet"))
		}
	case "list":
		fmt.Println(phones)
	case "spawn":
		if filepath.Base(args[3]) == "letters" {
			return fakeLetters()
		}
	case "launch":
		app := exec.Command("sleep", "60")
		if err := app.Start(); err != nil {
			return err
		}
		fmt.Printf("%s: %d\n", args[len(args)-1], app.Process.Pid)
	case "pbcopy":
		text, err := io.ReadAll(os.Stdin)
		if err != nil {
			return err
		}
		return note("clipboard " + string(text))
	}
	return nil
}

// ditto unpacks an app. STAND_IN_APP says what is wrong with it.
func ditto(args []string) error {
	app := filepath.Join(args[len(args)-1], "Shop.app")
	if err := os.MkdirAll(filepath.Join(app, "Frameworks", "Inner.framework"), 0o700); err != nil {
		return err
	}
	program := filepath.Join(app, "Shop")
	switch os.Getenv("STAND_IN_APP") {
	case "no program":
		return nil
	case "no end":
		return os.Symlink("/dev/zero", program)
	case "text":
		return os.WriteFile(program, []byte("no program"), 0o600)
	case "broken":
		file := tiny(0x0100000c)
		file[155] = 0x40 // its section begins behind the file
		return os.WriteFile(program, file, 0o600)
	case "Intel":
		return os.WriteFile(program, tiny(0x01000007), 0o600)
	}
	return os.WriteFile(program, tiny(0x0100000c), 0o600)
}

// tiny is a program without rights that has room for them.
func tiny(processor uint32) []byte {
	le := binary.LittleEndian
	file := make([]byte, 4096)
	for i, word := range []uint32{0xfeedfacf, processor, 0, 2, 1, 152, 0, 0, 0x19, 152} {
		le.PutUint32(file[4*i:], word)
	}
	copy(file[40:], "__TEXT")
	le.PutUint64(file[56:], 1<<32)
	le.PutUint64(file[64:], 4096)
	le.PutUint64(file[80:], 4096)
	le.PutUint32(file[96:], 1)
	copy(file[104:], "__text")
	copy(file[120:], "__TEXT")
	le.PutUint64(file[136:], 1<<32+1024)
	le.PutUint64(file[144:], 16)
	le.PutUint32(file[152:], 1024)
	return file
}

func plutil(args []string) error {
	answers := map[string]string{"CFBundleSupportedPlatforms.0": os.Getenv("STAND_IN_PLATFORM"), "CFBundleIdentifier": "com.example.shop", "CFBundleExecutable": "Shop"}
	if os.Getenv("STAND_IN_APP") == "outside" {
		answers["CFBundleExecutable"] = "../../outside"
	}
	fmt.Println(answers[args[1]])
	return nil
}

// fakeLetters is the program inside the phone.
func fakeLetters() error {
	if os.Getenv("STAND_IN_LETTERS") == "no" {
		fmt.Println("no: no event for Unicode")
		return errors.New("it has ended")
	}
	time.Sleep(300 * time.Millisecond) // a visitor can be quicker
	fmt.Println("ready")
	for lines := bufio.NewScanner(os.Stdin); lines.Scan(); {
		if os.Getenv("STAND_IN_LETTERS") == "slow" {
			time.Sleep(time.Duration(time.Now().UnixNano()%7) * time.Millisecond)
		}
		said := lines.Text()
		if digits, ok := strings.CutPrefix(said, "text "); ok {
			text, err := hex.DecodeString(digits)
			if err != nil {
				return err
			}
			said = "letters: " + string(text)
		}
		if err := note(said); err != nil {
			return err
		}
		if os.Getenv("STAND_IN_LETTERS") == "one" {
			return errors.New("it ends beside its first text")
		}
		if os.Getenv("STAND_IN_LETTERS") == "wrong" {
			fmt.Println("no: not this one")
			continue
		}
		fmt.Println("done")
	}
	return nil
}

// fakeScreen sends pictures of a few bytes, and as the real one a key frame only when it is asked.
func fakeScreen(args []string) error {
	if err := nothing(args); err != nil {
		return err
	}
	var mu sync.Mutex
	kind, width, height, key, shown := byte(1), 800, 1744, true, false
	form := true
	send := func(kind, flags byte, data []byte) {
		head := binary.BigEndian.AppendUint32(nil, uint32(len(data)+2))
		_, _ = os.Stdout.Write(append(append(head, kind, flags), data...))
	}
	go func() {
		for range time.Tick(5 * time.Millisecond) {
			mu.Lock()
			if shown {
				if form {
					codec := map[byte]string{1: "avc1.640028", 2: "jpeg"}[kind]
					raw, _ := json.Marshal(map[string]any{"width": width, "height": height, "codec": codec})
					send(3, 0, raw)
				}
				flags := byte(0)
				if key || kind == 2 {
					flags = 1
				}
				form, key = false, false
				send(kind, flags, []byte{0, 0, 0, 1, 0x65, 1, 2, 3})
			}
			mu.Unlock()
		}
	}()
	send(3, 0, []byte(`{"ready":true}`))
	for lines := bufio.NewScanner(os.Stdin); lines.Scan(); {
		if err := note("screen: " + lines.Text()); err != nil {
			return err
		}
		mu.Lock()
		switch words := strings.Fields(lines.Text()); words[0] {
		case "show":
			if os.Getenv("STAND_IN_SCREEN") == "ends" {
				return errors.New("this screen always ends")
			}
			shown = true
		case "keyframe":
			key = true
		case "codec":
			kind = map[string]byte{"h264": 1, "jpeg": 2}[words[1]]
			form, key = true, true
		case "turn":
			width, height = max(width, height), min(width, height)
			if words[1] == "portrait" {
				width, height = height, width
			}
			form, key = true, true
		}
		mu.Unlock()
	}
	return nil
}

const phones = `{"devices":{
 "com.apple.CoreSimulator.SimRuntime.watchOS-26-5":[{"udid":"W","name":"Apple Watch","state":"Shutdown"}],
 "com.apple.CoreSimulator.SimRuntime.iOS-18-6":[{"udid":"OLD","name":"iPhone 19","state":"Shutdown"}],
 "com.apple.CoreSimulator.SimRuntime.iOS-26-5":[
  {"udid":"PRO","name":"iPhone 17 Pro","state":"Shutdown"},{"udid":"E","name":"iPhone 17e","state":"Shutdown"},
  {"udid":"SEVENTEEN","name":"iPhone 17","state":"Shutdown"},{"udid":"SIXTEEN","name":"iPhone 16","state":"Shutdown"}]}}`
