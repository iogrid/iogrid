package direct_test

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/iogrid/iogrid/coordinator/direct"
)

// TestMeasure prints the numbers of docs/contracts/direct-v1.md, section 9. It takes a minute, and runs only
// when IOGRID_MEASURE is set.
func TestMeasure(t *testing.T) {
	if os.Getenv("IOGRID_MEASURE") == "" {
		t.Skip("IOGRID_MEASURE is not set")
	}
	t.Run("first byte", measureFirstByte)
	t.Run("delay", measureDelay)
	t.Run("loss", measureLoss)
	t.Run("home line", measureHomeLine)
	t.Run("speed", measureSpeed)
}

// ask is one small request, and how long its whole answer took.
func ask(t testing.TB, client *http.Client, url string) time.Duration {
	t.Helper()
	began := time.Now()
	answer := must[*http.Response](t)(client.Get(url))
	_, _ = io.Copy(io.Discard, answer.Body)
	_ = answer.Body.Close()
	return time.Since(began)
}

func many(t testing.TB, n int, client *http.Client, url string) (middle, worst time.Duration) {
	all := make([]time.Duration, n)
	for i := range all {
		all[i] = ask(t, client, url)
	}
	slices.Sort(all)
	return all[n/2], all[n*95/100]
}

func ms(d time.Duration) string {
	return strconv.FormatFloat(float64(d.Microseconds())/1000, 'f', 1, 64)
}

func measureFirstByte(t *testing.T) {
	w := newWorld(t, near(port, port))
	began := time.Now()
	end := w.connect(nil)
	url := w.local(end).URL
	ask(t, http.DefaultClient, url)
	t.Logf("TABLE|first byte after the start of the tool|%s ms|through the door", ms(time.Since(began)))
	w.waitFor(end, direct.ByRelay, 5*time.Second)
	t.Logf("TABLE|the two ends are connected over our service|%s ms after the start|", ms(time.Since(began)))
	w.waitFor(end, direct.ByDirect, 5*time.Second)
	t.Logf("TABLE|the direct way is open|%s ms after the start|", ms(time.Since(began)))
}

func measureDelay(t *testing.T) {
	w := newWorld(t, near(port, port))
	w.broken.Store(true)
	program := "http://" + w.programs[w.runs[0].ProviderID] + "/x"
	plain := &http.Client{Transport: &http.Transport{DialContext: w.slow(&w.conns, w.s.between)}}
	ask(t, plain, program)
	middle, worst := many(t, 100, plain, program)
	t.Logf("TABLE|request, plain connection that is open already|%s ms|95 %%: %s ms", ms(middle), ms(worst))
	anew := &http.Client{Transport: &http.Transport{DialContext: w.slow(&w.conns, w.s.between), DisableKeepAlives: true}}
	middle, worst = many(t, 20, anew, program)
	t.Logf("TABLE|request, plain connection that is opened for it|%s ms|95 %%: %s ms", ms(middle), ms(worst))
	door := &http.Client{Transport: w.client().Transport}
	ask(t, door, w.door().String()+"/x")
	middle, worst = many(t, 50, door, w.door().String()+"/x")
	t.Logf("TABLE|request, through the door|%s ms|95 %%: %s ms", ms(middle), ms(worst))
	end := w.connect(nil)
	url := w.local(end).URL + "/x"
	w.waitFor(end, direct.ByRelay, 5*time.Second)
	middle, worst = many(t, 50, http.DefaultClient, url)
	t.Logf("TABLE|request, over our service|%s ms|95 %%: %s ms", ms(middle), ms(worst))
	w.broken.Store(false)
	w.waitFor(end, direct.ByDirect, 40*time.Second)
	middle, worst = many(t, 100, http.DefaultClient, url)
	t.Logf("TABLE|request, direct|%s ms|95 %%: %s ms", ms(middle), ms(worst))
}

