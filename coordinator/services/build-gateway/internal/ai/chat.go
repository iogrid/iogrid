package ai

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/iogrid/iogrid/coordinator/shared/direct"
)

// question is a body of POST /v1/ai/chat/completions.
type question struct {
	fields  map[string]json.RawMessage // what goes on to the model
	model   string
	stream  bool
	usage   bool // the customer wants to read what he used at the end of a stream
	most    int  // tokens of the answer, 0: he names no limit
	letters int  // bytes of what the model has to read: more than it has tokens
}

// chatFields are those of OpenAI that go on to the model as they are. Those with false are taken and left
// out: they are about their account and not about the answer. Any other field is refused, so that nobody
// believes that it does something.
var chatFields = map[string]bool{
	"messages": true, "temperature": true, "top_p": true, "stop": true, "seed": true, "frequency_penalty": true,
	"presence_penalty": true, "response_format": true, "tools": true, "tool_choice": true, "parallel_tool_calls": true,
	"reasoning_effort": true, "logprobs": true, "top_logprobs": true, "logit_bias": true,
	"model": false, "stream": false, "stream_options": false, "max_tokens": false, "max_completion_tokens": false, "n": false,
	"user": false, "metadata": false, "store": false, "service_tier": false, "safety_identifier": false, "prompt_cache_key": false,
}

func readQuestion(body []byte) (*question, *failure) {
	q := &question{fields: map[string]json.RawMessage{}}
	var all map[string]json.RawMessage
	if json.Unmarshal(body, &all) != nil {
		return nil, bad("The body is no JSON object.")
	}
	var limit, limit2, n *int
	var options *struct {
		IncludeUsage bool `json:"include_usage"`
	}
	for name, into := range map[string]any{"model": &q.model, "stream": &q.stream, "stream_options": &options,
		"max_tokens": &limit, "max_completion_tokens": &limit2, "n": &n} {
		if raw, ok := all[name]; ok && json.Unmarshal(raw, into) != nil {
			return nil, bad(name + " has a wrong form.")
		}
	}
	for name, raw := range all {
		passes, ok := chatFields[name]
		if !ok {
			return nil, bad(fmt.Sprintf("%.40q is not a field that ioGrid takes.", name))
		}
		if passes && string(raw) != "null" {
			q.fields[name] = raw
			q.letters += len(raw)
		}
	}
	if n != nil && *n != 1 {
		return nil, bad("n must be 1: ask again for another answer.")
	}
	if limit2 != nil {
		limit = limit2
	}
	if limit != nil {
		if q.most = *limit; q.most < 1 {
			return nil, bad("max_tokens must be 1 or more.")
		}
	}
	q.usage = options != nil && options.IncludeUsage
	return q, onlyText(all["messages"])
}

// onlyText says what is wrong with the messages. A picture or a sound would only bring an error of the model.
func onlyText(raw json.RawMessage) *failure {
	var messages []struct {
		Role    string          `json:"role"`
		Content json.RawMessage `json:"content"`
	}
	if json.Unmarshal(raw, &messages) != nil || len(messages) == 0 {
		return bad("messages must be a list with at least one message.")
	}
	for _, m := range messages {
		if m.Role == "" {
			return bad("Each message needs a role.")
		}
		var text *string // also for null, which a call of a tool has
		if len(m.Content) == 0 || json.Unmarshal(m.Content, &text) == nil {
			continue
		}
		var parts []struct {
			Type string `json:"type"`
		}
		if json.Unmarshal(m.Content, &parts) != nil {
			return bad("The content of a message must be a text, or a list of texts.")
		}
		for _, p := range parts {
			if p.Type != "text" {
				return bad("This model reads text only, no pictures and no sound.")
			}
		}
	}
	return nil
}

// forModel is the body that the model gets.
func (q *question) forModel(m Model) []byte {
	set := func(name string, value any) { q.fields[name], _ = json.Marshal(value) }
	set("model", m.Name)
	set("max_tokens", q.most)
	set("stream", q.stream)
	// The model keeps nothing of one customer that makes the next one's answer faster: the time would tell him.
	set("cache_prompt", false)
	if q.stream {
		set("stream_options", map[string]bool{"include_usage": true})
	}
	body, _ := json.Marshal(q.fields)
	return body
}

// ofItsForm are tokens that a model puts around the messages.
const ofItsForm = 500

// usage is what the model has counted.
type usage struct {
	In  int `json:"prompt_tokens"`
	Out int `json:"completion_tokens"`
}

func (d *Door) chat(w http.ResponseWriter, r *http.Request) {
	who, no := d.caller(r)
	if no != nil {
		d.refuse(w, r, Chat, no)
		return
	}
	defer d.keep(r, who, 1)()
	body, err := io.ReadAll(r.Body)
	if err != nil {
		d.refuse(w, r, Chat, unread(err))
		return
	}
	q, no := readQuestion(body)
	if no != nil {
		no.write(w)
		return
	}
	m, no := d.model(q.model, Chat)
	if no == nil && q.most > m.MostOut {
		no = bad("max_tokens may be at most " + strconv.Itoa(m.MostOut) + " for this model.")
	}
	if no != nil {
		no.write(w)
		return
	}
	if q.most == 0 {
		q.most = m.UsualOut
	}
	a, no := d.ask(r.Context(), call{
		who: who, model: m, units: direct.ChatUnits(min(q.letters+ofItsForm, m.Context), q.most),
		path: "/v1/chat/completions", contentType: "application/json", body: q.forModel(m), within: 5 * time.Minute,
	})
	if no != nil {
		no.write(w)
		return
	}
	out := pieces(w)
	if q.stream {
		a.end(q.pass(r, out, a))
		return
	}
	a.end(q.whole(r, out, a))
}

