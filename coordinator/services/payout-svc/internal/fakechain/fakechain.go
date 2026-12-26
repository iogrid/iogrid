// Package fakechain is a Solana node for the tests of payout-svc: JSON-RPC over HTTP in front
// of a chain in memory. The real client talks to it, so a test covers what goes over the wire
// as well as what is decided.
//
// It keeps the rules that decide whether somebody is paid twice: it takes a signature once, a
// transaction is void 150 blocks after the block it names, and only what is in a final block
// stays. And it does what real nodes do: lose a transaction, answer late or not at all, lag,
// forget the past, serve another chain.
package fakechain

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/blocto/solana-go-sdk/common"
	"github.com/blocto/solana-go-sdk/program/system"
	"github.com/blocto/solana-go-sdk/types"
	"github.com/mr-tron/base58"
)

const (
	Fee        = 5000    // of a transaction with one signature
	Rent       = 2074080 // of an account for the token
	KeepAtRest = 890880  // the least that a wallet holds, or nothing

	valid    = 150 // blocks
	final    = 32  // blocks behind the newest
	pageSize = 3   // of getSignaturesForAddress, small on purpose
)

// Verdict is what becomes of a transaction that was sent.
type Verdict struct {
	Lose   bool   // no block ever holds it
	Delay  int    // so many blocks later
	Last   bool   // in the last block that can hold it
	Fail   any    // it lands, and does nothing but cost its fee
	Answer string // the node answers with this error, whatever becomes of it
}

type account struct {
	owner  common.PublicKey
	grid   uint64
	frozen bool
}

type state struct {
	accounts map[string]account  // for the token, by address
	sol      map[string]uint64   // by wallet
	got      map[string][]uint64 // every transfer of GRID to a wallet, also after its account is gone
}

func (s state) clone() state {
	got := maps.Clone(s.got)
	for w := range got {
		got[w] = slices.Clone(got[w])
	}
	return state{maps.Clone(s.accounts), maps.Clone(s.sol), got}
}

type transaction struct {
	signature string
	raw       []byte
	tx        types.Transaction
	fail, err any
	from      uint64 // the height it may land at
}

type block struct {
	slot, height uint64
	hash         string
	made         time.Time
	txs          []*transaction
	gone         bool // this node does not have it
}

// Chain is the node and its chain.
type Chain struct {
	URL     string
	Mint    string
	Key     types.Account // the paying wallet
	KeyFile string

	mu       sync.Mutex
	genesis  string
	mint     []byte
	blocks   []*block
	waiting  []*transaction
	state    state
	first    uint64
	perCall  int
	lag      int
	onSend   func(n int) Verdict
	onCall   func(method string) error
	onAnswer func(method string)
	sent     []string
	calls    map[string]int
	old      map[string]int
}

// New starts a chain on which the paying wallet has SOL and GRID, both in their smallest unit.
func New(t testing.TB, sol, grid uint64) *Chain {
	t.Helper()
	mint := types.NewAccount().PublicKey
	c := &Chain{
		Mint: mint.ToBase58(), Key: types.NewAccount(), KeyFile: filepath.Join(t.TempDir(), "key.json"),
		genesis: types.NewAccount().PublicKey.ToBase58(), perCall: 1, calls: map[string]int{},
		state: state{map[string]account{}, map[string]uint64{}, map[string][]uint64{}},
		mint:  make([]byte, 82),
	}
	c.mint[0] = 1
	copy(c.mint[4:], types.NewAccount().PublicKey.Bytes())
	c.mint[44], c.mint[45] = 9, 1
	c.state.sol[c.Key.PublicKey.ToBase58()] = sol
	c.state.accounts[c.accountOf(c.Key.PublicKey)] = account{owner: c.Key.PublicKey, grid: grid}
	c.advance(final + 8)
	for _, b := range c.blocks {
		b.made = b.made.AddDate(0, -3, 0)
	}

	numbers := make([]int, len(c.Key.PrivateKey))
	for i, b := range c.Key.PrivateKey {
		numbers[i] = int(b)
	}
	key, _ := json.Marshal(numbers)
	if err := os.WriteFile(c.KeyFile, key, 0o600); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(c.serve))
	t.Cleanup(server.Close)
	c.URL = server.URL
	return c
}

