// Package chain is what payout-svc does on Solana: it reads, and it signs one kind of
// transaction, a transfer of GRID out of its own wallet (docs/adr/0009-providers-earn.md,
// sections 7 and 8). It remembers nothing; that is the work of package payer. It repeats a
// question only when the node was too busy to hear it. What does not count as an answer is an
// error, never a guess.
package chain

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"time"

	"github.com/blocto/solana-go-sdk/common"
	"github.com/blocto/solana-go-sdk/program/token"
	"github.com/blocto/solana-go-sdk/types"
	"github.com/mr-tron/base58"
)

const (
	// MainNetwork is the first block of the network where the token would be money. Nothing is
	// signed for it, whatever the settings say (ADR 0009, "Before real money").
	MainNetwork = "5eykt4UsFv8P8NJdTREpY1vzqKqZKvdpKuc147dw2N9d"

	// Fee is what a transaction with one signature costs, in lamports (0.000000001 SOL).
	Fee = 5000

	decimals = 9 // of GRID

	mintSize    = 82  // a token, without its extensions
	accountSize = 165 // an account for a token, without its extensions
	// openedSize is an account as the associated token account program opens it.
	openedSize = 170

	finalized = "finalized"
	confirmed = "confirmed"

	slotsPerCall = 500_000 // the most that getBlocks answers for

	// edge is how far from its oldest block a node counts as having every block, about seven
	// minutes. A real one drops its oldest blocks all the time, and names one as its first that
	// it then refuses to speak about: "Block 7 cleaned up, does not exist on node".
	edge = 1000

	// again is how often a question is repeated that the node was too busy to hear (429), and
	// longest is the longest wait before that, whatever the node asks for. A round has a dozen
	// questions, and a public node counts everybody behind our address together: without this
	// one refusal in ten lets nearly every round fail. All the waits for one question together
	// stay under the minute for which a signed transaction is good.
	again   = 3
	longest = 15 * time.Second

	// Behind is how old the newest final block of a node may be.
	Behind = 10 * time.Minute
)

// ErrOtherChain says that the node serves another chain than the settings name.
var ErrOtherChain = errors.New("the node serves another chain")

// Client is the paying wallet on the chain behind one node.
type Client struct {
	node    string
	genesis string
	http    *http.Client
	key     types.Account
	mint    common.PublicKey
	account common.PublicKey // of the paying wallet, for the token
}

// New returns the client for a node, the first block of the chain it must serve, a token and
// the key that pays.
func New(node, genesis, mint string, key types.Account) (*Client, error) {
	raw, err := base58.Decode(mint)
	if err != nil || len(raw) != 32 {
		return nil, errors.New("the address of the token is not an address")
	}
	if genesis == "" || genesis == MainNetwork {
		return nil, errors.New("payouts are for the test network only")
	}
	c := &Client{
		node: node, genesis: genesis, key: key,
		http: &http.Client{Timeout: 20 * time.Second},
		mint: common.PublicKeyFromBytes(raw),
	}
	c.account, err = c.accountOf(key.PublicKey)
	return c, err
}

// LoadKey reads a key file as the Solana tools write it: 64 numbers.
func LoadKey(path string) (types.Account, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return types.Account{}, err
	}
	var key []byte
	if json.Unmarshal(b, &key) != nil || len(key) != 64 {
		return types.Account{}, fmt.Errorf("%s does not hold the 64 numbers of a key", path)
	}
	// The second half is the address. One that belongs to another key would sign away the first half.
	if !bytes.Equal(ed25519.NewKeyFromSeed(key[:32]), key) {
		return types.Account{}, fmt.Errorf("%s does not hold a key", path)
	}
	return types.AccountFromBytes(key)
}

// Wallet is the address that pays.
func (c *Client) Wallet() string { return c.key.PublicKey.ToBase58() }

// Genesis is the chain that a signature is for.
func (c *Client) Genesis() string { return c.genesis }