func measureLoss(t *testing.T) {
	for _, rate := range []string{"cubic", "bbr", ""} {
		for _, loss := range []float64{0, 0.02, 0.05} {
			s := near(port, port)
			s.loss, s.rate = loss, rate
			w := newWorld(t, s)
			end := w.connect(nil)
			if _, now := w.waitFor(end, direct.ByDirect, 20*time.Second); now == nil {
				t.Fatal("no direct way")
			}
			url := w.local(end).URL
			middle, worst := many(t, 100, http.DefaultClient, url+"/x")
			const size, small = 8 << 20, 1 << 20
			began := time.Now()
			if err := <-w.download(url, size); err != nil {
				t.Fatal(err)
			}
			down := time.Since(began)
			began = time.Now()
			answer := must[*http.Response](t)(http.Post(url+"/up", "text/plain", bytes.NewReader(make([]byte, small)))) //nolint:gosec,noctx // ours
			up := time.Since(began)
			_ = answer.Body.Close()
			way := end.Nearest()[0].Now().Way
			t.Logf("TABLE|loss %.0f %%, rate %q|request %s ms, 95 %%: %s ms|from the home %.0f Mbit/s, to it %.0f Mbit/s, way at the end: %s",
				loss*100, rate, ms(middle), ms(worst), speed(size, down), speed(small, up), way)
		}
	}
}

// measureHomeLine is a large download from a home that can send 40 Mbit/s, and what small requests feel meanwhile.
func measureHomeLine(t *testing.T) {
	for _, rate := range []string{"cubic", "bbr", ""} {
		for _, loss := range []float64{0, 0.02} {
			s := near(port, port)
			s.uplink, s.rate, s.loss = 40, rate, loss
			w := newWorld(t, s)
			end := w.connect(nil)
			if _, now := w.waitFor(end, direct.ByDirect, 20*time.Second); now == nil {
				t.Fatal("no direct way")
			}
			url := w.local(end).URL
			const size = 16 << 20
			began := time.Now()
			body := w.download(url, size)
			time.Sleep(time.Second)
			middle, worst := many(t, 10, http.DefaultClient, url+"/x")
			if err := <-body; err != nil {
				t.Fatal(err)
			}
			t.Logf("TABLE|a home that sends 40 Mbit/s, loss %.0f %%, rate %q|%.0f Mbit/s|small requests meanwhile %s ms, 95 %%: %s ms",
				loss*100, rate, speed(size, time.Since(began)), ms(middle), ms(worst))
		}
	}
}

func speed(size int, d time.Duration) float64 { return float64(size) * 8 / 1e6 / d.Seconds() }

// used is the processor time of a program so far.
func used(pid int) time.Duration {
	if pid == os.Getpid() {
		var u syscall.Rusage
		_ = syscall.Getrusage(syscall.RUSAGE_SELF, &u)
		return time.Duration(u.Utime.Nano() + u.Stime.Nano())
	}
	raw, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return 0
	}
	_, after, _ := strings.Cut(string(raw), ") ")
	f := strings.Fields(after)
	user, _ := strconv.Atoi(f[11])
	system, _ := strconv.Atoi(f[12])
	return time.Duration(user+system) * 10 * time.Millisecond
}

func measureSpeed(t *testing.T) {
	const size = 1 << 30
	for _, rate := range []string{"cubic", "bbr", ""} {
		w := newWorld(t, setting{real: true, rate: rate})
		pid := w.homes[0].Process.Pid
		take := func(name string, client *http.Client, url string) {
			began, tool, home := time.Now(), used(os.Getpid()), used(pid)
			answer := must[*http.Response](t)(client.Get(fmt.Sprintf("%s/bytes/%d", url, size)))
			n, err := io.Copy(io.Discard, answer.Body)
			_ = answer.Body.Close()
			if err != nil || n != size {
				t.Fatalf("%s: %d bytes, %v", name, n, err)
			}
			took := time.Since(began)
			t.Logf("TABLE|1 GB, %s|%.0f Mbit/s|processor: this end %.1f s, the home %.1f s", name, speed(size, took),
				(used(os.Getpid()) - tool).Seconds(), (used(pid) - home).Seconds())
		}
		dial := func(ctx context.Context, network, address string) (net.Conn, error) {
			return new(net.Dialer).DialContext(ctx, network, address)
		}
		if rate == "" {
			take("plain connection", &http.Client{Transport: &http.Transport{DialContext: dial}}, "http://"+w.programs[w.runs[0].ProviderID])
		}
		end := w.connect(nil)
		_, now := w.waitFor(end, direct.ByDirect, 10*time.Second)
		if now == nil {
			t.Skip("NOT RUN: this computer has no address that it can reach itself at")
		}
		t.Logf("the way is %s, IPv6: %v", now.Type, now.IPv6)
		take(fmt.Sprintf("direct, rate %q", rate), http.DefaultClient, w.local(end).URL)
	}
}