func (c *Chain) accountOf(wallet common.PublicKey) string {
	a, _, err := common.FindProgramAddress([][]byte{wallet.Bytes(), common.Token2022ProgramID.Bytes(),
		common.PublicKeyFromString(c.Mint).Bytes()}, common.SPLAssociatedTokenAccountProgramID)
	if err != nil {
		panic(err)
	}
	return a.ToBase58()
}

// --- what a test does to the chain ---

func (c *Chain) do(f func()) {
	c.mu.Lock()
	defer c.mu.Unlock()
	f()
}

// Genesis is the first block of the chain that the node serves.
func (c *Chain) Genesis() (g string) { c.do(func() { g = c.genesis }); return }

// Become makes the node serve another chain.
func (c *Chain) Become(genesis string) { c.do(func() { c.genesis = genesis }) }

// Advance adds blocks.
func (c *Chain) Advance(n int) { c.do(func() { c.advance(n) }) }

// PerCall is how many blocks are made between two calls.
func (c *Chain) PerCall(n int) { c.do(func() { c.perCall = n }) }

// Old lets another node, so many blocks behind, answer one kind of question:
// "<method> <commitment>".
func (c *Chain) Old(what string, n int) { c.do(func() { c.old = map[string]int{what: n} }) }

// Lag makes the statuses of transactions so many blocks old.
func (c *Chain) Lag(n int) { c.do(func() { c.lag = n }) }

// OnSend decides about the n-th transaction that is sent, from 1.
func (c *Chain) OnSend(f func(n int) Verdict) { c.do(func() { c.onSend = f }) }

// OnCall runs before a call is heard; an error is the node's answer.
func (c *Chain) OnCall(f func(method string) error) { c.do(func() { c.onCall = f }) }

// OnAnswer runs after a call was worked on, before its answer leaves.
func (c *Chain) OnAnswer(f func(method string)) { c.do(func() { c.onAnswer = f }) }

// Forget takes every block up to now from the node, as when it starts anew from a snapshot.
func (c *Chain) Forget() {
	c.do(func() {
		c.advance(final + 1)
		c.first = c.blocks[len(c.blocks)-final-1].slot
		for _, b := range c.blocks {
			b.gone = b.gone || b.slot < c.first
		}
	})
}

// Hole takes the last blocks from the node, and does not say so.
func (c *Chain) Hole(n int) {
	c.do(func() {
		for _, b := range c.blocks[len(c.blocks)-n:] {
			b.gone = true
		}
	})
}

// Fork undoes the transactions of the blocks that are not final.
func (c *Chain) Fork(before State) {
	c.do(func() {
		for _, b := range c.blocks[len(c.blocks)-final:] {
			b.txs = nil
		}
		c.state = before.s.clone()
	})
}

// State is what the chain holds at one moment.
type State struct{ s state }

// Now is the state at this moment.
func (c *Chain) Now() (s State) { c.do(func() { s.s = c.state.clone() }); return }

// SOL sets what the paying wallet has.
func (c *Chain) SOL(n uint64) { c.do(func() { c.state.sol[c.Key.PublicKey.ToBase58()] = n }) }

// Has is what the paying wallet has.
func (c *Chain) Has() (sol, grid uint64) {
	c.do(func() {
		sol = c.state.sol[c.Key.PublicKey.ToBase58()]
		grid = c.state.accounts[c.accountOf(c.Key.PublicKey)].grid
	})
	return
}

// Fill sets what GRID the paying wallet has.
func (c *Chain) Fill(grid uint64) { c.change(c.Key.PublicKey, func(a *account) { a.grid = grid }) }

// Open gives a wallet an account for the token.
func (c *Chain) Open(wallet string) {
	c.do(func() {
		w := common.PublicKeyFromString(wallet)
		c.state.accounts[c.accountOf(w)] = account{owner: w}
	})
}

// Close takes the account of a wallet away; its owner gets the rent.
func (c *Chain) Close(wallet string) {
	c.do(func() { delete(c.state.accounts, c.accountOf(common.PublicKeyFromString(wallet))) })
}

// Freeze freezes the account of a wallet for the token, or thaws it.
func (c *Chain) Freeze(wallet string, frozen bool) {
	c.change(common.PublicKeyFromString(wallet), func(a *account) { a.frozen = frozen })
}

