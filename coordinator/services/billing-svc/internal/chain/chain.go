// Package chain asks the Solana chain what a transaction has brought to our wallet.
package chain

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"time"

	"github.com/iogrid/iogrid/coordinator/shared/settings"
)

// No is what the chain says against a transaction, as a person reads it.
type No string

func (n No) Error() string { return string(n) }

// The two ways to know no more than before. Any other error is a node that gave no good answer.
var (
	ErrNotConnected = errors.New("this installation has no connection to the chain")
	ErrUnknown      = errors.New("the chain does not know this transaction: a letter may be wrong, or it is younger than a minute, or very old")
)

const (
	callTimeout   = 5 * time.Second // the operator's page waits 10
	longestAnswer = 1 << 20         // a transaction has at most 1,232 bytes, with its logs some 10,000
)

// Chain is one node of the chain, and what is ours there. Nil is no connection.
type Chain struct {
	node, mint, wallet string
	http               *http.Client
}

var addressForm = regexp.MustCompile(`^[1-9A-HJ-NP-Za-km-z]{32,44}$`)

// New returns nil when neither the mint of our token nor our wallet is named.
func New(node, mint, wallet string) (*Chain, error) {
	if mint == "" && wallet == "" {
		return nil, nil
	}
	if !addressForm.MatchString(mint) || !addressForm.MatchString(wallet) {
		return nil, errors.New("GRID_TOKEN_MINT_ADDRESS and IOGRID_GRID_WALLET are needed both, each an address on the chain")
	}
	u, err := url.Parse(node)
	if err != nil || settings.Misread(node) || u.Host == "" || u.Scheme != "https" && u.Scheme != "http" {
		return nil, errors.New("SOLANA_RPC_URL is not a valid address") // it can hold a key, so it is not named
	}
	return &Chain{node: node, mint: mint, wallet: wallet, http: &http.Client{
		Timeout:       callTimeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}, nil
}

type balance struct {
	Mint   string `json:"mint"`
	Owner  string `json:"owner"`
	Amount struct {
		Amount string `json:"amount"`
	} `json:"uiTokenAmount"`
}

// Brought returns how much of our own token a transaction has brought to our wallet, in all of
// its accounts together: always more than 0. It counts what no node will take back.
func (c *Chain) Brought(ctx context.Context, signature string) (int64, error) {
	if c == nil {
		return 0, ErrNotConnected
	}
	var out struct {
		Result *struct {
			Meta *struct {
				Err  json.RawMessage `json:"err"`
				Pre  []balance       `json:"preTokenBalances"`
				Post []balance       `json:"postTokenBalances"`
			} `json:"meta"`
		} `json:"result"`
		Error *struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := c.ask(ctx, signature, &out); err != nil {
		return 0, err
	}
	switch {
	case out.Error != nil && out.Error.Code == -32602:
		return 0, No("this is not the signature of a transaction: a letter is missing or wrong")
	case out.Error != nil:
		return 0, fmt.Errorf("chain: the node says %d %q", out.Error.Code, out.Error.Message)
	case out.Result == nil:
		return 0, ErrUnknown
	case out.Result.Meta == nil:
		return 0, errors.New("chain: the node does not say what the transaction did")
	case len(out.Result.Meta.Err) > 0 && string(out.Result.Meta.Err) != "null":
		return 0, No("this transaction has failed on the chain: it brought nothing")
	}
	before, err := c.ours(out.Result.Meta.Pre)
	if err != nil {
		return 0, err
	}
	after, err := c.ours(out.Result.Meta.Post)
	if err != nil {
		return 0, err
	}
	if after <= before {
		return 0, No("on the chain this transaction brought nothing of our own GRID to our wallet")
	}
	return after - before, nil
}

func (c *Chain) ours(list []balance) (sum int64, err error) {
	for _, b := range list {
		if b.Mint != c.mint || b.Owner != c.wallet {
			continue
		}
		n, err := strconv.ParseInt(b.Amount.Amount, 10, 64)
		if err != nil || sum+n < sum { // below zero, or more than a balance can be
			return 0, fmt.Errorf("chain: the node names %q as a balance", b.Amount.Amount)
		}
		sum += n
	}
	return sum, nil
}

func (c *Chain) ask(ctx context.Context, signature string, into any) error {
	body, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "getTransaction", "params": []any{
		signature, map[string]any{"encoding": "json", "commitment": "finalized", "maxSupportedTransactionVersion": 0},
	}})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.node, bytes.NewReader(body))
	if err != nil {
		return errors.New("chain: SOLANA_RPC_URL is not a valid address")
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		if with := (*url.Error)(nil); errors.As(err, &with) {
			err = with.Err // without the address, which can hold a key
		}
		return fmt.Errorf("chain: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("chain: the node answered %d", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, longestAnswer+1))
	if err != nil {
		return fmt.Errorf("chain: %w", err)
	}
	if len(raw) > longestAnswer {
		return errors.New("chain: the answer of the node is too long")
	}
	if err := json.Unmarshal(raw, into); err != nil {
		return errors.New("chain: the node did not answer in JSON")
	}
	return nil
}
