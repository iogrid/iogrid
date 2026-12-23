// Package fakechain is a Solana node for tests: a JSON-RPC server over an
// in-memory chain that the test controls. The real solana.Service talks to it,
// so a test covers the requests on the wire as well as the decisions.
//
// It keeps the rules that decide whether a payout can happen twice: one
// signature is executed at most once, a transaction can land only within 150
// blocks of its blockhash, blocks become final 32 blocks later, and slots run
// ahead of block heights. Time does not pass by itself. Every look at a
// signature moves the chain on by BlocksPerLook blocks.
package fakechain

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"testing"

	"github.com/blocto/solana-go-sdk/common"
	"github.com/blocto/solana-go-sdk/types"
	"github.com/mr-tron/base58"

	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/config"
)

const (
	// ValidBlocks is how long after its blockhash a transaction can land.
	ValidBlocks = 150
	// FinalityBlocks is how many blocks must follow a block to make it final.
	FinalityBlocks = 32
	// recentBlocks is how far a node looks without searchTransactionHistory.
	recentBlocks = 150
)

// Verdict is what happens to one sendTransaction. The zero value takes the
// transaction and puts it in the next block.
type Verdict struct {
	Lose   bool   // the node takes it, but it never lands
	Delay  int    // it lands this many blocks after the next one
	Fail   bool   // it lands, but the transfer fails on chain
	Answer int    // the node takes it, but the caller gets this HTTP status
	Refuse string // the node does not take it and answers with this error
}

// Chain is one fake chain and the node in front of it.
type Chain struct {
	URL string
	// BlocksPerLook is how many blocks each getSignatureStatuses adds.
	BlocksPerLook int

	mu       sync.Mutex
	mint     common.PublicKey
	payer    types.Account
	balance  uint64
	genesis  string
	blocks   []*block
	pending  []*tx
	sends    []string
	calls    map[string]int
	onSend   func(n int) Verdict
	onCall   func(method string)
	archive  uint64    // getFirstAvailableBlock, when it differs from lowest
	lowest   uint64    // slots below are gone
	gap      [2]uint64 // slots in between are gone
	lag      uint64    // slots the node is behind when it looks for a signature
	nextSlot uint64
	closed   map[string]bool // token accounts that do not exist
}

type block struct {
	slot, height uint64
	hash         string
	txs          []*tx
}

type tx struct {
	sig       string
	destATA   string
	amount    uint64
	lastValid uint64
	landAt    uint64
	fail      bool
	err       any
}

// New starts a chain whose treasury holds balance atomic $GRID.
func New(t testing.TB, balance uint64) *Chain {
	t.Helper()
	c := &Chain{
		BlocksPerLook: 10,
		mint:          types.NewAccount().PublicKey,
		payer:         types.NewAccount(),
		balance:       balance,
		calls:         map[string]int{},
		closed:        map[string]bool{},
	}
	c.start()
	srv := httptest.NewServer(http.HandlerFunc(c.serve))
	t.Cleanup(srv.Close)
	c.URL = srv.URL
	return c
}

func (c *Chain) start() {
	c.genesis = types.NewAccount().PublicKey.ToBase58()
	c.blocks, c.pending, c.nextSlot = nil, nil, 5000
	c.archive, c.lowest, c.gap = 1, 1, [2]uint64{}
	for i := 0; i < 2*FinalityBlocks; i++ {
		c.addBlock()
	}
}

// Config returns settings for a solana.Service that pays from the treasury.
func (c *Chain) Config(t testing.TB) *config.Config {
	t.Helper()
	key := make([]int, len(c.payer.PrivateKey))
	for i, b := range c.payer.PrivateKey {
		key[i] = int(b)
	}
	raw, err := json.Marshal(key)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "keypair.json")
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	return &config.Config{SolanaRPCURL: c.URL, SolanaHotWalletPath: path, GRIDTokenMint: c.mint.ToBase58()}
}

// NewWallet returns the address of a new wallet.
func NewWallet() string { return types.NewAccount().PublicKey.ToBase58() }

// ── what the test controls ───────────────────────────────────────────

