// payout.go — the three steps of one $GRID payout, each safe to interrupt.
//
//	SignPayout    builds and signs the transfer. Nothing is sent.
//	SendPayout    sends exactly those bytes. Sending them again is harmless.
//	PayoutStatus  asks the chain what became of them.
//
// The settlement-worker stores the signed payout between the first two steps,
// so it always knows which transaction to ask about. A different transaction
// for the same money is safe only after PayoutStatus answered PayoutFailed or
// PayoutExpired.

package solana

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"

	"github.com/blocto/solana-go-sdk/common"
	"github.com/blocto/solana-go-sdk/rpc"
	"github.com/blocto/solana-go-sdk/types"
)

// SignedPayout is one signed transfer plus what is needed later to prove its
// outcome.
type SignedPayout struct {
	Signature string
	Tx        []byte // the exact bytes to send
	Recipient string // wallet, not token account
	Amount    uint64 // atomic $GRID

	// LastValidBlockHeight: no block above this height can contain it.
	LastValidBlockHeight uint64
	// GenesisHash names the chain it was signed for. Another chain, or a test
	// validator that was reset, knows nothing about it.
	GenesisHash string
	// AnchorSlot and AnchorBlockHeight are a final block that is older than the
	// signature. If it landed, it landed after this block.
	AnchorSlot        uint64
	AnchorBlockHeight uint64
}

// PayoutOutcome is what the chain says about a SignedPayout.
type PayoutOutcome int

const (
	// PayoutPending: not final yet, or not seen but still able to land.
	PayoutPending PayoutOutcome = iota
	// PayoutLanded: in a finalized block, and it succeeded.
	PayoutLanded
	// PayoutFailed: in a finalized block, but it failed and moved nothing.
	PayoutFailed
	// PayoutExpired: in no block, and no later block can contain it.
	PayoutExpired
)

// PayoutStatus is an outcome plus, for PayoutFailed, the error on chain.
type PayoutStatus struct {
	Outcome PayoutOutcome
	Detail  string
}

// ErrOutcomeUnprovable means that the node does not know the payout, and that
// its answer is no proof that the payout did not land. Asking again does not
// help; somebody has to look at another source.
var ErrOutcomeUnprovable = errors.New("cannot prove that the payout did not land")

// SignPayout builds and signs a transfer of amount atomic $GRID to the wallet.
// It refuses one that would fail now, for example because the wallet has no
// $GRID account: once signed, a payout has to be followed to its end.
func (s *Service) SignPayout(ctx context.Context, wallet string, amount uint64) (*SignedPayout, error) {
	if !s.Enabled() || s.chain == nil {
		return nil, errors.New("solana: payout attempted in stub mode")
	}
	if amount == 0 || amount > math.MaxInt64 {
		return nil, fmt.Errorf("solana: payout amount %d out of range", amount)
	}
	// PublicKeyFromString turns a malformed address into some other key.
	dest := common.PublicKeyFromString(wallet)
	if dest.ToBase58() != wallet {
		return nil, fmt.Errorf("solana: malformed wallet address %q", wallet)
	}
	ins, err := s.transferInstruction(dest, amount)
	if err != nil {
		return nil, err
	}
	genesis, err := rpcResult(s.chain.rpc.RpcClient.GetGenesisHash(ctx))
	if err != nil {
		return nil, fmt.Errorf("solana: getGenesisHash: %w", err)
	}
	if err := s.chain.dryRun(ctx, ins, s.wallet.PublicKey, genesis); err != nil {
		return nil, err
	}
	// Before signing, so that the payout can only land after this block.
	anchor, err := s.chain.finalizedTip(ctx)
	if err != nil {
		return nil, err
	}
	if genesis == "" || anchor.slot == 0 || anchor.height == 0 {
		return nil, errors.New("solana: the node does not name its genesis or its last final block")
	}
	tx, err := s.chain.sign(ctx, []types.Instruction{ins}, []types.Account{*s.wallet}, s.wallet.PublicKey)
	if err != nil {
		return nil, err
	}
	return &SignedPayout{
		Signature:            tx.signature,
		Tx:                   tx.raw,
		Recipient:            wallet,
		Amount:               amount,
		LastValidBlockHeight: tx.lastValidBlockHeight,
		GenesisHash:          genesis,
		AnchorSlot:           anchor.slot,
		AnchorBlockHeight:    anchor.height,
	}, nil
}