// call asks the node. No answer, also "null", is an error. The address of the node can hold
// an API key, so no error names it.
func call[T any](ctx context.Context, c *Client, method string, params ...any) (T, error) {
	var out T
	raw, err := c.ask(ctx, method, params)
	if err == nil {
		err = json.Unmarshal(raw, &out)
	}
	if err != nil {
		return out, fmt.Errorf("solana: %s: %w", method, err)
	}
	return out, nil
}

func (c *Client) ask(ctx context.Context, method string, params []any) (json.RawMessage, error) {
	if params == nil {
		params = []any{}
	}
	body, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": method, "params": params})
	if err != nil {
		return nil, err
	}
	for n := 0; ; n++ {
		answer, wait, err := c.once(ctx, body)
		if !errors.Is(err, errBusy) || n == again {
			return answer, err
		}
		// Also a transfer is sent again: it has not been heard, and the chain takes a signature once.
		if wait < 0 {
			wait = time.Second << n
		}
		timer := time.NewTimer(min(wait, longest))
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, ctx.Err()
		case <-timer.C:
		}
	}
}

// errBusy is a node that has not heard the question.
var errBusy = errors.New("the node answers with status 429: too many questions from our address")

// once asks one time. A busy node says how long to wait; below zero it does not say.
func (c *Client) once(ctx context.Context, body []byte) (result json.RawMessage, wait time.Duration, err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.node, bytes.NewReader(body))
	if err != nil {
		return nil, 0, errors.New("SOLANA_RPC_URL is not an address")
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		var withAddress *url.Error
		if errors.As(err, &withAddress) {
			err = withAddress.Err
		}
		return nil, 0, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusTooManyRequests {
		seconds, err := strconv.ParseUint(resp.Header.Get("Retry-After"), 10, 16)
		if err != nil {
			return nil, -1, errBusy
		}
		return nil, time.Duration(seconds) * time.Second, errBusy
	}
	if resp.StatusCode != http.StatusOK {
		return nil, 0, fmt.Errorf("the node answers with status %d", resp.StatusCode)
	}
	var answer struct {
		Result json.RawMessage `json:"result"`
		Error  *struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<20)).Decode(&answer); err != nil {
		return nil, 0, err
	}
	if answer.Error != nil {
		return nil, 0, refusal(fmt.Sprintf("%s (%d)", answer.Error.Message, answer.Error.Code))
	}
	if len(answer.Result) == 0 || string(answer.Result) == "null" {
		return nil, 0, errors.New("no answer")
	}
	return answer.Result, 0, nil
}

// refusal is what the node says instead of an answer.
type refusal string

func (r refusal) Error() string { return string(r) }

// at is an answer with the slot it is from.
type at[T any] struct {
	Context struct {
		Slot uint64 `json:"slot"`
	} `json:"context"`
	Value T `json:"value"`
}

// Check asks which chain the node serves.
func (c *Client) Check(ctx context.Context) error {
	genesis, err := call[string](ctx, c, "getGenesisHash")
	if err != nil {
		return err
	}
	if genesis != c.genesis {
		return fmt.Errorf("%w: it begins with block %s", ErrOtherChain, genesis)
	}
	return nil
}

// Tip is the newest block of a kind.
type Tip struct {
	Slot   uint64    `json:"absoluteSlot"`
	Height uint64    `json:"blockHeight"`
	Made   time.Time `json:"-"` // in whole seconds; Final knows it
}

// Final is the newest block that no fork can undo.
func (c *Client) Final(ctx context.Context) (Tip, error) {
	tip, err := c.tip(ctx, finalized)
	if err != nil {
		return Tip{}, err
	}
	made, err := call[int64](ctx, c, "getBlockTime", tip.Slot)
	if err != nil {
		return Tip{}, err
	}
	// What a node that is far behind does not show may have happened long ago.
	if age := time.Since(time.Unix(made, 0)); age > Behind {
		return Tip{}, fmt.Errorf("solana: the node is behind: its newest final block is from %s", time.Unix(made, 0).UTC().Format(time.RFC3339))
	}
	tip.Made = time.Unix(made, 0)
	return tip, nil
}

