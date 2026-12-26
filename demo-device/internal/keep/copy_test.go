package keep_test

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/iogrid/iogrid/demo-device/internal/keep"
)

// The copy of a phone that is used is what the phone was while it stood still, whatever has happened before.
func TestCopyInUse(t *testing.T) {
	phone := aPhone(t)
	in := func(name string) string { return filepath.Join(phone, name) }
	write := func(name, content string) { must(t, os.WriteFile(in(name), []byte(content), 0o600)) }
	for _, name := range []string{"changed", "changed back", "gone", "a file", "replaced", "rights"} {
		write("misc/"+name, "before: "+name)
	}
	must(t, errors.Join(os.MkdirAll(in("misc/a folder/deep/er"), 0o755), os.MkdirAll(in("misc/no more/deep"), 0o755), os.Symlink("changed", in("misc/a link"))))
	write("misc/no more/deep/x", "x")
	write("misc/a folder/deep/er/y", "y")
	// In its memory, as SQLite has the list of what is written: such a change says nothing at first.
	f, err := os.OpenFile(in("system/packages.xml"), os.O_RDWR, 0)
	must(t, err)
	defer func() { _ = f.Close() }()
	mapped, err := unix.Mmap(int(f.Fd()), 0, 4096, unix.PROT_READ|unix.PROT_WRITE, unix.MAP_SHARED)
	must(t, err)
	defer func() { _ = unix.Munmap(mapped) }()
	mapped[0] = '1'
	time.Sleep(1100 * time.Millisecond) // from here on a file is old

	to := phone + ".copy"
	t.Cleanup(func() { open(to) })
	var want map[string]string
	_, left, err := keep.Copy(t.Context(), []keep.Part{keep.Android(phone)}, to, func(do func(context.Context) error) error {
		mapped[1] = '2'
		info, err := os.Stat(in("misc/changed back"))
		must(t, err)
		write("misc/changed", "after:  changed")
		write("misc/changed back", "AFTER!: changed back")
		must(t, os.Chtimes(in("misc/changed back"), time.Time{}, info.ModTime())) // an app can say any time but one
		must(t, errors.Join(os.Remove(in("misc/gone")), os.RemoveAll(in("misc/no more")), os.Chmod(in("misc/rights"), 0o604)))
		must(t, errors.Join(os.Remove(in("misc/a file")), os.Mkdir(in("misc/a file"), 0o711), os.RemoveAll(in("misc/a folder")), os.Remove(in("misc/a link"))))
		write("misc/a file/inside", "new")
		write("misc/a folder", "a file now")
		must(t, os.Symlink("replaced", in("misc/a link")))
		write("misc/next", "after: replaced")
		must(t, os.Rename(in("misc/next"), in("misc/replaced")))
		must(t, os.Link(in("data/com.example.shop/shared/../../../system/run"), in("misc/run too")))
		// This one was copied and is not touched any more. What we write into the copy shows that nobody copies it again.
		must(t, os.WriteFile(filepath.Join(to, "data/misc", strange), []byte("STRANGE"), 0o600))
		must(t, os.WriteFile(in("misc/"+strange+".new"), nil, 0o600))
		want = wants(t, phone)
		want["misc/run too"] = strings.Replace(want["misc/run too"], "urwx", "-rwx", 1)
		return do(t.Context())
	})
	must(t, err)
	if left != 3 {
		t.Errorf("%d left out", left)
	}
	is := list(t, filepath.Join(to, "data"))
	raw, err := os.ReadFile(filepath.Join(to, "data/misc", strange))
	if err != nil || string(raw) != "STRANGE" {
		t.Errorf("what has not changed was copied again: %q, %v", raw, err)
	}
	delete(is, "misc/"+strange)
	delete(want, "misc/"+strange)
	same(t, is, want)
	if raw, err := os.ReadFile(filepath.Join(to, "data/system/packages.xml")); err != nil || !strings.HasPrefix(string(raw), "12") {
		t.Errorf("what a program has in its memory: %.10q %v", raw, err)
	}
}