// Advance adds n blocks.
func (c *Chain) Advance(n int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for i := 0; i < n; i++ {
		c.addBlock()
	}
}

// OnSend decides what happens to the n-th sendTransaction, counted from 1.
func (c *Chain) OnSend(f func(n int) Verdict) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.onSend = f
}

// OnCall runs f before the node answers a call.
func (c *Chain) OnCall(f func(method string)) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.onCall = f
}

// Forget deletes every block up to now, as a node with a small ledger does.
// With archived, the node still lists them from an archive, but does not find
// their transactions.
func (c *Chain) Forget(archived bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.lowest = c.tip(0).slot
	if !archived {
		c.archive = c.lowest
	}
}

// ForgetBetween deletes the blocks of two heights and everything in between,
// as a node does that was down for a while.
func (c *Chain) ForgetBetween(from, to uint64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, b := range c.blocks {
		if b.height == from {
			c.gap[0] = b.slot
		}
		if b.height == to {
			c.gap[1] = b.slot
		}
	}
}

// LagStatus makes the node look for signatures with a state that is n slots old.
func (c *Chain) LagStatus(n uint64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.lag = n
}

// NoAccount makes the wallet one that has no $GRID account (yet).
func (c *Chain) NoAccount(wallet string, missing bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.closed[c.tokenAccount(wallet)] = missing
}

// Reset starts a new chain behind the same URL.
func (c *Chain) Reset() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.start()
}

// ── what the test checks ─────────────────────────────────────────────

// Paid returns the amounts that landed on the wallet's token account, in order.
func (c *Chain) Paid(wallet string) []uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	ata := c.tokenAccount(wallet)
	var out []uint64
	for _, b := range c.blocks {
		for _, x := range b.txs {
			if x.err == nil && x.destATA == ata {
				out = append(out, x.amount)
			}
		}
	}
	return out
}

// Sends returns the signature of every sendTransaction the node received.
func (c *Chain) Sends() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.sends...)
}

// Calls returns how often a method was called.
func (c *Chain) Calls(method string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.calls[method]
}

// Height returns the height of the newest block.
func (c *Chain) Height() uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.tip(0).height
}

// ── the chain ────────────────────────────────────────────────────────

func (c *Chain) tip(depth int) *block { return c.blocks[len(c.blocks)-1-depth] }

func (c *Chain) at(commitment string) *block {
	switch commitment {
	case "processed":
		return c.tip(0)
	case "confirmed":
		return c.tip(1)
	default:
		return c.tip(FinalityBlocks)
	}
}

func (c *Chain) addBlock() {
	b := &block{slot: c.nextSlot, height: 1000 + uint64(len(c.blocks))}
	sum := sha256.Sum256([]byte(c.genesis + strconv.FormatUint(b.height, 10)))
	b.hash = base58.Encode(sum[:])
	c.nextSlot++
	if c.nextSlot%7 == 0 { // a skipped slot
		c.nextSlot++
	}
	c.blocks = append(c.blocks, b)

	var waiting []*tx
	for _, x := range c.pending {
		switch {
		case b.height > x.lastValid: // too late, dropped
		case b.height < x.landAt:
			waiting = append(waiting, x)
		default:
			x.err = c.refusal(x)
			if x.fail {
				x.err = map[string]any{"InstructionError": []any{0, map[string]any{"Custom": 1}}}
			}
			b.txs = append(b.txs, x)
		}
	}
	c.pending = waiting
}

// left is the treasury balance as of the block at that depth.
func (c *Chain) left(depth int) uint64 {
	left := c.balance
	for _, b := range c.blocks[:len(c.blocks)-depth] {
		for _, x := range b.txs {
			if x.err == nil {
				left -= x.amount
			}
		}
	}
	return left
}

func (c *Chain) find(sig string) (*block, *tx) {
	for _, b := range c.blocks {
		for _, x := range b.txs {
			if x.sig == sig {
				return b, x
			}
		}
	}
	return nil, nil
}

func (c *Chain) has(b *block, oldest uint64) bool {
	return b.slot >= oldest && (b.slot < c.gap[0] || b.slot > c.gap[1])
}