func (c *Client) tip(ctx context.Context, commitment string) (Tip, error) {
	t, err := call[Tip](ctx, c, "getEpochInfo", map[string]any{"commitment": commitment})
	if err == nil && (t.Slot == 0 || t.Height == 0) {
		err = errors.New("solana: getEpochInfo: no block")
	}
	return t, err
}

type info struct {
	Lamports uint64   `json:"lamports"`
	Owner    string   `json:"owner"`
	Data     []string `json:"data"`
}

// look reads an account as it is at a slot or later. One that is not there has no owner.
func (c *Client) look(ctx context.Context, address common.PublicKey, since uint64) (owner string, lamports uint64, data []byte, err error) {
	a, err := call[at[*info]](ctx, c, "getAccountInfo", address.ToBase58(),
		map[string]any{"commitment": confirmed, "encoding": "base64", "minContextSlot": since})
	if err != nil || a.Value == nil {
		return "", 0, nil, err
	}
	if len(a.Value.Data) != 2 || a.Value.Owner == "" {
		return "", 0, nil, errors.New("solana: getAccountInfo: an answer without data")
	}
	data, err = base64.StdEncoding.DecodeString(a.Value.Data[0])
	return a.Value.Owner, a.Value.Lamports, data, err
}

// accountOf is the address of a wallet's account for the token.
func (c *Client) accountOf(wallet common.PublicKey) (common.PublicKey, error) {
	address, _, err := common.FindProgramAddress(
		[][]byte{wallet.Bytes(), common.Token2022ProgramID.Bytes(), c.mint.Bytes()},
		common.SPLAssociatedTokenAccountProgramID)
	return address, err
}

// ours says whether an account of the token program is one for our token that a wallet has in
// its own hands. The layout is the one of the SPL token program.
func (c *Client) ours(data []byte, wallet common.PublicKey) bool {
	const working = 1 // 2 is frozen
	return len(data) >= accountSize && bytes.Equal(data[:32], c.mint.Bytes()) &&
		bytes.Equal(data[32:64], wallet.Bytes()) && data[108] == working
}

// Own is the paying wallet.
type Own struct {
	Lamports uint64
	Grid     uint64
	// Trouble says why nothing may be paid at all, or it is empty.
	Trouble string
	size    int
}

// Own reads the paying wallet and the token, as they are at a slot or later. The key must have no right over the token itself:
// what may mint, freeze or take back GRID does not belong into a service that sends every day.
// So its address may stand nowhere in the account of the token, also not in an extension.
func (c *Client) Own(ctx context.Context, since uint64) (Own, error) {
	var own Own
	program := common.Token2022ProgramID.ToBase58()
	owner, _, mint, err := c.look(ctx, c.mint, since)
	if err != nil {
		return own, err
	}
	// Behind the length of an account stands which of the two it is; 1 is a token.
	if owner != program || len(mint) < mintSize || mint[45] != 1 ||
		len(mint) != mintSize && (len(mint) <= accountSize || mint[accountSize] != 1) {
		own.Trouble = "GRID_TOKEN_MINT_ADDRESS is not a token of the Token-2022 program"
		return own, nil
	}
	if mint[44] != decimals {
		own.Trouble = "the token does not have 9 decimals"
		return own, nil
	}
	if bytes.Contains(mint, c.key.PublicKey.Bytes()) {
		own.Trouble = "the key of payout-svc has a right over the token itself, such as to mint it"
		return own, nil
	}

	if _, own.Lamports, _, err = c.look(ctx, c.key.PublicKey, since); err != nil {
		return own, err
	}
	owner, _, account, err := c.look(ctx, c.account, since)
	if err != nil {
		return own, err
	}
	if owner != program || !c.ours(account, c.key.PublicKey) {
		own.Trouble = "the paying wallet has no working account for the token"
		return own, nil
	}
	own.Grid = binary.LittleEndian.Uint64(account[64:72])
	own.size = len(account)
	return own, nil
}

