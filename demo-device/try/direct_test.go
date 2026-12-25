package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/iogrid/iogrid/demo-device/internal/direct"
	"github.com/iogrid/iogrid/demo-device/internal/wire"
)

// The trial of the direct way costs a turn on a Mac. So it is tried here first, with a device that answers each touch
// with a picture, and shows 30 a second after a tap at the lower left.
type quick struct {
	conn  *websocket.Conn
	ways  *direct.Ways
	heard string // the file of the probe

	mu    sync.Mutex
	goes  direct.Way
	todo  chan string
	moves bool
}

func (q *quick) Do(m wire.Message) {
	if m.Phase == "down" {
		q.todo <- "picture"
	}
	if m.X < 0.1 && m.Phase == "down" {
		_ = os.WriteFile(q.heard, []byte(`{"at":4000000000000,"what":"fps","v":30}`+"\n"), 0o600)
		q.todo <- "move"
	}
}
func (q *quick) Say(m []byte) { q.todo <- "say " + string(m) }
func (q *quick) KeyFrame()    { q.todo <- "key" }
func (q *quick) Rate(int)     {}
func (q *quick) Way(to direct.Way) {
	q.mu.Lock()
	q.goes = to
	q.mu.Unlock()
	if to != direct.Direct {
		q.todo <- "key"
	}
}

func (q *quick) run(ctx context.Context) {
	tick := time.NewTicker(33 * time.Millisecond)
	defer tick.Stop()
	for {
		what := "tick"
		select {
		case <-ctx.Done():
			return
		case what = <-q.todo:
		case <-tick.C:
		}
		if say, ok := strings.CutPrefix(what, "say "); ok {
			_ = q.conn.Write(ctx, websocket.MessageText, []byte(say))
			continue
		}
		q.moves = q.moves || what == "move"
		if what == "tick" && !q.moves {
			continue
		}
		data := append([]byte{0, 0, 0, 1, 0x67, 0x42, 0xe0, 0x28, 0, 0, 0, 1, 0x68, 0xce, 0, 0, 0, 1, 0x65}, make([]byte, 3000)...)
		q.ways.Show(direct.Picture{Key: true, At: time.Now(), Data: data})
		q.mu.Lock()
		goes := q.goes
		q.mu.Unlock()
		if goes != direct.Direct {
			_ = q.conn.Write(ctx, websocket.MessageBinary, wire.Picture(wire.H264, true, 1, 1, data))
		}
	}
}

func TestDirect(t *testing.T) {
	wire.InnerToo, servers = true, nil
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	v := &visitor{folder: t.TempDir(), from: time.Now(), conns: make(chan *websocket.Conn, 1), dark: true}
	v.heard = filepath.Join(v.folder, "heard.jsonl")
	relay := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		conn.SetReadLimit(wire.MaxPicture)
		v.conns <- conn
		<-ctx.Done()
	}))
	defer relay.Close()
	defer cancel()
	conn, _, err := websocket.Dial(ctx, strings.Replace(relay.URL, "http", "ws", 1), nil)
	if err != nil {
		t.Fatal(err)
	}
	q := &quick{conn: conn, heard: v.heard, todo: make(chan string, 1000)}
	q.ways = direct.New(q, t.Logf)
	defer q.ways.Close()
	go q.run(ctx)
	go func() {
		for {
			_, raw, err := conn.Read(ctx)
			if err != nil {
				return
			}
			if m, err := wire.Read(raw); err == nil {
				q.ways.Relayed(m)
			}
		}
	}()
	v.conn = <-v.conns
	go v.read()
	answer, err := v.direct()
	t.Logf("%+v", answer)
	if err != nil {
		t.Fatal(err)
	}
	if film, err := os.Stat(filepath.Join(v.folder, "direct.h264")); err != nil || film.Size() < 100_000 {
		t.Errorf("the film: %v %v", film, err)
	}
}
