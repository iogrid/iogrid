// chain.go — thin wrapper around the blocto Solana RPC client.
//
// Centralises:
//   - blockhash + transaction submission
//   - submit-with-retry on ephemeral errors, always of the same signed bytes
//   - polling-based confirmation against `confirmed`/`finalized` commitment
//   - well-known program-id constants (Token-2022, SPL associated token)
//
// Higher-level callers (transfer.go, swap.go, burn.go) build instructions and
// hand them to `chainClient.SubmitAndConfirm`. The split keeps the Service
// type lean — it owns wallet + cfg + store, the chainClient owns the RPC.

package solana

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/blocto/solana-go-sdk/client"
	"github.com/blocto/solana-go-sdk/common"
	"github.com/blocto/solana-go-sdk/rpc"
	"github.com/blocto/solana-go-sdk/types"
	"github.com/mr-tron/base58"

	"github.com/iogrid/iogrid/coordinator/shared/settings"
)

// Token-2022 program id — the post-TGE $GRID mint will live under this
// program (transfer hooks / metadata extensions / etc per TOKENOMICS §"Token
// primitives"). When the env-var-supplied mint addr is owned by the legacy
// Token program the chainClient falls back automatically.
var (
	Token2022ProgramID = common.Token2022ProgramID
	LegacyTokenProgID  = common.TokenProgramID
)

// chainClient is a thin wrapper over the blocto SDK Client. Exposed for the
// rest of this package only — not for callers outside billing-svc.
type chainClient struct {
	rpc    *client.Client
	logger *slog.Logger

	// Tunables — exposed for tests.
	maxSubmitAttempts int
	sendTimeout       time.Duration // one sendTransaction call
	confirmTimeout    time.Duration
	confirmPoll       time.Duration
	commitment        rpc.Commitment
}

// newChainClient constructs a chainClient pointed at `rpcURL`. A nil logger
// becomes slog.Default. Defaults: 3 submit attempts of 8s, 90s confirm timeout,
// 1s poll, `confirmed` commitment (matches Squads / Helius best-practice for
// off-chain bookkeeping).
func newChainClient(rpcURL string, logger *slog.Logger) *chainClient {
	if logger == nil {
		logger = slog.Default()
	}
	return &chainClient{
		rpc:               newRPC(rpcURL),
		logger:            logger,
		maxSubmitAttempts: 3,
		sendTimeout:       8 * time.Second,
		confirmTimeout:    90 * time.Second,
		confirmPoll:       1 * time.Second,
		commitment:        rpc.CommitmentConfirmed,
	}
}

// newRPC returns the library's client for the RPC at address. The library puts
// its address into its errors, and ours can have an API key in it. Those errors
// are stored with a payout, sent as alerts and passed on to customers, so the
// library is given only the host, and rpcAddress sends the calls to the address.
func newRPC(address string) *client.Client {
	return client.New(
		rpc.WithEndpoint("http://"+settings.Host(address)),
		rpc.WithHTTPClient(&http.Client{Transport: rpcAddress(address)}),
	)
}

type rpcAddress string

func (a rpcAddress) RoundTrip(r *http.Request) (*http.Response, error) {
	u, err := url.Parse(string(a))
	if err != nil || settings.Host(string(a)) == "" {
		return nil, errors.New("SOLANA_RPC_URL is not a valid address")
	}
	r = r.Clone(r.Context())
	r.URL, r.Host = u, ""
	resp, err := http.DefaultClient.Do(r)
	var withAddress *url.Error
	if errors.As(err, &withAddress) {
		err = withAddress.Err
	}
	return resp, err
}

// LatestBlockhash returns the most recent blockhash at `confirmed` commitment
// and the last block height at which a transaction carrying it can still land.
func (c *chainClient) LatestBlockhash(ctx context.Context) (string, uint64, error) {
	res, err := rpcResult(c.rpc.RpcClient.GetLatestBlockhashWithConfig(ctx,
		rpc.GetLatestBlockhashConfig{Commitment: c.commitment}))
	if err != nil {
		return "", 0, fmt.Errorf("solana: getLatestBlockhash: %w", err)
	}
	if res.Value.Blockhash == "" || res.Value.LatestValidBlockHeight == 0 {
		return "", 0, errors.New("solana: getLatestBlockhash: incomplete answer")
	}
	return res.Value.Blockhash, res.Value.LatestValidBlockHeight, nil
}