// SendPayout sends p. An error does not mean that p will not land: only
// PayoutStatus tells.
func (s *Service) SendPayout(ctx context.Context, p *SignedPayout) error {
	if !s.Enabled() || s.chain == nil {
		return errors.New("solana: payout attempted in stub mode")
	}
	s.logger.Info("solana: submitting $GRID payout",
		slog.String("signature", p.Signature),
		slog.String("dest_wallet", p.Recipient),
		slog.Uint64("amount_lamports", p.Amount))
	return s.chain.submit(ctx, &signedTx{signature: p.Signature, raw: p.Tx, lastValidBlockHeight: p.LastValidBlockHeight})
}

// PayoutStatus asks the chain what became of p. Every outcome except
// PayoutPending rests on finalized blocks and is therefore permanent.
//
// An error means that nothing is known: ErrOutcomeUnprovable when the chain can
// no longer tell, any other error when the question itself failed.
func (s *Service) PayoutStatus(ctx context.Context, p *SignedPayout) (PayoutStatus, error) {
	if !s.Enabled() || s.chain == nil {
		return PayoutStatus{}, errors.New("solana: payout status in stub mode")
	}
	c := s.chain
	st, _, err := c.signatureStatus(ctx, p.Signature)
	if err != nil {
		return PayoutStatus{}, err
	}
	if st != nil {
		return statusOf(st), nil
	}

	// The node does not know it. Is it the right chain, and can p still land?
	genesis, err := rpcResult(c.rpc.RpcClient.GetGenesisHash(ctx))
	if err != nil {
		return PayoutStatus{}, fmt.Errorf("solana: getGenesisHash: %w", err)
	}
	if genesis != p.GenesisHash {
		return PayoutStatus{}, fmt.Errorf("%w: it was signed for the chain with genesis %s, this node is on %s",
			ErrOutcomeUnprovable, p.GenesisHash, genesis)
	}
	// Finalized, not confirmed: the block that could contain p must no longer
	// be replaceable by another one.
	tip, err := c.finalizedTip(ctx)
	if err != nil {
		return PayoutStatus{}, err
	}
	if tip.height <= p.LastValidBlockHeight {
		return PayoutStatus{}, nil
	}

	// Every block that could contain p is final now. It may have landed since
	// the first look, so look again.
	st, seenSlot, err := c.signatureStatus(ctx, p.Signature)
	if err != nil {
		return PayoutStatus{}, err
	}
	if st != nil {
		return statusOf(st), nil
	}

	// "Not found" is proof only from a node that has all those blocks.
	if seenSlot < tip.slot {
		return PayoutStatus{}, fmt.Errorf("solana: the node that answered is at slot %d, behind the final slot %d", seenSlot, tip.slot)
	}
	if err := c.verifyHistory(ctx, p, tip); err != nil {
		return PayoutStatus{}, err
	}
	return PayoutStatus{Outcome: PayoutExpired}, nil
}

// statusOf reads a transaction the chain knows. Before finality even a failure
// is not final: the block can be dropped and the transaction land in another.
func statusOf(st *rpc.SignatureStatus) PayoutStatus {
	if st.ConfirmationStatus == nil || *st.ConfirmationStatus != rpc.CommitmentFinalized {
		return PayoutStatus{}
	}
	if st.Err != nil {
		detail, _ := json.Marshal(st.Err)
		return PayoutStatus{Outcome: PayoutFailed, Detail: string(detail)}
	}
	return PayoutStatus{Outcome: PayoutLanded}
}

// dryRun lets the node execute the instruction without a signature, so nobody
// can send it. anyHash fills the blockhash field; the node puts a valid one in.
func (c *chainClient) dryRun(ctx context.Context, ins types.Instruction, feePayer common.PublicKey, anyHash string) error {
	tx := types.Transaction{
		Signatures: []types.Signature{make([]byte, 64)},
		Message: types.NewMessage(types.NewMessageParam{
			FeePayer: feePayer, RecentBlockhash: anyHash, Instructions: []types.Instruction{ins},
		}),
	}
	raw, err := tx.Serialize()
	if err != nil {
		return fmt.Errorf("solana: serialize dry run: %w", err)
	}
	res, err := rpcResult(c.rpc.RpcClient.SimulateTransactionWithConfig(ctx, base64.StdEncoding.EncodeToString(raw),
		rpc.SimulateTransactionConfig{
			Encoding:               rpc.SimulateTransactionEncodingBase64,
			Commitment:             c.commitment,
			ReplaceRecentBlockhash: true,
		}))
	if err != nil {
		return fmt.Errorf("solana: simulateTransaction: %w", err)
	}
	if res.Value.Err != nil {
		detail, _ := json.Marshal(res.Value.Err)
		return fmt.Errorf("solana: the payout would fail on chain: %s", detail)
	}
	return nil
}

