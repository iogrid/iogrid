"use client";

import * as React from "react";
import Link from "next/link";
import { useWallet } from "@solana/wallet-adapter-react";
import { useWalletModal } from "@solana/wallet-adapter-react-ui";

import { GetWallet } from "@/components/wallet/get-wallet";
import { PingWallet, WALLET } from "@/components/wallet/ping-wallet";
import { type Problem, WalletProblem } from "@/components/wallet/problem";
import { Button, ButtonLink, Section, Sheet, useSay } from "@/design";
import { ApiError, browserApi } from "@/lib/api";
import { encodeSignature } from "@/lib/solana/siws";
import type { OwnerEarnings, OwnerWallet, WalletAsk } from "@/lib/types";
import { whenOf } from "./words";

const HERE = "/balance/earned";
const last = (address: string) => address.slice(-4);

/**
 * The one wallet of the owner. He proves that it is his with a text that he confirms in it, so
 * nobody who has only his session can lead his money away unseen.
 */
export function EarnedWallet({
  mine,
  failed,
  goesTo,
  onChange,
}: {
  mine: OwnerWallet | null;
  failed: boolean;
  goesTo?: OwnerEarnings["goes_to"];
  onChange: (mine: OwnerWallet) => void;
}) {
  const connected = useWallet();
  const { setVisible } = useWalletModal();
  const say = useSay();
  const [busy, setBusy] = React.useState<"use" | "undo" | null>(null);
  const [asks, setAsks] = React.useState(false);
  const [problem, setProblem] = React.useState<Problem | null>(null);

  const wallet = mine?.wallet;
  const address = connected.publicKey?.toBase58();
  const another = address !== undefined && address !== wallet?.address;
  // The wallet from before comes back with Undo, at once. To set it again would begin a new wait.
  const undoIsTheWay = another && !wallet?.usable && address === wallet?.before;

  async function change(what: "use" | "undo", step: () => Promise<OwnerWallet>, done: (now: OwnerWallet) => string) {
    setBusy(what);
    setProblem(null);
    try {
      const now = await step();
      onChange(now);
      say(done(now));
    } catch (err) {
      setProblem(
        err instanceof ApiError && err.code === "sign_in_again"
          ? { text: err.message, signIn: true }
          : { text: inPlainWords(err) },
      );
    } finally {
      setBusy(null);
      setAsks(false);
    }
  }

  const use = (address: string, sign: (text: Uint8Array) => Promise<Uint8Array>) =>
    change(
      "use",
      async () => {
        const ask = await browserApi().post<WalletAsk>(`${WALLET}/ask`, { wallet: address });
        const signature = await sign(new TextEncoder().encode(ask.text)).catch((err) => {
          throw new NotSigned(err instanceof Error ? err.message : "");
        });
        return browserApi().post<OwnerWallet>(WALLET, {
          wallet: address,
          number: ask.number,
          signature: encodeSignature(signature),
        });
      },
      ({ wallet }) =>
        wallet && !wallet.usable
          ? `This wallet is used from ${whenOf(wallet.usable_at)} on.`
          : "This is your wallet now.",
    );

  const undo = (id: string) =>
    change(
      "undo",
      () => browserApi().post<OwnerWallet>(`${WALLET}/undo`, { id }),
      ({ wallet }) => (wallet ? `Your wallet is the one that ends in ${last(wallet.address)} again.` : "You have no wallet now."),
    );

  const pressed = (step: () => void) => () => {
    setProblem(null);
    step();
  };
  return (
    <div id="wallet">
      <Section title="My wallet">
        {!mine ? (
          <p role="status" className="soft mt-3">
            {failed ? "Your wallet does not answer right now. We ask again by ourselves." : "One moment."}
          </p>
        ) : (
          <>
            {wallet ? (
              <p className="mt-3" style={{ maxWidth: "62ch" }}>
                <b>
                  It ends in <span className="num">{last(wallet.address)}</span>.
                </b>{" "}
                <span className="soft">{whatItIsFor(goesTo, wallet)}</span>
              </p>
            ) : (
              <>
                <p className="soft mt-3" style={{ maxWidth: "62ch" }}>
                  {goesTo === "balance"
                    ? "You have none here, and you need none: what your computers earn comes into your balance. With a wallet you can also send GRID out of ioGrid."
                    : "You have none here yet. Nothing can be sent to you before you connect one."}
                </p>
                <GetWallet>
                  If that takes you longer than five minutes, we ask you to sign in once more before you choose where your
                  money goes.
                </GetWallet>
              </>
            )}
            <div className="row" style={{ marginTop: 18 }}>
              {another && !undoIsTheWay && connected.signMessage ? (
                <Button
                  busy={busy === "use"}
                  disabled={busy !== null}
                  onClick={pressed(() => use(address, connected.signMessage!))}
                >
                  {busy === "use" ? "Look at your wallet" : `Use the one that ends in ${last(address)}`}
                </Button>
              ) : null}
              <Button look="line" disabled={busy !== null} onClick={pressed(() => setVisible(true))}>
                {address || wallet ? "Connect another wallet" : "Connect a wallet"}
              </Button>
              {/* Without one before it, there is Disconnect below. The mail about a new wallet names both words. */}
              {wallet?.before && !wallet.usable ? (
                <Button look="line" disabled={busy !== null} onClick={pressed(() => setAsks(true))}>
                  Undo, back to the one that ends in {last(wallet.before)}
                </Button>
              ) : null}
              {wallet && goesTo === "balance" ? (
                <ButtonLink look="word" href="/balance/send">
                  Send GRID to it
                </ButtonLink>
              ) : null}
            </div>
            <p className="soft small" style={{ marginTop: 12, maxWidth: "62ch" }}>
              {another && !connected.signMessage
                ? "This wallet cannot confirm that it is yours. Use another one."
                : "We ask you to confirm in your wallet that it is yours. That sends nothing and costs nothing."}
            </p>
            <p className="small" style={{ marginTop: 8, maxWidth: "62ch" }}>
              From then on what your computers earn goes to that wallet, not into your balance. You change that under{" "}
              {wallet ? <Link href="/balance/send">Send to my wallet</Link> : "Send to my wallet"}, with “Keep it here”.
              {/* His yes to Ping is for sending only: our service leaves the choice as it is. */}
              {goesTo === "balance" && mine.connects_ping && !wallet?.ping
                ? " With a Ping wallet it keeps coming into your balance."
                : null}
            </p>
            <PingWallet mine={mine} onChange={onChange} here={HERE} />
          </>
        )}
        <WalletProblem problem={problem} here={HERE} />
      </Section>
      {wallet?.before && !wallet.usable ? (
        <Sheet open={asks} title={`Go back to the wallet that ends in ${last(wallet.before)}?`} onClose={() => setAsks(false)}>
          <p className="soft">The new one, which ends in {last(wallet.address)}, is then not used.</p>
          <div className="row" style={{ marginTop: 20 }}>
            <Button onClick={() => setAsks(false)}>Keep the new one</Button>
            <Button look="line" busy={busy === "undo"} onClick={() => undo(wallet.id)}>
              Go back
            </Button>
          </div>
        </Sheet>
      ) : null}
    </div>
  );
}

