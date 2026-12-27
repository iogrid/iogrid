//go:build lab && linux

package main

import (
	"context"
	"encoding/json"
	"image"
	"image/color"
	"log"
	"math/rand/v2"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/iogrid/iogrid/demo-device/internal/direct"
	"github.com/iogrid/iogrid/demo-device/internal/paint"
	"github.com/iogrid/iogrid/demo-device/internal/pretend"
	"github.com/iogrid/iogrid/demo-device/internal/wire"
)

// The measuring stand for "how smooth is it" (lab.sh). Real are: this program with its encoder, demo-gateway, the page's own code and
// Chromium. Pretended are the phone, whose glass is painted here, build-gateway, and the line of the visitor (internal/pretend).
//
// Each picture carries the time at which it was painted and how many fingers have come, as black and white fields that the page reads
// back from what it shows. So a delay is measured from glass to glass, on one clock, whichever way the picture went.

const (
	labWidth, labHeight = 400, 872
	field               = 24 // points of a field
	fields              = 16 // in a row; there are two rows, at the bottom
	labID               = "0123456789abcdef0123456789abcdef"
)

// glassy is the phone: a long page that is scrolled all the time, or stands still.
type glassy struct {
	mu      sync.Mutex
	paper   *image.RGBA
	moves   bool
	at      int
	fingers int
	paint   *paint.Painter
	kbps    int
	keys    int
}

func newGlassy() *glassy {
	g := &glassy{paper: image.NewRGBA(image.Rect(0, 0, labWidth, 4*labHeight)), moves: true}
	r := rand.New(rand.NewPCG(1, 2))
	for y := 0; y < g.paper.Rect.Max.Y; y += 8 {
		row := color.RGBA{uint8(200 + r.IntN(55)), uint8(200 + r.IntN(55)), uint8(200 + r.IntN(55)), 255}
		for x := 0; x < labWidth; x += 4 {
			ink := row
			if y%16 == 0 && r.IntN(3) > 0 { // lines of something like letters
				ink = color.RGBA{uint8(r.IntN(120)), uint8(r.IntN(120)), uint8(r.IntN(120)), 255}
			}
			for dy := range 8 {
				for dx := range 4 {
					g.paper.SetRGBA(x+dx, y+dy, ink)
				}
			}
		}
	}
	return g
}

func (g *glassy) tell(format string, args ...any) {
	switch format {
	case "show":
		g.paint.Show()
	case "keyframe":
		g.mu.Lock()
		g.keys++
		g.mu.Unlock()
		g.paint.Key()
	case "kbps %d":
		g.mu.Lock()
		g.kbps = args[0].(int)
		g.mu.Unlock()
		g.paint.Rate(args[0].(int))
	case "codec %s":
		g.paint.JPEG(args[0] == "jpeg")
	}
}

// draws paints the glass as it is now.
func (g *glassy) draws(finger bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if finger {
		g.fingers++
	}
	if !finger && !g.moves {
		return
	}
	if g.moves {
		g.at = (g.at + 6) % (3 * labHeight)
	}
	out := image.NewRGBA(image.Rect(0, 0, labWidth, labHeight))
	from := g.paper.PixOffset(0, g.at)
	copy(out.Pix, g.paper.Pix[from:from+len(out.Pix)])
	if g.moves { // and a film in it, which takes all the rate that there is
		for y := 100; y < 340; y += 4 {
			for x := 40; x < 360; x += 4 {
				ink := color.RGBA{uint8(rand.IntN(90)), uint8(60 + rand.IntN(90)), uint8(rand.IntN(200)), 255}
				for i := range 16 {
					out.SetRGBA(x+i%4, y+i/4, ink)
				}
			}
		}
	}
	word := uint32(time.Now().UnixMilli()&0xffffff)<<8 | uint32(g.fingers&0xff)
	for i := range 32 {
		c := color.RGBA{0, 0, 0, 255}
		if word>>(31-i)&1 == 1 {
			c = color.RGBA{255, 255, 255, 255}
		}
		left, top := 8+i%fields*field, labHeight-(2-i/fields)*field
		for y := range field {
			for x := range field {
				out.SetRGBA(left+x, top+y, c)
			}
		}
	}
	g.paint.Take(labWidth, labHeight, out.Stride, out.Pix)
}

