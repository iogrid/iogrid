package android

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/iogrid/iogrid/demo-device/internal/command"
	"github.com/iogrid/iogrid/demo-device/internal/keep"
)

// The data of the phone, for one that goes on in another machine (internal/keep). It is the folder that Android has as /data.

// packing is the time for a package of the largest phone. The line needs much longer than that.
const packing = 10 * time.Minute

// Put gives the phone the data of a package, all of it or nothing. A phone that runs is ended.
func (p *Phone) Put(ctx context.Context, file string) error {
	if err := p.Stop(ctx, false); err != nil {
		return err
	}
	_, err := asRoot(ctx, nil, "put", file, Data)
	return err
}

// Take makes a package of a phone that has ended. The file is there already.
func (p *Phone) Take(ctx context.Context, file string, most int64) (keep.Head, error) {
	return p.take(ctx, Data, file, most)
}

// TakeInUse makes one of a phone that runs. The visitor sees the picture stand still for a moment.
func (p *Phone) TakeInUse(ctx context.Context, file string, most int64) (keep.Head, error) {
	return p.takeCopy(ctx, file, most, ToOrder)
}

// TakeAtOnce is the same when somebody ends this program: a phone that does not answer may cost little of the few seconds that are left.
func (p *Phone) TakeAtOnce(ctx context.Context, file string, most int64) (keep.Head, error) {
	return p.takeCopy(ctx, file, most, min(ToOrder, 1500*time.Millisecond))
}

func (p *Phone) takeCopy(ctx context.Context, file string, most int64, toOrder time.Duration) (keep.Head, error) {
	p.Writes(ctx, toOrder)
	copied := Data + ".copy"
	defer func() {
		if _, err := sudo(context.WithoutCancel(ctx), packing, "rm", "-rf", "--one-file-system", copied); err != nil {
			p.Log("the copy of the phone's data is still there: %v", err)
		}
	}()
	told, err := asRoot(ctx, nil, "copy", Data, copied, name)
	if err != nil {
		// It has let the phone go on by itself, unless somebody has killed it. To say it twice does nothing.
		_, _ = docker(context.WithoutCancel(ctx), 20*time.Second, "unpause", name)
		return keep.Head{}, err
	}
	p.Log("the phone stood still for %.2f s, for a copy of its data", told.Still.Seconds())
	return p.take(ctx, filepath.Join(copied, "data"), file, most)
}

func (p *Phone) take(ctx context.Context, folder, file string, most int64) (keep.Head, error) {
	head := keep.Head{Recipe: keep.RecipeAndroid, System: keep.Android14, Signer: p.Signer, Apps: p.Listed, Placed: p.Placed, Grid: string(p.Grid)}
	about, err := json.Marshal(head)
	if err != nil {
		return head, err
	}
	told, err := asRoot(ctx, append(about, '\n'), "take", file, strconv.FormatInt(most, 10), folder)
	if err == nil && told.Left > 0 {
		p.Log("%d things of the phone are in no package: links that lead out of its data, sockets", told.Left)
	}
	return head, err
}

// asRoot starts this program once more, as root (keep.Helper), and says something to it first.
func asRoot(ctx context.Context, first []byte, args ...string) (told keep.Told, err error) {
	self, err := os.Executable()
	if err != nil {
		return told, err
	}
	ctx, cancel := context.WithTimeout(ctx, packing)
	defer cancel()
	cmd := exec.CommandContext(ctx, "sudo", append([]string{"-n", self, keep.Word}, args...)...)
	in, err := cmd.StdinPipe()
	if err != nil {
		return told, err
	}
	// The end of its input tells it that nobody wants it any more, and it lets the phone go on before it ends.
	cmd.Cancel = in.Close
	cmd.WaitDelay = 30 * time.Second
	var out, wrong bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &wrong
	if err := cmd.Start(); err != nil {
		return told, err
	}
	_, wrote := in.Write(first)
	if err := cmd.Wait(); err != nil || wrote != nil {
		if ctx.Err() != nil {
			return told, context.Cause(ctx)
		}
		err = errors.Join(err, wrote)
		return told, keep.Errors(cmd.ProcessState.ExitCode(), fmt.Errorf("the data of the phone, %s: %w: %s", args[0], err, command.Tail(wrong.String(), 400)))
	}
	return told, json.Unmarshal(out.Bytes(), &told)
}