function whatItIsFor(goesTo: OwnerEarnings["goes_to"], wallet: NonNullable<OwnerWallet["wallet"]>): string {
  const from = `from ${whenOf(wallet.usable_at)} on`;
  if (goesTo === "balance") {
    return wallet.usable
      ? "What your computers earn comes into your balance, and from there you can send GRID to this wallet."
      : `What your computers earn comes into your balance. You can send GRID to this wallet ${from}.`;
  }
  // Where it goes is not known yet.
  if (!goesTo) return wallet.usable ? "" : `Nothing is sent to it before ${whenOf(wallet.usable_at)}.`;
  return wallet.usable
    ? "What your computers earn goes to it."
    : `What your computers earn goes to it ${from}. Nothing is sent before.`;
}

/** The wallet did not sign. Its words are for programmers. */
class NotSigned extends Error {}

/** What went wrong, and what he can do now. */
function inPlainWords(err: unknown): string {
  if (err instanceof NotSigned) {
    return /reject|denied|declin|cancel/i.test(err.message)
      ? "You did not confirm it in your wallet. Nothing was changed."
      : "Your wallet did not answer. Nothing was changed. Open your wallet, then try again.";
  }
  if (!(err instanceof ApiError)) return "There is no connection right now. Try again.";
  switch (err.code) {
    case "bad_signature":
      return "That was confirmed with another account than this one. Nothing was changed. Look which account is chosen in your wallet, then try again.";
    case "number_expired":
      return "That took longer than five minutes, so it no longer counts. Nothing was changed. Try again.";
    case "wallet_taken":
      return "This wallet belongs to somebody else at ioGrid. Nothing was changed. Connect another wallet.";
    case "bad_wallet":
      return "Nothing can be sent to this address. Nothing was changed. Connect another wallet.";
    case "nothing_to_undo":
      return "Your new wallet is in use already, so there is no way back. Connect the other wallet and use it again.";
    default:
      return "That did not work. Try again in a moment.";
  }
}