// left is what a customer pays who goes away before the end: what was read for him, by a usual length of a
// token, and the pieces that he got.
func (q *question) left(pieces int) int { return direct.ChatUnits(q.letters/4, pieces) }

// whole passes on an answer in one piece, and returns how it ended and what it costs.
func (q *question) whole(r *http.Request, w writer, a *answer) (string, int) {
	body, err := io.ReadAll(io.LimitReader(a.Body, maxQuestion+1))
	var said struct {
		Usage *usage `json:"usage"`
	}
	switch {
	case r.Context().Err() != nil:
		return hungUp, q.left(0)
	case err != nil && isLate(err):
		late.write(w)
		return tooLate, 0
	case err != nil || len(body) > maxQuestion || json.Unmarshal(body, &said) != nil || said.Usage == nil:
		broken.write(w)
		return itBroke, 0
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	_, _ = w.Write(body)
	return answered, direct.ChatUnits(said.Usage.In, said.Usage.Out)
}

// pass passes on a stream, event by event, and returns how it ended and what it costs. The last event of a whole stream is
// [DONE]. One that breaks off gets an error as its last event, which the libraries know, and is free.
func (q *question) pass(r *http.Request, w writer, a *answer) (string, int) {
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Accel-Buffering", "no")
	lines, got, begun := bufio.NewReaderSize(a.Body, 16<<10), 0, false
	var used *usage
	for {
		event, err := readEvent(lines)
		if err != nil {
			if r.Context().Err() != nil {
				return hungUp, q.left(got)
			}
			how, no := itBroke, broken
			if isLate(err) {
				how, no = tooLate, late
			}
			_, _ = fmt.Fprintf(w, "data: %s\n\n", no.body())
			return how, 0
		}
		data := dataOf(event)
		if string(data) == "[DONE]" {
			_, _ = w.Write(event)
			if used == nil {
				return answered, q.left(got)
			}
			return answered, direct.ChatUnits(used.In, used.Out)
		}
		var piece struct {
			Choices []json.RawMessage `json:"choices"`
			Usage   *usage            `json:"usage"`
			Error   json.RawMessage   `json:"error"`
		}
		if len(data) > 0 {
			if json.Unmarshal(data, &piece) != nil || len(piece.Error) > 0 {
				_, _ = fmt.Fprintf(w, "data: %s\n\n", broken.body())
				return itBroke, 0
			}
			if piece.Usage != nil {
				used = piece.Usage
			}
			if len(piece.Choices) == 0 && !q.usage {
				continue // the count that only we have asked for
			}
			if len(piece.Choices) > 0 {
				got++
			}
			if !begun && hasWords(piece.Choices) {
				begun = true
				a.begun()
			}
		}
		if _, err := w.Write(event); err != nil {
			return hungUp, q.left(got)
		}
	}
}

// hasWords says whether a piece has something of the answer in it, or of what the model thinks before it. Many begin with
// one that only says who speaks.
func hasWords(choices []json.RawMessage) bool {
	return slices.ContainsFunc(choices, func(raw json.RawMessage) bool {
		var c struct {
			Delta struct {
				Content  string            `json:"content"`
				Thoughts string            `json:"reasoning_content"`
				Tools    []json.RawMessage `json:"tool_calls"`
			} `json:"delta"`
		}
		return json.Unmarshal(raw, &c) == nil && (c.Delta.Content != "" || c.Delta.Thoughts != "" || len(c.Delta.Tools) > 0)
	})
}

// longestEvent is far more than one piece of an answer has.
const longestEvent = 1 << 20

// readEvent reads up to the empty line that ends an event, which is a part of it.
func readEvent(r *bufio.Reader) ([]byte, error) {
	var event []byte
	for {
		part, err := r.ReadSlice('\n')
		event = append(event, part...)
		if errors.Is(err, bufio.ErrBufferFull) && len(event) <= longestEvent {
			continue
		}
		if err != nil {
			return nil, err
		}
		if len(event) > longestEvent {
			return nil, errors.New("an event without an end")
		}
		if n := len(bytes.TrimRight(event, "\r\n")); n == 0 || bytes.HasSuffix(event, []byte("\n\n")) || bytes.HasSuffix(event, []byte("\r\n\r\n")) {
			return event, nil
		}
	}
}

// dataOf is what an event says, nil for a comment that only keeps the connection.
func dataOf(event []byte) []byte {
	var data []byte
	for line := range bytes.Lines(event) {
		if rest, ok := bytes.CutPrefix(line, []byte("data:")); ok {
			data = append(data, bytes.TrimSpace(rest)...)
		}
	}
	return data
}