// AtRest is how long nobody has touched the phone before its data is taken: Android writes nothing that its owner chooses at once. READ in
// version 14: a setting, and a right that an app has asked for, after up to 2 s, an exception for the battery after 5, which apps are switched
// off and which folders he has opened to one after 10. Another one in tests.
var AtRest = 11 * time.Second

// Writes has Android write down what it would keep in its memory for longer than that. What its owner allows an app in the settings, as all
// files, to be over other apps or to install some, it writes 30 minutes later (WRITE_DELAY in AppOpsCheckingServiceImpl.java), and when an app
// was used after 20: it takes the rights away from one that it takes for unused. Else it writes them only when somebody switches it off, which
// ends in the kernel and not in a container: that one is ended from outside. Both orders are Android's own.
func (p *Phone) Writes(ctx context.Context, most time.Duration) {
	said, err := p.Root(ctx, most, "cmd appops write-settings && dumpsys usagestats flush")
	if err == nil && !strings.Contains(said, "settings written") {
		err = fmt.Errorf("it says %q", command.Tail(said, 200))
	}
	if err != nil {
		p.Log("what Android has only in its memory may not be in this save, as what an app is allowed: %v", err)
	}
}

// ToOrder is for Writes. Another one in tests.
var ToOrder = 5 * time.Second

// ToStop is for an app that leaves the glass, until Android says that it has stopped, and ToWrite for what it began then beside that. The
// first needed 0.7 s. Others in tests.
var ToStop, ToWrite = 30 * time.Second, 1500 * time.Millisecond

// An activity in Android's list of them, and its state.
var activity = regexp.MustCompile(`Hist +#\d+: ActivityRecord\{\S+ \S+ (\S+/\S+) [^}]*\}\s+state=(\w+)`)

// Leave takes the app off the glass, as when somebody lays his phone away: many apps write only then what was done last. It returns when all
// but the home screen has stopped: that is said when an app has done what it does on leaving, and its settings are on the disk.
func (p *Phone) Leave(ctx context.Context) error {
	from := time.Now()
	inTime, cancel := context.WithTimeout(ctx, ToStop)
	defer cancel()
	at, named := home, home
	if p.home != "" {
		at, named = p.home, "'"+p.home+"'" // Android's own name for it can have a $
	}
	if _, err := adb(inTime, ToStop, "shell", "am start -W -n "+named); err != nil {
		return err
	}
	for {
		said, err := adb(inTime, ToStop, "shell", "dumpsys activity activities | grep -E ' Hist |^ *state='")
		if err == nil && stopped(said, at) {
			break
		}
		if inTime.Err() != nil {
			return fmt.Errorf("Android does not say in %.0f s that it has stopped: %w", time.Since(from).Seconds(), cmp.Or(err, inTime.Err()))
		}
		wait(inTime, 100*time.Millisecond)
	}
	p.Log("the app has stopped after %.1f s", time.Since(from).Seconds())
	wait(ctx, ToWrite)
	return nil
}

// stopped: the home screen is in front, and nothing else has the glass, or is on its way from it.
func stopped(list, home string) bool {
	inFront := false
	for _, one := range activity.FindAllStringSubmatch(list, -1) {
		switch {
		case one[1] == home:
			inFront = one[2] == "RESUMED"
		case slices.Contains([]string{"STARTED", "RESUMED", "PAUSING", "PAUSED", "STOPPING"}, one[2]):
			return false
		}
	}
	return inFront
}