// signedTx is a transaction ready to send. The chain executes one signature at
// most once, so sending the same signedTx again can never pay twice. Signing
// again with a newer blockhash gives a DIFFERENT transaction, and then both can
// land.
type signedTx struct {
	signature            string // base58
	raw                  []byte
	lastValidBlockHeight uint64
}

// sign fetches a blockhash and signs a transaction with `signers` (the first
// one pays the fee). It sends nothing.
func (c *chainClient) sign(
	ctx context.Context,
	instructions []types.Instruction,
	signers []types.Account,
	feePayer common.PublicKey,
) (*signedTx, error) {
	if len(signers) == 0 {
		return nil, errors.New("solana: sign: at least one signer required")
	}
	if len(instructions) == 0 {
		return nil, errors.New("solana: sign: no instructions")
	}
	var (
		blockhash string
		lastValid uint64
		err       error
	)
	// Nothing was sent yet, so asking for the blockhash again is harmless.
	for attempt := 1; ; attempt++ {
		blockhash, lastValid, err = c.LatestBlockhash(ctx)
		if err == nil {
			break
		}
		if !isEphemeralRPCErr(err) || attempt >= c.maxSubmitAttempts {
			return nil, err
		}
		c.logger.Warn("solana: blockhash fetch failed, retrying",
			slog.Int("attempt", attempt),
			slog.String("error", err.Error()))
		if !sleepCtx(ctx, backoff(attempt)) {
			return nil, ctx.Err()
		}
	}
	tx, err := types.NewTransaction(types.NewTransactionParam{
		Message: types.NewMessage(types.NewMessageParam{
			FeePayer:        feePayer,
			RecentBlockhash: blockhash,
			Instructions:    instructions,
		}),
		Signers: signers,
	})
	if err != nil {
		return nil, fmt.Errorf("solana: assemble tx: %w", err)
	}
	raw, err := tx.Serialize()
	if err != nil {
		return nil, fmt.Errorf("solana: serialize tx: %w", err)
	}
	return &signedTx{
		signature:            base58.Encode(tx.Signatures[0]),
		raw:                  raw,
		lastValidBlockHeight: lastValid,
	}, nil
}

// submit sends one signed transaction, and sends the same bytes again on
// ephemeral RPC errors. An error does NOT mean that the transaction will not
// land: a send that timed out may have reached the chain.
func (c *chainClient) submit(ctx context.Context, tx *signedTx) error {
	encoded := base64.StdEncoding.EncodeToString(tx.raw)
	var lastErr error
	for attempt := 1; attempt <= c.maxSubmitAttempts; attempt++ {
		sendCtx, cancel := context.WithTimeout(ctx, c.sendTimeout)
		_, err := rpcResult(c.rpc.RpcClient.SendTransactionWithConfig(sendCtx, encoded,
			rpc.SendTransactionConfig{
				Encoding:            rpc.SendTransactionConfigEncodingBase64,
				SkipPreflight:       false,
				PreflightCommitment: c.commitment,
			}))
		cancel()
		if err == nil || isAlreadyProcessed(err) {
			c.logger.Info("solana: tx submitted",
				slog.String("signature", tx.signature),
				slog.Int("attempt", attempt))
			return nil
		}
		lastErr = fmt.Errorf("sendTransaction: %w", err)
		if !isEphemeralRPCErr(err) {
			return lastErr
		}
		if attempt == c.maxSubmitAttempts {
			break
		}
		c.logger.Warn("solana: tx submit failed, sending the same transaction again",
			slog.String("signature", tx.signature),
			slog.Int("attempt", attempt),
			slog.String("error", err.Error()))
		if !sleepCtx(ctx, backoff(attempt)) {
			return ctx.Err()
		}
	}
	return fmt.Errorf("solana: tx submit gave up after %d attempts: %w",
		c.maxSubmitAttempts, lastErr)
}