func (c *Chain) tokenAccount(wallet string) string {
	owner := common.PublicKeyFromString(wallet)
	ata, _, err := common.FindProgramAddress([][]byte{
		owner.Bytes(), common.Token2022ProgramID.Bytes(), c.mint.Bytes(),
	}, common.SPLAssociatedTokenAccountProgramID)
	if err != nil {
		panic(err)
	}
	return ata.ToBase58()
}

// ── the node ─────────────────────────────────────────────────────────

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (c *Chain) serve(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Method string            `json:"method"`
		Params []json.RawMessage `json:"params"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	c.mu.Lock()
	hook := c.onCall
	c.mu.Unlock()
	if hook != nil {
		hook(req.Method)
	}

	c.mu.Lock()
	c.calls[req.Method]++
	result, rerr, status := c.answer(req.Method, req.Params)
	c.mu.Unlock()
	if status != 0 {
		http.Error(w, "no answer", status)
		return
	}
	out := map[string]any{"jsonrpc": "2.0", "id": 1, "result": result}
	if rerr != nil {
		out = map[string]any{"jsonrpc": "2.0", "id": 1, "error": rerr}
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(out)
}

func (c *Chain) answer(method string, params []json.RawMessage) (any, *rpcError, int) {
	var opts struct {
		Commitment string `json:"commitment"`
		History    bool   `json:"searchTransactionHistory"`
	}
	if n := len(params); n > 0 {
		_ = json.Unmarshal(params[n-1], &opts) // the last parameter may be something else
	}
	withContext := func(slot uint64, v any) any {
		return map[string]any{"context": map[string]any{"slot": slot}, "value": v}
	}
	switch method {
	case "getGenesisHash":
		return c.genesis, nil, 0
	case "getFirstAvailableBlock":
		return c.archive, nil, 0
	case "minimumLedgerSlot":
		return c.lowest, nil, 0
	case "getEpochInfo":
		b := c.at(opts.Commitment)
		return map[string]any{"absoluteSlot": b.slot, "blockHeight": b.height}, nil, 0
	case "getLatestBlockhash":
		b := c.at(opts.Commitment)
		return withContext(b.slot, map[string]any{
			"blockhash": b.hash, "lastValidBlockHeight": b.height + ValidBlocks}), nil, 0
	case "getTokenAccountBalance":
		var account string
		_ = json.Unmarshal(params[0], &account)
		if account != c.tokenAccount(c.payer.PublicKey.ToBase58()) {
			return nil, &rpcError{-32602, "Invalid param: could not find account"}, 0
		}
		amount := strconv.FormatUint(c.left(FinalityBlocks), 10)
		return withContext(c.tip(FinalityBlocks).slot, map[string]any{
			"amount": amount, "decimals": 9, "uiAmountString": amount}), nil, 0
	case "getBlocks":
		var from, to uint64
		_ = json.Unmarshal(params[0], &from)
		_ = json.Unmarshal(params[1], &to)
		slots := []uint64{}
		for _, b := range c.blocks {
			if c.has(b, c.archive) && b.slot >= from && b.slot <= to && b.slot <= c.tip(FinalityBlocks).slot {
				slots = append(slots, b.slot)
			}
		}
		return slots, nil, 0
	case "getSignatureStatuses":
		for i := 0; i < c.BlocksPerLook; i++ {
			c.addBlock()
		}
		var sigs []string
		_ = json.Unmarshal(params[0], &sigs)
		seen := c.tip(0).slot - c.lag
		statuses := make([]any, len(sigs))
		for i, sig := range sigs {
			b, x := c.find(sig)
			if b == nil || !c.has(b, c.lowest) || b.slot > seen ||
				(!opts.History && c.tip(0).height-b.height > recentBlocks) {
				continue
			}
			st := map[string]any{"slot": b.slot, "err": x.err, "confirmations": 0, "confirmationStatus": "processed"}
			switch depth := c.tip(0).height - b.height; {
			case depth >= FinalityBlocks:
				st["confirmations"], st["confirmationStatus"] = nil, "finalized"
			case depth >= 1:
				st["confirmations"], st["confirmationStatus"] = depth, "confirmed"
			}
			statuses[i] = st
		}
		return withContext(seen, statuses), nil, 0
	case "simulateTransaction":
		var encoded string
		_ = json.Unmarshal(params[0], &encoded)
		raw, err := base64.StdEncoding.DecodeString(encoded)
		if err != nil {
			return nil, &rpcError{-32602, err.Error()}, 0
		}
		x, _, signed, err := c.decode(raw)
		if err != nil {
			return nil, &rpcError{-32602, err.Error()}, 0
		}
		if signed { // whoever sees a signed transaction can send it
			return nil, &rpcError{-32602, "the test expects an unsigned dry run"}, 0
		}
		return withContext(c.tip(1).slot, map[string]any{"err": c.refusal(x), "logs": []string{}}), nil, 0
	case "sendTransaction":
		var encoded string
		_ = json.Unmarshal(params[0], &encoded)
		return c.send(encoded)
	}
	return nil, &rpcError{-32601, "Method not found: " + method}, 0
}

func (c *Chain) send(encoded string) (any, *rpcError, int) {
	raw, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return nil, &rpcError{-32602, err.Error()}, 0
	}
	x, blockhash, signed, err := c.decode(raw)
	if err != nil || !signed {
		return nil, &rpcError{-32602, fmt.Sprintf("signed=%v %v", signed, err)}, 0
	}
	c.sends = append(c.sends, x.sig)
	var v Verdict
	if c.onSend != nil {
		v = c.onSend(len(c.sends))
	}
	if v.Refuse != "" {
		return nil, &rpcError{-32002, v.Refuse}, 0
	}
	if b, _ := c.find(x.sig); b != nil {
		return nil, &rpcError{-32002, "Transaction simulation failed: This transaction has already been processed"}, 0
	}
	if c.refusal(x) != nil {
		return nil, &rpcError{-32002, "Transaction simulation failed: Error processing Instruction 0"}, 0
	}
	next := c.tip(0).height + 1
	for _, b := range c.blocks {
		if b.hash == blockhash {
			x.lastValid = b.height + ValidBlocks
		}
	}
	if x.lastValid < next {
		return nil, &rpcError{-32002, "Transaction simulation failed: Blockhash not found"}, 0
	}
	x.landAt, x.fail = next+uint64(v.Delay), v.Fail
	known := v.Lose
	for _, p := range c.pending {
		known = known || p.sig == x.sig
	}
	if !known {
		c.pending = append(c.pending, x)
	}
	return x.sig, nil, v.Answer
}

// refusal is the error a transfer would fail with now, or nil.
func (c *Chain) refusal(x *tx) any {
	switch {
	case c.closed[x.destATA]:
		return map[string]any{"InstructionError": []any{0, "InvalidAccountData"}}
	case x.amount > c.left(0):
		return map[string]any{"InstructionError": []any{0, map[string]any{"Custom": 1}}}
	}
	return nil
}

// decode reads the TransferChecked instruction and says whether the treasury
// signed it.
func (c *Chain) decode(raw []byte) (x *tx, blockhash string, signed bool, err error) {
	parsed, err := types.TransactionDeserialize(raw)
	if err != nil {
		return nil, "", false, err
	}
	msg, err := parsed.Message.Serialize()
	if err != nil {
		return nil, "", false, err
	}
	signed = ed25519.Verify(c.payer.PublicKey.Bytes(), msg, parsed.Signatures[0])
	ins := parsed.Message.Instructions[0]
	key := func(i int) string { return parsed.Message.Accounts[ins.Accounts[i]].ToBase58() }
	if parsed.Message.Accounts[ins.ProgramIDIndex] != common.Token2022ProgramID ||
		len(ins.Data) != 10 || ins.Data[0] != 12 ||
		key(0) != c.tokenAccount(c.payer.PublicKey.ToBase58()) || key(1) != c.mint.ToBase58() {
		return nil, "", false, fmt.Errorf("not a $GRID transfer from the treasury")
	}
	return &tx{
		sig:     base58.Encode(parsed.Signatures[0]),
		destATA: key(2),
		amount:  binary.LittleEndian.Uint64(ins.Data[1:9]),
	}, parsed.Message.RecentBlockHash, signed, nil
}
