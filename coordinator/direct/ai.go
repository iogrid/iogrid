package direct

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"
	"sync"
)

// LocalAI is an address on the customer's own computer with ioGrid's models in the form of OpenAI's API:
// http://127.0.0.1:…/v1. Chats and speech go to the nearest home with that model. Everything else, and these
// as well while no home is connected, goes to the door.
type LocalAI struct {
	// Door is https://…/v1/ai. Without a Door nothing goes there, and what only the door can do is refused.
	Door *url.URL
	Key  string
	HTTP http.RoundTripper
	// Connect makes the end for a model. It is called once for each.
	Connect func(model string) (*End, error)

	mu    sync.Mutex
	ends  map[string]*End
	once  sync.Once
	proxy *httputil.ReverseProxy
}

const (
	// mostOfQuestion is what the door takes as well.
	mostOfQuestion = 8 << 20
	// mostModels keeps a program that makes names up from opening a socket for each.
	mostModels = 16

	chatPath   = "/v1/chat/completions"
	speechPath = "/v1/audio/speech"
)

func (l *LocalAI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !isOwn(r) {
		fail(w, http.StatusForbidden, "other_site", "This address is for programs on this computer, not for web pages of others.")
		return
	}
	l.once.Do(func() { l.proxy = newProxy(l) })
	r.Header.Del("Authorization") // the libraries want some key there; ours is with this program
	l.proxy.ServeHTTP(w, r)
}

// end returns the connections for a model, and begins to connect at the first question.
func (l *LocalAI) end(model string) *End {
	l.mu.Lock()
	defer l.mu.Unlock()
	if e, ok := l.ends[model]; ok {
		return e
	}
	if model == "" || len(l.ends) >= mostModels {
		return nil
	}
	e, err := l.Connect(model)
	if err != nil {
		e = nil
	}
	if l.ends == nil {
		l.ends = map[string]*End{}
	}
	l.ends[model] = e
	return e
}

// usualTokens is how long an answer may be whose customer names no limit.
const usualTokens = 4096

// asked is what matters of a question here.
type asked struct {
	letters   int
	Tokens    *uint64 `json:"max_completion_tokens"`
	OldTokens *uint64 `json:"max_tokens"`

	Model  string `json:"model"`
	Stream bool   `json:"stream"`
	Usage  *struct {
		Include bool `json:"include_usage"`
	} `json:"stream_options"`
	Input string `json:"input"`
}

func (q asked) question() question {
	tokens := uint64(usualTokens)
	if q.Tokens != nil {
		tokens = *q.Tokens
	} else if q.OldTokens != nil {
		tokens = *q.OldTokens
	}
	return question{letters: uint64(q.letters), tokens: tokens} //nolint:gosec // it is not negative
}

func (l *LocalAI) RoundTrip(r *http.Request) (*http.Response, error) {
	door := func() (*http.Response, error) {
		if l.Door == nil {
			return refusal(r, http.StatusServiceUnavailable, "not_private", "No computer takes this over a line that is encrypted from end to end now, and this address uses no other. Chats and speech can go that way; transcriptions and the list of models cannot."), nil
		}
		r.URL.Path, r.URL.RawPath = strings.TrimPrefix(r.URL.Path, "/v1"), ""
		return throughDoor(r, l.Door, l.Key, l.HTTP)
	}
	if r.Method != http.MethodPost || r.URL.Path != chatPath && r.URL.Path != speechPath {
		return door()
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, mostOfQuestion+1))
	if err != nil {
		return nil, err
	}
	whole := func() io.ReadCloser { return io.NopCloser(bytes.NewReader(body)) }
	if r.Body = whole(); len(body) > mostOfQuestion {
		return refusal(r, http.StatusRequestEntityTooLarge, "too_large", "A question may have 8 MB."), nil
	}
	body = withoutNames(body)
	r.Body, r.ContentLength = whole(), int64(len(body))
	q := asked{letters: len(body)}
	if json.Unmarshal(body, &q) != nil {
		return door() // it says what is wrong
	}
	end := l.end(q.Model)
	if end == nil {
		return door()
	}
	for _, home := range end.connected(r.Context(), l.Door == nil) {
		r.Body = whole()
		answer, err := home.ask(r, q)
		// A question changes nothing anywhere, so another copy may hear it when this one has not answered.
		if err != nil && r.Context().Err() == nil {
			continue
		}
		return answer, err
	}
	r.Body = whole()
	return door()
}

func refusal(r *http.Request, status int, code, message string) *http.Response {
	raw, _ := json.Marshal(map[string]any{"error": map[string]string{"code": code, "message": message}})
	return &http.Response{
		StatusCode: status, Proto: "HTTP/1.1", ProtoMajor: 1, ProtoMinor: 1, Request: r,
		Header: http.Header{"Content-Type": {"application/json"}}, ContentLength: int64(len(raw)), Body: io.NopCloser(bytes.NewReader(raw)),
	}
}