// BuildAndSubmit signs one Transaction from the given instructions and submits
// it. It returns the signature also with a submit error, because the
// transaction may land all the same.
//
// The caller is responsible for calling `ConfirmSignature` (or using
// `SubmitAndConfirm`) to wait for inclusion.
func (c *chainClient) BuildAndSubmit(
	ctx context.Context,
	instructions []types.Instruction,
	signers []types.Account,
	feePayer common.PublicKey,
) (string, error) {
	tx, err := c.sign(ctx, instructions, signers, feePayer)
	if err != nil {
		return "", err
	}
	return tx.signature, c.submit(ctx, tx)
}

// ConfirmSignature polls `getSignatureStatuses` until the transaction is at
// the configured commitment (or finalized) — whichever comes first — or the
// timeout expires.
//
// Returns nil on success, ctx.Err() on cancel, and a wrapped error on
// timeout / on-chain failure. The on-chain "Err" field, if non-nil, makes
// this method return a non-retryable error: the tx made it on-chain but
// reverted.
func (c *chainClient) ConfirmSignature(ctx context.Context, signature string) error {
	deadline := time.Now().Add(c.confirmTimeout)
	for {
		st, err := c.rpc.GetSignatureStatusWithConfig(ctx, signature, client.GetSignatureStatusesConfig{
			SearchTransactionHistory: true,
		})
		if err != nil && !isEphemeralRPCErr(err) {
			return fmt.Errorf("solana: getSignatureStatus: %w", err)
		}
		if st != nil {
			if st.Err != nil {
				return fmt.Errorf("solana: tx %s reverted on-chain: %v", signature, st.Err)
			}
			if st.ConfirmationStatus != nil {
				switch *st.ConfirmationStatus {
				case rpc.CommitmentConfirmed, rpc.CommitmentFinalized:
					return nil
				}
			}
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("solana: confirm %s timed out after %s",
				signature, c.confirmTimeout)
		}
		if !sleepCtx(ctx, c.confirmPoll) {
			return ctx.Err()
		}
	}
}

// SubmitAndConfirm = BuildAndSubmit + ConfirmSignature.
func (c *chainClient) SubmitAndConfirm(
	ctx context.Context,
	instructions []types.Instruction,
	signers []types.Account,
	feePayer common.PublicKey,
) (string, error) {
	sig, err := c.BuildAndSubmit(ctx, instructions, signers, feePayer)
	if err != nil {
		return sig, err
	}
	if err := c.ConfirmSignature(ctx, sig); err != nil {
		return sig, err
	}
	return sig, nil
}

// rpcResult folds the two ways a JSON-RPC call fails, transport and answer, into
// one error.
func rpcResult[T any](res rpc.JsonRpcResponse[T], err error) (T, error) {
	if err == nil {
		err = res.GetError()
	}
	return res.Result, err
}

// isAlreadyProcessed recognises the answer to a transaction that is already in
// a block, for example because an earlier send that timed out got through.
func isAlreadyProcessed(err error) bool {
	s := err.Error()
	return strings.Contains(s, "already been processed") || strings.Contains(s, "AlreadyProcessed")
}

// isEphemeralRPCErr returns true for RPC errors that are worth retrying.
// We're conservative — only obvious-transient classes match.
func isEphemeralRPCErr(err error) bool {
	if err == nil {
		return false
	}
	s := strings.ToLower(err.Error())
	switch {
	case strings.Contains(s, "blockhash not found"):
		return true
	case strings.Contains(s, "timeout"), strings.Contains(s, "deadline exceeded"):
		return true
	case strings.Contains(s, "connection reset"), strings.Contains(s, "eof"):
		return true
	case strings.Contains(s, "503"), strings.Contains(s, "502"), strings.Contains(s, "504"):
		return true
	case strings.Contains(s, "429"), strings.Contains(s, "rate limit"):
		return true
	case strings.Contains(s, "node is behind"):
		return true
	}
	return false
}

// backoff returns exponential backoff with a small floor (250ms).
func backoff(attempt int) time.Duration {
	base := 250 * time.Millisecond
	for i := 1; i < attempt; i++ {
		base *= 2
	}
	if base > 4*time.Second {
		base = 4 * time.Second
	}
	return base
}

// sleepCtx sleeps for d unless ctx fires first. Returns false on cancel.
func sleepCtx(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return true
	case <-ctx.Done():
		return false
	}
}