// Rent is what a new account for the token costs, and what the paying wallet must keep.
func (c *Client) Rent(ctx context.Context, own Own) (account, keep uint64, err error) {
	rent := func(size int) (uint64, error) {
		n, err := call[uint64](ctx, c, "getMinimumBalanceForRentExemption", size)
		if err == nil && n == 0 {
			err = errors.New("solana: getMinimumBalanceForRentExemption: 0")
		}
		return n, err
	}
	if account, err = rent(max(openedSize, own.size)); err != nil {
		return 0, 0, err
	}
	keep, err = rent(0)
	return account, keep, err
}

// Account is the account of a wallet for the token.
type Account struct {
	Address string
	There   bool
	// Trouble says to its owner why nothing can be paid into it, or it is empty.
	Trouble string
}

// Account reads the account of a wallet as it is at a slot or later: a node that is behind
// would not know of the one that we have just opened.
func (c *Client) Account(ctx context.Context, wallet [32]byte, since uint64) (Account, error) {
	w := common.PublicKeyFromBytes(wallet[:])
	address, err := c.accountOf(w)
	if err != nil {
		return Account{}, err
	}
	a := Account{Address: address.ToBase58()}
	owner, _, data, err := c.look(ctx, address, since)
	if err != nil {
		return a, err
	}
	a.There = owner == common.Token2022ProgramID.ToBase58()
	if a.There && !c.ours(data, w) {
		a.Trouble = "the GRID account of your wallet is frozen or belongs to somebody else"
	}
	return a, nil
}

// Transfer is a payout to a wallet. It opens the account of that wallet and pays its rent
// where Opens says so; without it, a missing account makes the transfer fail.
type Transfer struct {
	Wallet [32]byte
	Amount uint64
	Opens  bool
}

func (c *Client) message(t Transfer, blockhash string) (types.Message, error) {
	wallet := common.PublicKeyFromBytes(t.Wallet[:])
	account, err := c.accountOf(wallet)
	if err != nil {
		return types.Message{}, err
	}
	payer := c.key.PublicKey
	var do []types.Instruction
	if t.Opens {
		// The library's own one is for the older token program.
		do = append(do, types.Instruction{
			ProgramID: common.SPLAssociatedTokenAccountProgramID,
			Accounts: []types.AccountMeta{
				{PubKey: payer, IsSigner: true, IsWritable: true},
				{PubKey: account, IsWritable: true},
				{PubKey: wallet},
				{PubKey: c.mint},
				{PubKey: common.SystemProgramID},
				{PubKey: common.Token2022ProgramID},
			},
			Data: []byte{1}, // open it, and be content when it is there
		})
	}
	send := token.TransferChecked(token.TransferCheckedParam{
		From: c.account, To: account, Mint: c.mint, Auth: payer, Amount: t.Amount, Decimals: decimals,
	})
	send.ProgramID = common.Token2022ProgramID
	return types.NewMessage(types.NewMessageParam{
		FeePayer: payer, RecentBlockhash: blockhash, Instructions: append(do, send),
	}), nil
}

// Try runs a transfer without sending it, and says why the chain would refuse it.
func (c *Client) Try(ctx context.Context, t Transfer) (refused string, err error) {
	m, err := c.message(t, c.mint.ToBase58()) // the node puts in a block of its own
	if err != nil {
		return "", err
	}
	raw, err := (&types.Transaction{Signatures: []types.Signature{make([]byte, 64)}, Message: m}).Serialize()
	if err != nil {
		return "", err
	}
	res, err := call[at[struct {
		Err any `json:"err"`
	}]](ctx, c, "simulateTransaction", base64.StdEncoding.EncodeToString(raw), map[string]any{
		"encoding": "base64", "commitment": confirmed, "replaceRecentBlockhash": true,
	})
	if err != nil || res.Value.Err == nil {
		return "", err
	}
	if e, ok := res.Value.Err.(map[string]any); ok && e["InstructionError"] != nil {
		return says(res.Value.Err), nil
	}
	return "", fmt.Errorf("solana: simulateTransaction: %s", says(res.Value.Err))
}