// SQLite writes its list of what is new into its memory. After the first time that says nothing of the file has changed.
func TestCopyOfMemory(t *testing.T) {
	phone := aPhone(t)
	name := filepath.Join(phone, "misc/in memory")
	must(t, os.WriteFile(name, []byte(strings.Repeat("some of it ", 800_000)), 0o600))
	f, err := os.OpenFile(name, os.O_RDWR, 0)
	must(t, err)
	defer func() { _ = f.Close() }()
	mapped, err := unix.Mmap(int(f.Fd()), 0, 8<<20, unix.PROT_READ|unix.PROT_WRITE, unix.MAP_SHARED)
	must(t, err)
	defer func() { _ = unix.Munmap(mapped) }()
	stop, stands := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(stands)
		for n := uint64(1); ; n++ {
			select {
			case <-stop:
				return
			default:
				binary.LittleEndian.PutUint64(mapped, n)
				binary.LittleEndian.PutUint64(mapped[len(mapped)-8:], n)
			}
		}
	}()
	to := phone + ".copy"
	t.Cleanup(func() { open(to) })
	_, _, err = keep.Copy(t.Context(), []keep.Part{keep.Android(phone)}, to, func(do func(context.Context) error) error {
		close(stop)
		<-stands
		return do(t.Context())
	})
	must(t, err)
	is, err := os.ReadFile(filepath.Join(to, "data/misc/in memory"))
	must(t, err)
	if want, _ := os.ReadFile(name); !bytes.Equal(is, want) {
		t.Errorf("the copy has %d, and the phone had %d", binary.LittleEndian.Uint64(is), binary.LittleEndian.Uint64(want))
	}
}

// On a Mac not even the first time says so. The memory of this machine is such a system when it has the files.
func TestCopyThatIsNotTold(t *testing.T) {
	memory, err := os.MkdirTemp("/dev/shm", "phone-")
	if err != nil {
		t.Skip("NOT RUN: no files in memory here")
	}
	t.Cleanup(func() { _ = os.RemoveAll(memory) })
	for _, saysNothing := range []bool{true, false} {
		keep.SaysNothing(saysNothing)
		t.Cleanup(func() { keep.SaysNothing(false) })
		phone := filepath.Join(memory, fmt.Sprint(saysNothing))
		must(t, os.Mkdir(phone, 0o700))
		in := func(name string) string { return filepath.Join(phone, name) }
		for _, name := range []string{"settings", "other"} {
			must(t, os.WriteFile(in(name), []byte(strings.Repeat("before ", 1<<17)), 0o600))
		}
		f, err := os.OpenFile(in("settings"), os.O_RDWR, 0)
		must(t, err)
		mapped, err := unix.Mmap(int(f.Fd()), 0, 700_000, unix.PROT_READ|unix.PROT_WRITE, unix.MAP_SHARED)
		must(t, err)
		copy(mapped[600_000:], "later ")    // the first time is told here, too
		time.Sleep(1100 * time.Millisecond) // from here on a file is old
		copied, _, err := keep.Copy(t.Context(), []keep.Part{{Name: "home", Folder: phone}}, phone+".copy", func(do func(context.Context) error) error {
			copy(mapped[600_000:], "AFTER")
			return do(t.Context())
		})
		must(t, errors.Join(err, unix.Munmap(mapped), f.Close()))
		is, err := os.ReadFile(filepath.Join(copied[0].Folder, "settings"))
		must(t, err)
		if bytes.Contains(is, []byte("AFTER")) != saysNothing {
			t.Errorf("nothing is told: %v, and the copy has it: %v", saysNothing, !saysNothing)
		}
	}
}

