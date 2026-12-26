package chain

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"
)

// The transaction of docs/SOLANA-ADDRESSES.md on the test network, and what its public node said
// about it on 25 December 2026, without the parts that nobody reads here.
const (
	signature = "4kCKLJME5gz1QDo7uR5YB447GZPmBQQY59GP8BS6Uv1J6UyFNZGnYMJwf1SwMoEJoxGi3bcaiHpfr6QS6hLCdX1T"
	mint      = "BaQvWwb1wUGvWJXPEUbLEwPeeYMd4sKvp2S7obzTWorR"
	from      = "8EaS5sf4dT7SzEFNYKC1PD5C3PcKhPnEnHCYjSZ1hcpb"
	to        = "5iaigRahctvgthUhUG5gaJTjfQXn9NQW7juAzWDQbE3Y"
	theAnswer = `{"jsonrpc":"2.0","result":{"blockTime":1780475057,"meta":{"err":null,"fee":5000,
		"postTokenBalances":[
			{"accountIndex":1,"mint":"` + mint + `","owner":"` + from + `","programId":"TokenzQdBNbLqP5VEhdkAS6EPFLC1PHnBqCXEpPxuEb","uiTokenAmount":{"amount":"999750000000000","decimals":9,"uiAmount":999750.0,"uiAmountString":"999750"}},
			{"accountIndex":2,"mint":"` + mint + `","owner":"` + to + `","programId":"TokenzQdBNbLqP5VEhdkAS6EPFLC1PHnBqCXEpPxuEb","uiTokenAmount":{"amount":"250000000000","decimals":9,"uiAmount":250.0,"uiAmountString":"250"}}],
		"preTokenBalances":[
			{"accountIndex":1,"mint":"` + mint + `","owner":"` + from + `","programId":"TokenzQdBNbLqP5VEhdkAS6EPFLC1PHnBqCXEpPxuEb","uiTokenAmount":{"amount":"1000000000000000","decimals":9,"uiAmount":1000000.0,"uiAmountString":"1000000"}},
			{"accountIndex":2,"mint":"` + mint + `","owner":"` + to + `","programId":"TokenzQdBNbLqP5VEhdkAS6EPFLC1PHnBqCXEpPxuEb","uiTokenAmount":{"amount":"0","decimals":9,"uiAmount":null,"uiAmountString":"0"}}],
		"status":{"Ok":null}},"slot":466826638,"version":"legacy"},"id":1}`
)

// key stands in the address of the node, as with those that one pays for.
const key = "an-api-key"

func node(t *testing.T, answer http.HandlerFunc) *Chain {
	t.Helper()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// A server hears that its caller has gone only once it has read what he sent.
		sent, _ := io.ReadAll(r.Body)
		r.Body = io.NopCloser(bytes.NewReader(sent))
		answer(w, r)
	}))
	t.Cleanup(s.Close)
	c, err := New(s.URL+"/?api-key="+key, mint, to)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func says(text string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(text)) }
}

func TestWhatATransactionBrought(t *testing.T) {
	c := node(t, func(w http.ResponseWriter, r *http.Request) {
		var got map[string]any
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
			t.Error(err)
		}
		if want := map[string]any{"jsonrpc": "2.0", "id": 1.0, "method": "getTransaction", "params": []any{
			signature, map[string]any{"encoding": "json", "commitment": "finalized", "maxSupportedTransactionVersion": 0.0},
		}}; !reflect.DeepEqual(got, want) || r.Method != "POST" || r.Header.Get("Content-Type") != "application/json" {
			t.Errorf("%s asks %v, want %v", r.Method, got, want)
		}
		says(theAnswer)(w, r)
	})
	if n, err := c.Brought(t.Context(), signature); n != 250_000_000_000 || err != nil {
		t.Errorf("our wallet: %d, %v", n, err)
	}
	for name, ours := range map[string][2]string{
		"the wallet that paid":   {mint, from},
		"the wallet of somebody": {mint, "GGXjP94WPW6wnWvejqLHqJyXVKYgM6xZrjj9ixB3W1DY"},
		"another token":          {"So11111111111111111111111111111111111111112", to},
	} {
		other := *c
		other.mint, other.wallet = ours[0], ours[1]
		no := No("")
		if n, err := other.Brought(t.Context(), signature); n != 0 || !errors.As(err, &no) || !strings.Contains(err.Error(), "nothing of our own GRID") {
			t.Errorf("%s: %d, %v", name, n, err)
		}
	}
}

// list writes balances as a node does: our wallet has several accounts of our token here.
func list(amounts ...string) string {
	var out []string
	for _, a := range amounts {
		out = append(out, fmt.Sprintf(`{"mint":%q,"owner":%q,"uiTokenAmount":{"amount":%q}}`, mint, to, a))
	}
	return "[" + strings.Join(out, ",") + "]"
}

