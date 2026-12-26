package android

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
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
	head := keep.Head{Recipe: keep.RecipeAndroid, System: keep.Android14, Signer: p.Signer}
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

// ToWrite is for an app that has left the glass to write down what it has: Android tells it so within a second. Another one in tests.
var ToWrite = 1500 * time.Millisecond

// Leave takes the app off the glass, as when somebody lays his phone away: many apps write only then what was done last.
func (p *Phone) Leave(ctx context.Context) error {
	_, err := adb(ctx, 10*time.Second, "shell", "am start -W -n "+home)
	wait(ctx, ToWrite)
	return err
}
