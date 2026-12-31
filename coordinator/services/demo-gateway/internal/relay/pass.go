package relay

import (
	"context"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/coder/websocket"

	"github.com/iogrid/iogrid/coordinator/services/demo-gateway/internal/control"
	"github.com/iogrid/iogrid/coordinator/services/demo-gateway/internal/wire"
)

// toPods connects to other pods. No proxy: the token goes to a pod of ours or nowhere.
var toPods = &http.Client{
	Transport:     &http.Transport{DialContext: (&net.Dialer{Timeout: 3 * time.Second}).DialContext},
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

// passOn connects the socket to the pod that has the demo. Each message is written before
// the next one is read, so a slow end slows the other one down as if they were connected
// directly, and nothing piles up here.
func (h *Hub) passOn(ctx context.Context, conn *socket, holder string, a *control.Answer, id, as string) {
	log := h.log.With(slog.String("demo_id", id), slog.String("as", as))
	limit := int64(wire.MaxPicture)
	to, cancel := context.WithTimeout(ctx, h.seconds(firstWithin))
	dialled, res, err := websocket.Dial(to, "ws://"+holder+"/internal/v1/demos/"+id+"/"+as, &websocket.DialOptions{
		HTTPClient: toPods, Subprotocols: []string{wire.Protocol}, CompressionMode: websocket.CompressionDisabled,
		HTTPHeader: http.Header{"Authorization": {"Bearer " + h.Token}},
	})
	cancel()
	if err != nil {
		status := 0
		if res != nil {
			status = res.StatusCode
		}
		log.Warn("the pod that has the demo cannot be reached", slog.Int64("epoch", a.Epoch), slog.Int("status", status), slog.String("error", err.Error()))
		_ = conn.Close(websocket.StatusServiceRestart, "")
		return
	}
	far := &socket{Conn: dialled}
	defer func() { _ = far.CloseNow() }()
	far.SetReadLimit(limit)
	ctx, cancel = context.WithCancel(ctx)
	defer cancel()
	ended := make(chan struct{}, 2)
	go func() { h.copy(ctx, far, conn); ended <- struct{}{} }()
	go func() { h.copy(ctx, conn, far); ended <- struct{}{} }()
	select {
	case <-ended:
	case <-h.stops:
		// Both come again, through a pod that stays.
		go func() { _ = far.Close(websocket.StatusServiceRestart, "") }()
		_ = conn.Close(websocket.StatusServiceRestart, "")
	}
	select { // the other direction ends with the answer to the close message
	case <-ended:
	case <-time.After(5 * h.Second):
	}
}

// copy passes messages on until one end closes, and gives its code to the other.
func (h *Hub) copy(ctx context.Context, from, to *socket) {
	out := newPaced(to.Conn, h.Second, nil)
	for {
		if out.ready(ctx) != nil {
			_ = to.CloseNow()
			_ = from.Close(websocket.StatusServiceRestart, "")
			return
		}
		kind, raw, err := from.Read(ctx)
		if err != nil {
			code := websocket.CloseStatus(err)
			if code != websocket.StatusNormalClosure && code != websocket.StatusGoingAway && code != websocket.StatusMessageTooBig && code != websocket.StatusPolicyViolation && code < 4000 {
				code = websocket.StatusServiceRestart // the connection broke: both may try again
			}
			_ = to.Close(code, "")
			return
		}
		if out.write(ctx, kind, raw) != nil {
			return // `to` has ended: the other direction reads why, and tells `from`
		}
	}
}

func websocketProtocols(r *http.Request) (all []string) {
	for _, line := range r.Header.Values("Sec-WebSocket-Protocol") {
		for p := range strings.SplitSeq(line, ",") {
			all = append(all, strings.TrimSpace(p))
		}
	}
	return all
}