// Sell gives the account of a wallet to another one.
func (c *Chain) Sell(wallet, to string) {
	c.change(common.PublicKeyFromString(wallet), func(a *account) { a.owner = common.PublicKeyFromString(to) })
}

func (c *Chain) change(wallet common.PublicKey, f func(*account)) {
	c.do(func() {
		a, ok := c.state.accounts[c.accountOf(wallet)]
		if !ok {
			panic("no such account")
		}
		f(&a)
		c.state.accounts[c.accountOf(wallet)] = a
	})
}

// MayMint gives the paying wallet the right to mint, MayTake a right that an extension holds.
func (c *Chain) MayMint() { c.do(func() { copy(c.mint[4:], c.Key.PublicKey.Bytes()) }) }

func (c *Chain) MayTake() {
	c.do(func() {
		c.mint = append(c.mint, make([]byte, 165-len(c.mint))...)
		c.mint = append(c.mint, 1, 12, 0, 32, 0) // a token; its permanent delegate, 32 bytes
		c.mint = append(c.mint, c.Key.PublicKey.Bytes()...)
	})
}

// Got is every transfer to a wallet, in GRID's smallest unit.
func (c *Chain) Got(wallet string) (got []uint64) {
	c.do(func() { got = slices.Clone(c.state.got[wallet]) })
	return
}

// Sent is the signature of everything that was sent, in order.
func (c *Chain) Sent() (s []string) { c.do(func() { s = slices.Clone(c.sent) }); return }

// Calls counts the calls of a method, or all with "".
func (c *Chain) Calls(method string) (n int) {
	c.do(func() {
		for m, k := range c.calls {
			if method == "" || m == method {
				n += k
			}
		}
	})
	return
}

// Gift is a transfer of SOL from a stranger to the paying wallet.
func (c *Chain) Gift() string {
	stranger := types.NewAccount()
	c.do(func() { c.state.sol[stranger.PublicKey.ToBase58()] = 1e9 })
	return c.land(stranger, nil, system.Transfer(system.TransferParam{
		From: stranger.PublicKey, To: c.Key.PublicKey, Amount: 1e6}))
}

// ByHand is a transfer of SOL out of the paying wallet that no payout knows, or one that
// fails with an error.
func (c *Chain) ByHand(fail any) string {
	return c.land(c.Key, fail, system.Transfer(system.TransferParam{
		From: c.Key.PublicKey, To: types.NewAccount().PublicKey, Amount: 1e6}))
}

// land puts a transaction into the next block.
func (c *Chain) land(by types.Account, fail any, do types.Instruction) string {
	var s string
	c.do(func() {
		tx, err := types.NewTransaction(types.NewTransactionParam{
			Message: types.NewMessage(types.NewMessageParam{FeePayer: by.PublicKey,
				RecentBlockhash: c.blocks[len(c.blocks)-1].hash, Instructions: []types.Instruction{do}}),
			Signers: []types.Account{by},
		})
		if err != nil {
			panic(err)
		}
		raw, _ := tx.Serialize()
		s = base58.Encode(tx.Signatures[0])
		c.waiting = append(c.waiting, &transaction{signature: s, raw: raw, tx: tx, fail: fail})
		c.advance(1)
	})
	return s
}

// --- the chain ---

func (c *Chain) advance(n int) {
	for range n {
		b := &block{slot: 5000, height: 1000, made: time.Now()}
		if n := len(c.blocks); n > 0 {
			b.height, b.slot = c.blocks[n-1].height+1, c.blocks[n-1].slot+1
			if b.slot%7 == 0 {
				b.slot++ // nobody made a block in this one
			}
		}
		hash := sha256.Sum256(fmt.Appendf(nil, "%s %d", c.genesis, b.height))
		b.hash = base58.Encode(hash[:])
		c.blocks = append(c.blocks, b)
		waiting := c.waiting
		c.waiting = nil
		for _, w := range waiting {
			if w.from > b.height {
				c.waiting = append(c.waiting, w)
			} else {
				c.include(b, w)
			}
		}
	}
}