// callHeader has the number under which both ends count this call.
const callHeader = "Iogrid-Call"

// homeSays is in an answer that is the home's own and not the model's.
const homeSays = "Iogrid-Direct"

// withoutNames takes out of a question what only says who asks. The door does not pass it on either.
func withoutNames(body []byte) []byte {
	var fields map[string]json.RawMessage
	if json.Unmarshal(body, &fields) != nil {
		return body
	}
	all := len(fields)
	for _, name := range []string{"user", "metadata", "safety_identifier", "prompt_cache_key"} {
		delete(fields, name)
	}
	if len(fields) == all {
		return body
	}
	less, err := json.Marshal(fields)
	if err != nil {
		return body
	}
	return less
}

// bare is what a home gets of a question: where it goes, its number and its body. The rest that a program and its
// libraries send with it says something about the customer, and no model needs it.
func bare(r *http.Request, call uint64) *http.Request {
	r = r.Clone(r.Context())
	r.Header = http.Header{"Content-Type": {"application/json"}, callHeader: {formatCall(call)}, "User-Agent": {""}}
	r.URL.RawQuery = ""
	return r
}

// ask puts a question to a home and counts what it uses.
func (s *Session) ask(r *http.Request, q asked) (*http.Response, error) {
	call := s.tally.next()
	r = bare(r, call)
	answer, err := s.RoundTrip(r)
	if err != nil {
		return nil, err
	}
	if said := answer.Header.Get(homeSays); said != "" {
		// The home has not asked the model: it has no credit for it, or the like.
		_ = answer.Body.Close()
		return nil, errors.New("direct: the home says " + said)
	}
	c := &counting{ReadCloser: answer.Body, tally: s.tally, call: call, ctx: r.Context()}
	switch {
	case answer.StatusCode < 200 || answer.StatusCode >= 300:
		c.used = func(bool) uint64 { return 0 }
	case r.URL.Path == speechPath:
		c.used = func(bool) uint64 { return SpeechUnits(q.Input) }
	default:
		u := &usage{question: q.question(), stream: q.Stream}
		c.saw, c.used = u.add, u.used
		if u.stream && (q.Usage == nil || !q.Usage.Include) {
			c.hide = &hider{}
			answer.ContentLength = -1
			answer.Header.Del("Content-Length")
		}
	}
	answer.Body = c
	return answer, nil
}

// counting is the body of an answer. It signs what was used when the customer has it whole, or does not want the
// rest. For half an answer that broke off nobody pays.
type counting struct {
	io.ReadCloser
	tally *tally
	call  uint64
	ctx   context.Context
	saw   func([]byte)
	used  func(ended bool) uint64
	hide  *hider
	once  sync.Once
}

func (c *counting) sign(units uint64) {
	c.once.Do(func() { c.tally.saw(Statement{Call: c.call, Units: units}) })
}

func (c *counting) Read(b []byte) (int, error) {
	if c.hide != nil {
		return c.hide.read(b, c.take)
	}
	return c.take(b)
}

func (c *counting) take(b []byte) (int, error) {
	n, err := c.ReadCloser.Read(b)
	if c.saw != nil {
		c.saw(b[:n])
	}
	switch {
	case errors.Is(err, io.EOF):
		c.sign(c.used(true))
	case err != nil && c.ctx.Err() == nil:
		c.sign(0)
	}
	return n, err
}

func (c *counting) Close() error {
	c.sign(c.used(false))
	return c.ReadCloser.Close()
}

// hider leaves out the event with the count, which the customer has not asked for: his library may stumble
// over an event without an answer. Every other event passes as soon as it is whole.
type hider struct {
	in, out []byte
	err     error
}

func (h *hider) read(b []byte, from func([]byte) (int, error)) (int, error) {
	for len(h.out) == 0 {
		if h.err != nil {
			return 0, h.err
		}
		piece := make([]byte, 16<<10)
		n, err := from(piece)
		h.in, h.err = append(h.in, piece[:n]...), err
		for {
			end := bytes.Index(h.in, []byte("\n\n"))
			if end < 0 {
				break
			}
			if event := h.in[:end+2]; !isCount(event) {
				h.out = append(h.out, event...)
			}
			h.in = h.in[end+2:]
		}
		if h.err != nil || len(h.in) > mostOfAnswer {
			h.out, h.in = append(h.out, h.in...), nil
		}
	}
	n := copy(b, h.out)
	h.out = h.out[n:]
	return n, nil
}

func isCount(event []byte) bool {
	data, ok := bytes.CutPrefix(bytes.TrimSpace(event), []byte("data:"))
	if !ok {
		return false
	}
	var said struct {
		Choices []json.RawMessage `json:"choices"`
		Usage   json.RawMessage   `json:"usage"`
	}
	return json.Unmarshal(data, &said) == nil && len(said.Choices) == 0 && len(said.Usage) > 0 && string(said.Usage) != "null"
}