// maxBlocksRange is how many slots one getBlocks call may cover, about two
// days.
const maxBlocksRange = 500_000

type blockRef struct{ slot, height uint64 }

// finalizedTip returns the last finalized block. Slot and height come from one
// answer, so they belong to the same block of the same node.
func (c *chainClient) finalizedTip(ctx context.Context) (blockRef, error) {
	info, err := rpcResult(c.rpc.RpcClient.GetEpochInfoWithConfig(ctx,
		rpc.GetEpochInfoConfig{Commitment: rpc.CommitmentFinalized}))
	if err != nil {
		return blockRef{}, fmt.Errorf("solana: getEpochInfo: %w", err)
	}
	return blockRef{slot: info.AbsoluteSlot, height: info.BlockHeight}, nil
}

// signatureStatus returns nil when the node does not know the signature, and
// the slot the node was at when it answered.
//
// SearchTransactionHistory matters: without it a node looks only at the last
// 150 or so blocks, and "unknown" says nothing about an older transaction.
func (c *chainClient) signatureStatus(ctx context.Context, signature string) (*rpc.SignatureStatus, uint64, error) {
	res, err := rpcResult(c.rpc.RpcClient.GetSignatureStatusesWithConfig(ctx, []string{signature},
		rpc.GetSignatureStatusesConfig{SearchTransactionHistory: true}))
	if err != nil {
		return nil, 0, fmt.Errorf("solana: getSignatureStatuses: %w", err)
	}
	if len(res.Value) != 1 {
		return nil, 0, fmt.Errorf("solana: getSignatureStatuses: %d answers for one signature", len(res.Value))
	}
	return res.Value[0], res.Context.Slot, nil
}

// verifyHistory returns ErrOutcomeUnprovable unless the node still has every
// block from p's anchor up to tip. Nodes delete old blocks, and one that was
// down has a gap; both answer "not found" for a transfer that landed there.
//
// It does not cover an endpoint that spreads one client's calls over several
// nodes with different gaps.
func (c *chainClient) verifyHistory(ctx context.Context, p *SignedPayout, tip blockRef) error {
	// Two questions, because a node backed by an archive names the archive's
	// first block, while a failed archive lookup is reported as "not found".
	first, err := rpcResult(c.rpc.RpcClient.GetFirstAvailableBlock(ctx))
	if err != nil {
		return fmt.Errorf("solana: getFirstAvailableBlock: %w", err)
	}
	lowest, err := rpcResult(c.rpc.RpcClient.MinimumLedgerSlot(ctx))
	if err != nil {
		return fmt.Errorf("solana: minimumLedgerSlot: %w", err)
	}
	if oldest := max(first, lowest); oldest > p.AnchorSlot {
		return fmt.Errorf("%w: the node's history starts at slot %d, after slot %d where the payout was signed",
			ErrOutcomeUnprovable, oldest, p.AnchorSlot)
	}
	if tip.slot-p.AnchorSlot > maxBlocksRange {
		return fmt.Errorf("%w: it was signed %d slots ago, more than a node lists in one answer",
			ErrOutcomeUnprovable, tip.slot-p.AnchorSlot)
	}
	// Heights count blocks without gaps, slots do not.
	blocks, err := rpcResult(c.rpc.RpcClient.GetBlocksWithConfig(ctx, p.AnchorSlot, tip.slot,
		rpc.GetBlocksConfig{Commitment: rpc.CommitmentFinalized}))
	if err != nil {
		return fmt.Errorf("solana: getBlocks: %w", err)
	}
	if want := tip.height - p.AnchorBlockHeight + 1; uint64(len(blocks)) != want {
		return fmt.Errorf("%w: the node has %d of the %d blocks since the payout was signed",
			ErrOutcomeUnprovable, len(blocks), want)
	}
	return nil
}