func TestWhatTheChainSaysAgainstIt(t *testing.T) {
	meta := func(err, pre, post string) string {
		return `{"result":{"meta":{"err":` + err + `,"preTokenBalances":` + pre + `,"postTokenBalances":` + post + `}}}`
	}
	const none = "" // it says nothing for or against it
	for name, c := range map[string]struct {
		answer string
		brings int64
		no     string
	}{
		"into two accounts":             {meta("null", list("1", "2"), list("4", "7")), 8, none},
		"the first money of the wallet": {meta("null", "[]", list("5")), 5, none},
		"from one of ours to the other": {meta("null", list("5", "0"), list("0", "5")), 0, "nothing of our own GRID"},
		"out of our wallet":             {meta("null", list("5"), list("2")), 0, "nothing of our own GRID"},
		"it failed":                     {meta(`{"InstructionError":[0,{"Custom":1}]}`, "[]", list("5")), 0, "failed on the chain"},
		"a letter is missing":           {`{"error":{"code":-32602,"message":"Invalid param: WrongSize"}}`, 0, "a letter is missing or wrong"},
		"another error":                 {`{"error":{"code":-32005,"message":"Node is behind"}}`, 0, none},
		"it says not what happened":     {`{"result":{"meta":null}}`, 0, none},
		"no number":                     {meta("null", "[]", list("five")), 0, none},
		"below zero":                    {meta("null", list("-5"), list("5")), 0, none},
		"more than a balance holds":     {meta("null", "[]", list("9223372036854775807", "1")), 0, none},
		"no JSON":                       {"<html>", 0, none},
		"nothing":                       {"", 0, none},
		"far too long":                  {meta("null", "[]", list("5")) + strings.Repeat(" ", longestAnswer), 0, none},
	} {
		n, err := node(t, says(c.answer)).Brought(t.Context(), signature)
		no := No("")
		switch {
		case c.brings > 0:
			if n != c.brings || err != nil {
				t.Errorf("%s: %d, %v, want %d", name, n, err, c.brings)
			}
		case n != 0 || err == nil || errors.Is(err, ErrUnknown):
			t.Errorf("%s: %d, %v", name, n, err)
		case errors.As(err, &no) != (c.no != none) || !strings.Contains(err.Error(), c.no):
			t.Errorf("%s: %v, want a no: %q", name, err, c.no)
		}
	}
	if _, err := node(t, says(`{"jsonrpc":"2.0","result":null,"id":1}`)).Brought(t.Context(), signature); !errors.Is(err, ErrUnknown) {
		t.Errorf("the chain does not know it: %v", err)
	}
	if _, err := (*Chain)(nil).Brought(t.Context(), signature); !errors.Is(err, ErrNotConnected) {
		t.Errorf("no connection: %v", err)
	}
}

// A node that is away, busy, slow or sends us elsewhere has said nothing. The key in its address
// stands in no error.
func TestANodeThatGivesNoAnswer(t *testing.T) {
	elsewhere := httptest.NewServer(says(theAnswer))
	defer elsewhere.Close()
	away := node(t, says(""))
	away.node = strings.Replace(away.node, "http://127.0.0.1:", "http://127.0.0.1:1", 1) // no such port
	for name, c := range map[string]*Chain{
		"away": away,
		"busy": node(t, func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusTooManyRequests)
			says(theAnswer)(w, r)
		}),
		"slow": node(t, func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() }),
		"endless": node(t, func(w http.ResponseWriter, r *http.Request) {
			for r.Context().Err() == nil {
				_, _ = w.Write([]byte(" "))
				w.(http.Flusher).Flush()
				time.Sleep(time.Millisecond)
			}
		}),
		"elsewhere": node(t, func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, elsewhere.URL, http.StatusTemporaryRedirect)
		}),
	} {
		ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
		n, err := c.Brought(ctx, signature)
		cancel()
		if no := No(""); n != 0 || err == nil || errors.As(err, &no) || errors.Is(err, ErrUnknown) {
			t.Errorf("%s: %d, %v", name, n, err)
		}
		if err != nil && strings.Contains(err.Error(), key) {
			t.Errorf("%s: the key of the node stands in %q", name, err)
		}
		if c.http.Timeout != callTimeout {
			t.Errorf("%s: a call may take %s", name, c.http.Timeout)
		}
	}
}

func TestTheSettingsOfTheChain(t *testing.T) {
	const good = "https://node.example.com/?api-key=" + key
	for name, c := range map[string]struct{ node, mint, wallet, bad string }{
		"all there":         {good, mint, to, ""},
		"neither":           {good, "", "", ""},
		"no wallet":         {good, mint, "", "IOGRID_GRID_WALLET"},
		"no mint":           {good, "", to, "GRID_TOKEN_MINT_ADDRESS"},
		"a wallet of 0x":    {good, mint, "0x5iaigRahctvgthUhUG5gaJTjfQXn9NQW7juAzWDQ", "IOGRID_GRID_WALLET"},
		"a mint with space": {good, mint + " ", to, "GRID_TOKEN_MINT_ADDRESS"},
		"no address":        {"node.example.com/?api-key=" + key, mint, to, "SOLANA_RPC_URL"},
		"not over HTTP":     {"ws://node.example.com/?api-key=" + key, mint, to, "SOLANA_RPC_URL"},
		"not an address":    {"https://node.example.com:x/?api-key=" + key, mint, to, "SOLANA_RPC_URL"},
	} {
		got, err := New(c.node, c.mint, c.wallet)
		if (got != nil) != (c.bad == "" && c.mint != "") || (err == nil) != (c.bad == "") {
			t.Errorf("%s: %v, %v", name, got != nil, err)
		}
		if err != nil && (!strings.Contains(err.Error(), c.bad) || strings.Contains(err.Error(), key)) {
			t.Errorf("%s: %v, want one that names %s and no key", name, err, c.bad)
		}
	}
}
