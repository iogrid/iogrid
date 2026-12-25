package chain_test

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/iogrid/iogrid/coordinator/services/payout-svc/internal/chain"
	"github.com/iogrid/iogrid/coordinator/services/payout-svc/internal/fakechain"
)

func TestTheKeyIsReadFromItsFile(t *testing.T) {
	net := fakechain.New(t, 1, 1)
	key, err := chain.LoadKey(net.KeyFile)
	if err != nil || key.PublicKey != net.Key.PublicKey {
		t.Fatalf("the key is %s, %v; want %s", key.PublicKey, err, net.Key.PublicKey)
	}

	numbers := func(b []byte) string {
		n := make([]int, len(b))
		for i := range b {
			n[i] = int(b[i])
		}
		out, err := json.Marshal(n)
		if err != nil {
			t.Fatal(err)
		}
		return string(out)
	}
	other := fakechain.New(t, 1, 1).Key.PrivateKey
	for name, c := range map[string]struct{ in, want string }{
		"empty":              {"", "64 numbers"},
		"words":              {"three wrong words", "64 numbers"},
		"half a key":         {numbers(net.Key.PrivateKey[:32]), "64 numbers"},
		"a number too large": {"[256" + strings.Repeat(",1", 63) + "]", "64 numbers"},
		"the address of another": {numbers(append(append([]byte{}, net.Key.PrivateKey[:32]...), other[32:]...)),
			"does not hold a key"},
	} {
		file := filepath.Join(t.TempDir(), "key")
		if err := os.WriteFile(file, []byte(c.in), 0o600); err != nil {
			t.Fatal(err)
		}
		_, err := chain.LoadKey(file)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: it says %v, want %q", name, err, c.want)
		} else if c.in != "" && strings.Contains(err.Error(), c.in) {
			t.Errorf("%s: the error tells what the file holds: %v", name, err)
		}
	}
	if _, err := chain.LoadKey(filepath.Join(t.TempDir(), "none")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("without a file it says %v", err)
	}
}

func TestOnlyForTheTestNetwork(t *testing.T) {
	net := fakechain.New(t, 1, 1)
	for name, c := range map[string]struct{ genesis, mint, want string }{
		"the main network": {chain.MainNetwork, net.Mint, "payouts are for the test network only"},
		"no network":       {"", net.Mint, "payouts are for the test network only"},
		"no token":         {net.Genesis(), "", "the address of the token is not an address"},
		"half a token":     {net.Genesis(), net.Mint[:20], "the address of the token is not an address"},
	} {
		if _, err := chain.New(net.URL, c.genesis, c.mint, net.Key); err == nil || err.Error() != c.want {
			t.Errorf("%s: it says %v, want %q", name, err, c.want)
		}
	}
	client, err := chain.New(net.URL, net.Genesis(), net.Mint, net.Key)
	if err != nil {
		t.Fatal(err)
	}
	if err := client.Check(t.Context()); err != nil {
		t.Errorf("the right network: %v", err)
	}
	net.Become(chain.MainNetwork)
	if err := client.Check(t.Context()); !errors.Is(err, chain.ErrOtherChain) {
		t.Errorf("after the node changed its chain it says %v", err)
	}
}

// A node that gives out another transaction than the one that was asked for has not answered.
func TestTheAnswerIsTheTransactionThatWasAskedFor(t *testing.T) {
	net := fakechain.New(t, 1_000_000_000, 1)
	net.Advance(200) // the first blocks of the stand-in are old
	client, err := chain.New(net.URL, net.Genesis(), net.Mint, net.Key)
	if err != nil {
		t.Fatal(err)
	}
	signed, err := client.Sign(t.Context(), chain.Transfer{Wallet: [32]byte{1}, Amount: 1, Opens: true})
	if err != nil {
		t.Fatal(err)
	}
	node := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"result": map[string]any{
			"transaction": []string{base64.StdEncoding.EncodeToString(signed.Raw), "base64"},
		}})
	}))
	defer node.Close()
	if client, err = chain.New(node.URL, net.Genesis(), net.Mint, net.Key); err != nil {
		t.Fatal(err)
	}
	if own, err := client.OwnSignature(t.Context(), signed.Signature); !own || err != nil {
		t.Errorf("the one that was asked for: %v, %v", own, err)
	}
	if _, err := client.OwnSignature(t.Context(), signed.Signature[1:]); !errors.Is(err, chain.ErrUnread) {
		t.Errorf("another one: %v", err)
	}
}

// What does not count as an answer is an error, and no error names the node: its address can
// hold an API key.
func TestABadAnswerIsAnError(t *testing.T) {
	net := fakechain.New(t, 1, 1)
	answers := map[string]http.HandlerFunc{
		"a page":       func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("<html>")) },
		"nothing":      func(http.ResponseWriter, *http.Request) {},
		"no result":    func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1}`)) },
		"null":         func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`{"result":null}`)) },
		"another form": func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`{"result":["x"]}`)) },
		"an error": func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`{"error":{"code":-1,"message":"no"}}`))
		},
		"too many": func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"result":"x"}`))
		},
		"it hangs up":   func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) },
		"another place": func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/secret-word/", http.StatusFound) },
	}
	for name, answer := range answers {
		node := httptest.NewServer(answer)
		defer node.Close()
		client, err := chain.New(node.URL+"/secret-word", net.Genesis(), net.Mint, net.Key)
		if err != nil {
			t.Fatal(err)
		}
		var wallet [32]byte
		for call, f := range map[string]func() error{
			"Check":   func() error { return client.Check(t.Context()) },
			"Final":   func() error { _, err := client.Final(t.Context()); return err },
			"Own":     func() error { _, err := client.Own(t.Context(), 0); return err },
			"Account": func() error { _, err := client.Account(t.Context(), wallet, 0); return err },
			"Sign": func() error {
				_, err := client.Sign(t.Context(), chain.Transfer{Wallet: wallet, Amount: 1})
				return err
			},
			"Send":   func() error { return client.Send(t.Context(), []byte("x")) },
			"Status": func() error { _, _, err := client.Status(t.Context(), "x", 0); return err },
			"Remembers": func() error {
				_, err := client.Remembers(t.Context(), chain.Tip{Slot: 1}, chain.Tip{Slot: 9})
				return err
			},
			"OwnSignature": func() error { _, err := client.OwnSignature(t.Context(), "x"); return err },
		} {
			if err := f(); err == nil {
				t.Errorf("%s: %s takes it for an answer", name, call)
			} else if strings.Contains(err.Error(), "secret-word") || strings.Contains(err.Error(), "127.0.0.1") {
				t.Errorf("%s: %s names the node: %v", name, call, err)
			}
		}
	}

	node := httptest.NewServer(http.NotFoundHandler())
	client, err := chain.New(node.URL+"/secret-word", net.Genesis(), net.Mint, net.Key)
	if err != nil {
		t.Fatal(err)
	}
	node.Close()
	if err := client.Check(t.Context()); err == nil || strings.Contains(err.Error(), "secret-word") {
		t.Errorf("a node that is off: %v", err)
	}
	if client, err = chain.New("https://secret-word .example", net.Genesis(), net.Mint, net.Key); err != nil {
		t.Fatal(err)
	}
	if err := client.Check(t.Context()); err == nil || strings.Contains(err.Error(), "secret-word") {
		t.Errorf("an address that is none: %v", err)
	}
}