func (c *Chain) include(b *block, w *transaction) {
	if known, _ := c.find(w.signature, len(c.blocks)); known != nil {
		return
	}
	i := slices.IndexFunc(c.blocks, func(b *block) bool { return b.hash == w.tx.Message.RecentBlockHash })
	if i < 0 || c.blocks[i].height+valid < b.height {
		return
	}
	after := c.state.clone()
	payer := w.tx.Message.Accounts[0].ToBase58()
	if after.sol[payer] < Fee {
		return
	}
	after.sol[payer] -= Fee
	c.state = after.clone()
	if w.err = w.fail; w.err == nil {
		if w.err = c.run(after, w.tx.Message); w.err == nil {
			c.state = after
		}
	}
	b.txs = append(b.txs, w)
}

// find looks for a transaction in the first n blocks.
func (c *Chain) find(signature string, n int) (*transaction, *block) {
	for _, b := range c.blocks[:n] {
		for _, t := range b.txs {
			if t.signature == signature {
				return t, b
			}
		}
	}
	return nil, nil
}

// run does what a transaction says, or says why not.
func (c *Chain) run(s state, m types.Message) any {
	for i, in := range m.Instructions {
		no := func(why any) any { return map[string]any{"InstructionError": []any{i, why}} }
		who := func(n int) common.PublicKey { return m.Accounts[in.Accounts[n]] }
		signs := func(n int) bool { return in.Accounts[n] < int(m.Header.NumRequireSignatures) }
		switch m.Accounts[in.ProgramIDIndex] {
		case common.SPLAssociatedTokenAccountProgramID:
			// payer, account, wallet, token, system program, token program
			payer, address := who(0).ToBase58(), who(1).ToBase58()
			if len(in.Accounts) != 6 || !bytes.Equal(in.Data, []byte{1}) || !signs(0) || who(3).ToBase58() != c.Mint ||
				who(4) != common.SystemProgramID || who(5) != common.Token2022ProgramID || address != c.accountOf(who(2)) {
				return no("InvalidArgument")
			}
			if _, there := s.accounts[address]; there {
				continue
			}
			if s.sol[payer] < Rent {
				return no(map[string]any{"Custom": 1})
			}
			s.sol[payer] -= Rent
			s.accounts[address] = account{owner: who(2)}
		case common.Token2022ProgramID:
			// TransferChecked: from, token, to, owner of from
			if len(in.Accounts) != 4 || len(in.Data) != 10 || in.Data[0] != 12 || in.Data[9] != 9 || who(1).ToBase58() != c.Mint {
				return no("InvalidInstructionData")
			}
			from, ok1 := s.accounts[who(0).ToBase58()]
			to, ok2 := s.accounts[who(2).ToBase58()]
			amount := binary.LittleEndian.Uint64(in.Data[1:])
			switch {
			case !ok1 || !ok2:
				return no("InvalidAccountData")
			case !signs(3) || from.owner != who(3):
				return no(map[string]any{"Custom": 4})
			case from.frozen || to.frozen:
				return no(map[string]any{"Custom": 17})
			case from.grid < amount:
				return no(map[string]any{"Custom": 1})
			}
			from.grid -= amount
			to.grid += amount
			s.accounts[who(0).ToBase58()], s.accounts[who(2).ToBase58()] = from, to
			w := to.owner.ToBase58()
			s.got[w] = append(s.got[w], amount)
		case common.SystemProgramID:
			amount := binary.LittleEndian.Uint64(in.Data[4:])
			if !signs(0) || s.sol[who(0).ToBase58()] < amount {
				return no(map[string]any{"Custom": 1})
			}
			s.sol[who(0).ToBase58()] -= amount
			s.sol[who(1).ToBase58()] += amount
		default:
			return no("UnsupportedProgramId")
		}
	}
	if left := s.sol[m.Accounts[0].ToBase58()]; left != 0 && left < KeepAtRest {
		return map[string]any{"InsufficientFundsForRent": map[string]any{"account_index": 0}}
	}
	return nil
}

// --- the node ---

type options struct {
	Commitment     string `json:"commitment"`
	Encoding       string `json:"encoding"`
	Before         string `json:"before"`
	Limit          int    `json:"limit"`
	MinContextSlot uint64 `json:"minContextSlot"`
	Search         bool   `json:"searchTransactionHistory"`
	Skip           bool   `json:"skipPreflight"`
	Replace        bool   `json:"replaceRecentBlockhash"`
	Version        *int   `json:"maxSupportedTransactionVersion"`
}