// Nobody waits for a copy that needs too long, whether it reads or writes at that moment, and the error says whose limit it was.
func TestCopyThatIsTooSlow(t *testing.T) {
	for _, saysNothing := range []bool{true, false} {
		keep.SaysNothing(saysNothing)
		t.Cleanup(func() { keep.SaysNothing(false) })
		phone, tooLong := t.TempDir(), errors.New("too long")
		must(t, os.WriteFile(filepath.Join(phone, "one"), []byte("before"), 0o600))
		_, _, err := keep.Copy(t.Context(), []keep.Part{{Name: "home", Folder: phone}}, phone+".copy", func(do func(context.Context) error) error {
			ctx, cancel := context.WithCancelCause(t.Context())
			cancel(tooLong)
			return do(ctx)
		})
		if !errors.Is(err, tooLong) {
			t.Errorf("it says %v", err)
		}
	}
}

// Several parts are of one moment, and each gets its folder.
func TestCopyParts(t *testing.T) {
	phone := t.TempDir()
	in := func(name string) string { return filepath.Join(phone, name) }
	for _, folder := range []string{"chains", "app/Library/Caches/x", "app/tmp", "app/Documents", "one", "two"} {
		must(t, os.MkdirAll(in(folder), 0o700))
	}
	files := []string{"chains/k", "app/Documents/d", "one/1", "two/2"}
	write := func(what string) {
		for _, name := range append(files, "app/Library/Caches/x/c", "app/tmp/t", "app/"+keep.ContainerList, "two/"+keep.ContainerList) {
			must(t, os.WriteFile(in(name), []byte(what), 0o600))
		}
	}
	write("before")
	head := keep.Head{Recipe: keep.RecipeIPhone, System: "26.5", Groups: []string{"group.one", "group.two"}}
	parts := keep.IPhone(in("chains"), in("app"), []string{in("one"), in("two")})
	copied, _, err := keep.Copy(t.Context(), parts, in("copy"), func(do func(context.Context) error) error {
		write("after")
		return do(t.Context())
	})
	must(t, err)
	file := filepath.Join(phone, "phone.data")
	f, err := os.Create(file)
	must(t, err)
	_, err = keep.Pack(t.Context(), f, 1<<30, head, copied)
	must(t, errors.Join(err, f.Close()))
	p, err := keep.Open(file)
	must(t, err)
	defer func() { _ = p.Close() }()
	must(t, os.Mkdir(in("next"), 0o700))
	must(t, p.Unpack(t.Context(), keep.IPhone(in("next/chains"), in("next/app"), []string{in("next/one"), in("next/two")})))
	var is []string
	must(t, filepath.WalkDir(in("next"), func(path string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			raw, _ := os.ReadFile(path)
			name, _ := filepath.Rel(in("next"), path)
			is = append(is, name+" "+string(raw))
		}
		return err
	}))
	if want := []string{"app/Documents/d after", "chains/k after", "one/1 after", "two/2 after"}; !slices.Equal(is, want) || !slices.Equal(p.Groups, head.Groups) {
		t.Errorf("the package has %q of %q", is, p.Groups)
	}
	if _, err := os.Stat(in("next/app/Library/Caches")); err != nil {
		t.Errorf("the folder that is emptied: %v", err)
	}
	// One part less than was made: not a phone of ours.
	if err := p.Unpack(t.Context(), keep.IPhone(in("next/a"), in("next/b"), nil)); !errors.Is(err, keep.ErrUnreadable) {
		t.Errorf("with a part too many: %v", err)
	}
}

// A phone that works while it is copied does not break the copy, and the phone always goes on. On a Mac it is gone through once more before
// the standstill, and the apps go on writing meanwhile.
func TestCopyBesideWork(t *testing.T) {
	for _, mac := range []bool{false, true} {
		t.Run(fmt.Sprintf("a Mac: %v", mac), func(t *testing.T) {
			keep.SaysNothing(mac)
			defer keep.SaysNothing(false)
			copyBesideWork(t)
		})
	}
}