// says is an error of the chain in its own words.
func says(err any) string {
	b, _ := json.Marshal(err)
	return string(b[:min(len(b), 200)])
}

// Signed is a transaction that is ready to be sent, as often as needed: the chain takes a
// signature once. A second one, signed anew, could land as well.
type Signed struct {
	Signature string
	Raw       []byte
	First     Tip    // the last final block before it was signed: it is in no block up to there
	Last      uint64 // it is void in every block higher than this
}

// Sign signs a transfer for the chain of the settings and for no other. It sends nothing.
func (c *Client) Sign(ctx context.Context, t Transfer) (Signed, error) {
	var s Signed
	var err error
	if s.First, err = c.Final(ctx); err != nil {
		return s, err
	}
	block, err := call[at[struct {
		Blockhash string `json:"blockhash"`
		Last      uint64 `json:"lastValidBlockHeight"`
	}]](ctx, c, "getLatestBlockhash", map[string]any{"commitment": confirmed})
	if err != nil {
		return s, err
	}
	if s.Last = block.Value.Last; block.Value.Blockhash == "" || s.Last <= s.First.Height {
		return s, errors.New("solana: getLatestBlockhash: the node is behind")
	}
	if err := c.Check(ctx); err != nil {
		return s, err
	}
	m, err := c.message(t, block.Value.Blockhash)
	if err != nil {
		return s, err
	}
	tx, err := types.NewTransaction(types.NewTransactionParam{Message: m, Signers: []types.Account{c.key}})
	if err != nil {
		return s, err
	}
	s.Raw, err = tx.Serialize()
	s.Signature = base58.Encode(tx.Signatures[0])
	return s, err
}

// Send hands a signed transaction to the node. No answer, and also an error, says nothing
// about whether it lands. Try was made before, so the node is not asked to do it again: a
// transaction that lands and fails gives an answer that counts.
func (c *Client) Send(ctx context.Context, raw []byte) error {
	_, err := call[string](ctx, c, "sendTransaction", base64.StdEncoding.EncodeToString(raw),
		map[string]any{"encoding": "base64", "skipPreflight": true})
	return err
}

// State is what the chain says about a transaction.
type State int

const (
	Unknown  State = iota // this node does not know it, now
	Underway              // in a block that is not final
	Landed                // final
	Refused               // final, and it did nothing but cost its fee
)

// Status asks for a transaction. The node must have seen everything up to since; an answer
// from a node that is behind is an error.
func (c *Client) Status(ctx context.Context, signature string, since uint64) (State, string, error) {
	res, err := call[at[[]*struct {
		Err                any    `json:"err"`
		ConfirmationStatus string `json:"confirmationStatus"`
	}]](ctx, c, "getSignatureStatuses", []string{signature}, map[string]any{"searchTransactionHistory": true})
	if err != nil {
		return Unknown, "", err
	}
	if len(res.Value) != 1 {
		return Unknown, "", errors.New("solana: getSignatureStatuses: not one answer")
	}
	switch s := res.Value[0]; {
	case s == nil && res.Context.Slot < since:
		return Unknown, "", errors.New("solana: getSignatureStatuses: the node is behind")
	case s == nil:
		return Unknown, "", nil
	case s.ConfirmationStatus != finalized:
		return Underway, "", nil
	case s.Err != nil:
		return Refused, says(s.Err), nil
	default:
		return Landed, "", nil
	}
}

// oldest is a slot from which on the node has every block, 1 when it has them all.
func (c *Client) oldest(ctx context.Context) (uint64, error) {
	block, err := call[uint64](ctx, c, "getFirstAvailableBlock")
	if err != nil {
		return 0, err
	}
	slot, err := call[uint64](ctx, c, "minimumLedgerSlot")
	if err != nil {
		return 0, err
	}
	if first := max(block, slot); first > 1 {
		return first + edge, nil
	}
	return 1, nil
}