func (c *Chain) serve(w http.ResponseWriter, r *http.Request) {
	var q struct {
		Method string            `json:"method"`
		Params []json.RawMessage `json:"params"`
	}
	if json.NewDecoder(r.Body).Decode(&q) != nil {
		http.Error(w, "not JSON", http.StatusBadRequest)
		return
	}
	var (
		before func(string) error
		after  func(string)
		send   func(int) Verdict
		n      int
	)
	c.do(func() {
		c.calls[q.Method]++
		before, after, send, n = c.onCall, c.onAnswer, c.onSend, c.calls["sendTransaction"]
	})
	var result any
	var err error
	if before != nil {
		err = before(q.Method)
	}
	if err == nil {
		var verdict Verdict
		if q.Method == "sendTransaction" && send != nil {
			verdict = send(n)
		}
		c.do(func() {
			c.advance(c.perCall)
			result, err = c.answer(q.Method, q.Params, verdict)
		})
		if after != nil {
			after(q.Method)
		}
	}
	answer := map[string]any{"jsonrpc": "2.0", "id": 1}
	if err != nil {
		answer["error"] = map[string]any{"code": -32000, "message": err.Error()}
	} else {
		answer["result"] = result
	}
	_ = json.NewEncoder(w).Encode(answer)
}

func (c *Chain) answer(method string, params []json.RawMessage, verdict Verdict) (any, error) {
	var o options
	var texts []string
	var numbers []uint64
	for _, p := range params {
		var text string
		var number uint64
		switch {
		case json.Unmarshal(p, &text) == nil:
			texts = append(texts, text)
		case json.Unmarshal(p, &number) == nil:
			numbers = append(numbers, number)
		case strings.HasPrefix(string(p), "["):
			if err := json.Unmarshal(p, &texts); err != nil {
				return nil, err
			}
		default:
			if err := json.Unmarshal(p, &o); err != nil {
				return nil, err
			}
		}
	}
	behind := map[string]int{"processed": 0, "confirmed": 1, "": final, "finalized": final}[o.Commitment]
	n := len(c.blocks) - behind - c.old[method+" "+o.Commitment] // the blocks that count
	tip := c.blocks[n-1]
	if o.MinContextSlot > tip.slot {
		return nil, fmt.Errorf("minimum context slot has not been reached")
	}
	with := func(slot uint64, value any) any {
		return map[string]any{"context": map[string]any{"slot": slot}, "value": value}
	}

	switch method {
	case "getGenesisHash":
		return c.genesis, nil
	case "getEpochInfo":
		return map[string]any{"absoluteSlot": tip.slot, "blockHeight": tip.height}, nil
	case "getLatestBlockhash":
		return with(tip.slot, map[string]any{"blockhash": tip.hash, "lastValidBlockHeight": tip.height + valid}), nil
	case "getMinimumBalanceForRentExemption":
		return (128 + numbers[0]) * 6960, nil
	case "getAccountInfo":
		return with(tip.slot, c.info(texts[0])), nil
	case "getFirstAvailableBlock", "minimumLedgerSlot":
		return c.first, nil
	case "getBlocks":
		slots := []uint64{}
		for _, b := range c.blocks[:n] {
			if !b.gone && b.slot >= numbers[0] && b.slot <= numbers[1] {
				slots = append(slots, b.slot)
			}
		}
		return slots, nil
	case "getBlockTime":
		if c.first > 0 && numbers[0] == c.first { // a real node names it as its first, and has already dropped it
			return nil, fmt.Errorf("block %d cleaned up, the first available one is %d", c.first, c.first+1)
		}
		for _, b := range c.blocks[:n] {
			if !b.gone && b.slot == numbers[0] {
				return b.made.Unix(), nil
			}
		}
		return nil, fmt.Errorf("block %d is not available", numbers[0])
	case "getSignaturesForAddress":
		return c.history(texts[0], n, o), nil
	case "getTransaction":
		t, b := c.find(texts[0], n)
		if t == nil || b.gone {
			return nil, nil
		}
		return map[string]any{"slot": b.slot, "blockTime": b.made.Unix(),
			"transaction": []string{base64.StdEncoding.EncodeToString(t.raw), "base64"}}, nil
	case "getSignatureStatuses":
		seen := len(c.blocks) - c.lag
		return with(c.blocks[seen-1].slot, []any{c.status(texts[0], seen, o.Search)}), nil
	case "simulateTransaction":
		tx, _, err := decode(texts[0])
		if err != nil || !o.Replace {
			return nil, fmt.Errorf("not a transaction to try: %w", err)
		}
		return with(tip.slot, map[string]any{"err": c.run(c.state.clone(), tx.Message)}), nil
	case "sendTransaction":
		return c.send(texts[0], o, verdict)
	}
	return nil, fmt.Errorf("the method %s is not here", method)
}