func TestLab(t *testing.T) {
	gateway, page, driver := os.Getenv("LAB_GATEWAY"), os.Getenv("LAB_PAGE"), os.Getenv("LAB_DRIVER")
	if gateway == "" || page == "" || driver == "" {
		t.Skip("NOT RUN: lab.sh starts this")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	wire.InnerToo = true
	log.SetFlags(log.Lmicroseconds)

	var again atomic.Value // the hash of the key with which the machine comes back
	var taken atomic.Bool
	again.Store("")
	builds := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var asks struct {
			Relay string `json:"relay"`
			Epoch int64  `json:"epoch"`
			As    string `json:"as"`
			Key   string `json:"key_sha256"`
			Again string `json:"again_sha256"`
		}
		_ = json.NewDecoder(r.Body).Decode(&asks)
		if asks.Again != "" {
			again.Store(asks.Again)
		}
		// Whoever comes first makes the session, and all others find it there.
		mine := asks.Epoch != 0 || taken.CompareAndSwap(false, true)
		has := again.Load().(string)
		_ = json.NewEncoder(w).Encode(map[string]any{"mine": mine, "holder": asks.Relay, "epoch": 1, "state": map[string]any{"state": "running", "app": "Lab"}, "idle_seconds": 0,
			"lease_seconds": 30, "returns": true, "had": has != "", "again": asks.As == "device" && has != "" && asks.Key == has, "direct": true, "stun": []string{}})
	}))
	defer builds.Close()

	line := pretend.New(pretend.Form{}, pretend.Form{})
	network, err := line.Net()
	if err != nil {
		t.Fatal(err)
	}
	direct.Network = network
	free := func() string {
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = l.Close() }()
		return l.Addr().String()
	}
	edge, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	g := newGlassy()

	mux := http.NewServeMux()
	type form struct{ Kbps, Delay, Queue, Loss float64 }
	mux.HandleFunc("POST /lab/line", func(w http.ResponseWriter, r *http.Request) {
		var to struct {
			Down, Up form
			Change   bool
			NoUDP    bool
		}
		if err := json.NewDecoder(r.Body).Decode(&to); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		of := func(f form) pretend.Form {
			ms := func(v float64) time.Duration { return time.Duration(v * float64(time.Millisecond)) }
			return pretend.Form{Kbps: int(f.Kbps), Delay: ms(f.Delay), Queue: ms(f.Queue), Loss: f.Loss}
		}
		if to.Change {
			line.Change()
		}
		line.NoUDP(to.NoUDP)
		line.Set(of(to.Down), of(to.Up))
	})
	mux.HandleFunc("POST /lab/moves", func(w http.ResponseWriter, r *http.Request) {
		g.mu.Lock()
		g.moves = r.URL.Query().Get("yes") == "1"
		g.mu.Unlock()
	})
	mux.HandleFunc("GET /lab/now", func(w http.ResponseWriter, r *http.Request) {
		g.mu.Lock()
		defer g.mu.Unlock()
		var used syscall.Rusage
		_ = syscall.Getrusage(syscall.RUSAGE_SELF, &used)
		_ = json.NewEncoder(w).Encode(map[string]any{"kbps": g.kbps, "keys": g.keys, "cpu_ms": time.Duration(used.Utime.Nano() + used.Stime.Nano()).Milliseconds()})
	})
	mux.Handle("/", http.FileServer(http.Dir(page)))
	site := httptest.NewServer(mux)
	defer site.Close()

	listens := free()
	relay := exec.CommandContext(ctx, gateway)
	relay.Env = append(os.Environ(), "LISTEN_ADDR="+listens, "DEMO_GATEWAY_PODS_ADDR="+free(), "POD_IP=127.0.0.1", "BUILD_GATEWAY_URL="+builds.URL,
		"DEMO_GATEWAY_TOKEN=only-for-the-lab", "DEMO_GATEWAY_ORIGINS="+site.URL)
	relay.Stdout, relay.Stderr = os.Stdout, os.Stderr
	relay.Cancel = func() error { return relay.Process.Signal(syscall.SIGKILL) }
	if err := relay.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { cancel(); _ = relay.Wait() }()
	for from := time.Now(); ; time.Sleep(50 * time.Millisecond) {
		if res, err := http.Get("http://" + listens + "/healthz"); err == nil {
			_ = res.Body.Close()
			break
		} else if time.Since(from) > 20*time.Second {
			t.Fatal(err)
		}
	}
	go line.Edge(edge, listens)

	d := newDemo(settings{url: "ws://" + listens + "/v1/demos/" + labID + "/device", key: "only-for-the-lab", work: t.TempDir(), first: 10 * time.Second})
	d.form = wire.Form{Width: labWidth, Height: labHeight, Codec: "avc1.42c01f"}
	g.paint = &paint.Painter{New: encoder(filepath.Dir(os.Getenv("OPENH264"))), Picture: d.picture, Form: func(f wire.Form) { d.said(heard{Form: f}) }}
	g.paint.Start(d.pace.kbps())
	d.visit = func(ctx context.Context) error {
		var all sync.WaitGroup
		defer all.Wait()
		all.Go(func() {
			if err := g.paint.Run(ctx); err != nil {
				t.Error(err)
			}
		})
		all.Go(func() {
			for {
				m, err := d.hands.take(ctx)
				if err != nil {
					return
				}
				if m.T == "touch" && m.Phase == "down" {
					g.draws(true)
				}
			}
		})
		g.draws(true)
		d.give(g)
		d.say(running)
		tick := time.NewTicker(time.Second / 30)
		defer tick.Stop()
		again := time.NewTicker(500 * time.Millisecond) // as watch does
		defer again.Stop()
		for {
			select {
			case <-ctx.Done():
				return nil
			case <-again.C:
				if _, changed := d.pace.again(time.Now()); changed {
					d.tune()
				}
			case <-tick.C:
				g.draws(false)
			}
		}
	}
	ended := make(chan error, 1)
	go func() { ended <- d.run(ctx) }()

	drive := exec.CommandContext(ctx, "node", driver)
	drive.Env = append(os.Environ(), "LAB_SITE="+site.URL, "LAB_EDGE=http://"+edge.Addr().String(), "LAB_ID="+labID)
	drive.Stdout, drive.Stderr = os.Stdout, os.Stderr
	if err := drive.Run(); err != nil {
		t.Error("the driver: ", err)
	}
	cancel()
	<-ended
}