// Remembers says whether the node has every block from one final block to another: only then
// "I do not know this transaction" means that it is not there.
func (c *Client) Remembers(ctx context.Context, from, to Tip) (bool, error) {
	oldest, err := c.oldest(ctx)
	if err != nil || oldest > from.Slot || to.Height < from.Height {
		return false, err
	}
	var blocks uint64
	for slot := from.Slot; slot <= to.Slot; slot += slotsPerCall {
		b, err := call[[]uint64](ctx, c, "getBlocks", slot, min(to.Slot, slot+slotsPerCall-1),
			map[string]any{"commitment": finalized})
		if err != nil {
			return false, err
		}
		blocks += uint64(len(b))
	}
	return blocks == to.Height-from.Height+1, nil
}

// RemembersSince says whether the node has every block since a time.
func (c *Client) RemembersSince(ctx context.Context, since time.Time) (bool, error) {
	oldest, err := c.oldest(ctx)
	if err != nil || oldest <= 1 {
		return err == nil, err
	}
	// Not every slot has a block.
	blocks, err := call[[]uint64](ctx, c, "getBlocks", oldest, oldest+edge, map[string]any{"commitment": finalized})
	if err != nil || len(blocks) == 0 {
		return false, err
	}
	made, err := call[int64](ctx, c, "getBlockTime", blocks[0])
	return err == nil && !time.Unix(made, 0).After(since), err
}

// Entry is a final transaction that names the paying wallet.
type Entry struct {
	Signature string `json:"signature"`
	Slot      uint64 `json:"slot"`
	Made      int64  `json:"blockTime"` // 0 when the node does not know it
	Err       any    `json:"err"`       // nil when it did what it was for
}

// History is every final transaction that names the paying wallet, up to a final block at
// least, and back to a time. What our key ever signed is there: it pays the fee.
func (c *Client) History(ctx context.Context, to Tip, since time.Time) ([]Entry, error) {
	var all []Entry
	ask := map[string]any{"commitment": finalized, "limit": 1000, "minContextSlot": to.Slot}
	for {
		page, err := call[[]Entry](ctx, c, "getSignaturesForAddress", c.Wallet(), ask)
		if err != nil {
			return nil, err
		}
		if len(page) == 0 {
			return all, nil
		}
		for _, e := range page {
			if e.Made != 0 && e.Made < since.Unix() {
				return all, nil
			}
			all = append(all, e)
		}
		ask["before"] = page[len(page)-1].Signature
	}
}

// ErrUnread is a transaction that the node has and does not give out, or that cannot be read:
// to ask again may never help.
var ErrUnread = errors.New("solana: a transaction cannot be read")

// OwnSignature says whether the paying wallet signed a final transaction.
func (c *Client) OwnSignature(ctx context.Context, signature string) (bool, error) {
	res, err := call[struct {
		Transaction []string `json:"transaction"`
	}](ctx, c, "getTransaction", signature,
		map[string]any{"commitment": finalized, "encoding": "base64", "maxSupportedTransactionVersion": 0})
	var refused refusal
	if errors.As(err, &refused) {
		return false, fmt.Errorf("%w: %s", ErrUnread, refused)
	}
	if err != nil {
		return false, err
	}
	if len(res.Transaction) != 2 {
		return false, fmt.Errorf("%w: the answer does not hold it", ErrUnread)
	}
	raw, err := base64.StdEncoding.DecodeString(res.Transaction[0])
	if err != nil {
		return false, fmt.Errorf("%w: %w", ErrUnread, err)
	}
	tx, err := types.TransactionDeserialize(raw)
	if err != nil {
		return false, fmt.Errorf("%w: %w", ErrUnread, err)
	}
	signers := int(tx.Message.Header.NumRequireSignatures)
	if signers == 0 || len(tx.Message.Accounts) < signers || len(tx.Signatures) == 0 || base58.Encode(tx.Signatures[0]) != signature {
		return false, fmt.Errorf("%w: the answer is not the one that was asked for", ErrUnread)
	}
	for _, a := range tx.Message.Accounts[:signers] {
		if a == c.key.PublicKey {
			return true, nil
		}
	}
	return false, nil
}