func decode(b64 string) (types.Transaction, []byte, error) {
	raw, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		return types.Transaction{}, nil, err
	}
	tx, err := types.TransactionDeserialize(raw)
	return tx, raw, err
}

func (c *Chain) send(b64 string, o options, v Verdict) (any, error) {
	tx, raw, err := decode(b64)
	if err != nil {
		return nil, err
	}
	message, err := tx.Message.Serialize()
	if err != nil {
		return nil, err
	}
	if !o.Skip || !ed25519.Verify(tx.Message.Accounts[0].Bytes(), message, tx.Signatures[0]) {
		return nil, fmt.Errorf("the signature does not fit")
	}
	s := base58.Encode(tx.Signatures[0])
	c.sent = append(c.sent, s)
	from := c.blocks[len(c.blocks)-1].height + uint64(v.Delay)
	if i := slices.IndexFunc(c.blocks, func(b *block) bool { return b.hash == tx.Message.RecentBlockHash }); v.Last && i >= 0 {
		from = c.blocks[i].height + valid
	}
	if !v.Lose {
		c.waiting = append(c.waiting, &transaction{signature: s, raw: raw, tx: tx, fail: v.Fail, from: from})
	}
	if v.Answer != "" {
		return nil, fmt.Errorf("%s", v.Answer)
	}
	return s, nil
}

func (c *Chain) status(signature string, seen int, search bool) any {
	t, b := c.find(signature, seen)
	if t == nil || b.gone || !search {
		return nil
	}
	level := "processed"
	switch depth := c.blocks[seen-1].height - b.height; {
	case depth >= final:
		level = "finalized"
	case depth >= 1:
		level = "confirmed"
	}
	return map[string]any{"slot": b.slot, "err": t.err, "confirmationStatus": level}
}

func (c *Chain) history(address string, n int, o options) any {
	all := []any{}
	take := o.Before == ""
	for i := n - 1; i >= 0 && len(all) < min(o.Limit, pageSize); i-- {
		b := c.blocks[i]
		if b.gone {
			continue
		}
		for _, t := range slices.Backward(b.txs) {
			named := slices.ContainsFunc(t.tx.Message.Accounts, func(a common.PublicKey) bool { return a.ToBase58() == address })
			if take && named && len(all) < pageSize {
				all = append(all, map[string]any{"signature": t.signature, "slot": b.slot, "blockTime": b.made.Unix(), "err": t.err})
			}
			take = take || t.signature == o.Before
		}
	}
	return all
}

func (c *Chain) info(address string) any {
	show := func(lamports uint64, owner common.PublicKey, data []byte) any {
		return map[string]any{"lamports": lamports, "owner": owner.ToBase58(), "executable": false, "rentEpoch": 0,
			"data": []string{base64.StdEncoding.EncodeToString(data), "base64"}}
	}
	if address == c.Mint {
		return show(1461600, common.Token2022ProgramID, c.mint)
	}
	if a, ok := c.state.accounts[address]; ok {
		data := make([]byte, 170)
		copy(data, common.PublicKeyFromString(c.Mint).Bytes())
		copy(data[32:], a.owner.Bytes())
		binary.LittleEndian.PutUint64(data[64:], a.grid)
		data[108], data[165], data[166] = 1, 2, 7
		if a.frozen {
			data[108] = 2
		}
		return show(Rent, common.Token2022ProgramID, data)
	}
	if sol := c.state.sol[address]; sol > 0 {
		return show(sol, common.SystemProgramID, nil)
	}
	return nil
}