func copyBesideWork(t *testing.T) {
	phone := aPhone(t)
	stop := make(chan struct{})
	var works sync.WaitGroup
	var still sync.RWMutex
	for n := range 2 {
		works.Go(func() {
			name := filepath.Join(phone, "misc", string(rune('a'+n)))
			for i := 0; ; i++ {
				select {
				case <-stop:
					return
				case <-time.After(100 * time.Microsecond):
				}
				still.RLock()
				_ = os.RemoveAll(name)
				if i%2 == 0 {
					_ = os.MkdirAll(name+"/x/y", 0o755)
					_ = os.WriteFile(name+"/x/y/z", []byte(strings.Repeat("z", i%5000)), 0o600)
				} else {
					_ = os.Symlink("sign-in", name)
				}
				still.RUnlock()
			}
		})
	}
	here := make([]string, 8)
	for n := range here {
		here[n] = filepath.Join(phone, "misc", fmt.Sprintf("folder %d", n))
		must(t, errors.Join(os.Mkdir(here[n], 0o755), os.WriteFile(here[n]+"/inside", []byte(here[n]), 0o600)))
	}
	works.Go(func() { // folders with something in them that are gone, and there again a moment later
		for {
			for _, name := range here {
				select {
				case <-stop:
					return
				default:
				}
				still.RLock()
				_ = errors.Join(os.Rename(name, name+" away"), os.Rename(name+" away", name))
				still.RUnlock()
			}
		}
	})
	works.Go(func() { // as iOS writes: a new file beside the old one, and then it takes its place
		for i := 0; ; i++ {
			select {
			case <-stop:
				return
			default:
			}
			still.RLock()
			next := filepath.Join(phone, "misc", fmt.Sprintf("beat.txt.sb-%d", i))
			_ = errors.Join(os.WriteFile(next, []byte(fmt.Sprint(i)), 0o600), os.Rename(next, filepath.Join(phone, "misc/beat.txt")))
			still.RUnlock()
		}
	})
	for range 20 {
		to := phone + ".copy"
		var want map[string]string
		_, _, err := keep.Copy(t.Context(), []keep.Part{keep.Android(phone)}, to, func(do func(context.Context) error) error {
			still.Lock()
			defer still.Unlock()
			want = wants(t, phone)
			return do(t.Context())
		})
		must(t, err)
		same(t, list(t, filepath.Join(to, "data")), want)
		open(to)
		must(t, os.RemoveAll(to))
	}
	close(stop)
	works.Wait()
	broken := errors.New("it does not stand still")
	if _, _, err := keep.Copy(t.Context(), []keep.Part{keep.Android(phone)}, phone+".copy", func(func(context.Context) error) error { return broken }); !errors.Is(err, broken) {
		t.Errorf("a phone that does not stand still: %v", err)
	}
}

// Nothing is read through a link that is put where a folder was.
func TestCopyFollowsNothing(t *testing.T) {
	phone := aPhone(t)
	outside := t.TempDir()
	must(t, os.WriteFile(filepath.Join(outside, "secret"), []byte("of the machine"), 0o600))
	must(t, os.MkdirAll(filepath.Join(phone, "misc/swapped"), 0o755))
	must(t, os.WriteFile(filepath.Join(phone, "misc/swapped/secret"), []byte("of the phone"), 0o600))
	to := phone + ".copy"
	t.Cleanup(func() { open(to) })
	_, _, err := keep.Copy(t.Context(), []keep.Part{keep.Android(phone)}, to, func(do func(context.Context) error) error {
		must(t, errors.Join(os.RemoveAll(filepath.Join(phone, "misc/swapped")), os.Symlink(outside, filepath.Join(phone, "misc/swapped"))))
		must(t, syscall.Mkfifo(filepath.Join(phone, "misc/another pipe"), 0o600))
		return do(t.Context())
	})
	must(t, err)
	if all := list(t, filepath.Join(to, "data")); all["misc/swapped"] != "" || all["misc/swapped/secret"] != "" || all["misc/another pipe"] != "" {
		t.Errorf("the copy has %q", all["misc/swapped"])
	}
}
