/**
 * package.json gives two wallet packages a newer part than they ask for themselves
 * ("overrides"): jayson under @solana/web3.js, uuid under the Solflare SDK. Here both do
 * their one job with the real packages: a wrong balance or a signature that belongs to
 * another question would be about people's money and sign-in.
 * Node loads the packages' Node builds; tests/e2e/wallet.spec.ts uses the browser builds,
 * in the website as it is built.
 */
import http from "node:http";
import type { AddressInfo } from "node:net";
import { Connection, PublicKey } from "@solana/web3.js";
import { SolflareWalletAdapter } from "@solana/wallet-adapter-solflare";
import { afterAll, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import { fetchWalletBalances } from "@/lib/solana/balances";
import { encodeSignature } from "@/lib/solana/siws";

const owner = new PublicKey(new Uint8Array(32).fill(7));

describe("jayson under @solana/web3.js: questions to a Solana node", () => {
  type Question = { jsonrpc: string; id: string; method: string; params: unknown[] };
  let asked: (Question | Question[])[] = [];
  let connection: Connection;

  const answerTo = ({ id, method, params }: Question) => {
    const say = (result: unknown) => ({ jsonrpc: "2.0", id, result });
    switch (method) {
      case "getBalance":
        return say({ context: { slot: 1 }, value: 2_500_000_000 });
      case "getTokenAccountsByOwner": {
        const info = { tokenAmount: { amount: "12500000", decimals: 6, uiAmount: 12.5, uiAmountString: "12.5" } };
        const data = { program: "spl-token", parsed: { type: "account", info }, space: 165 };
        const account = { data, executable: false, lamports: 1, owner: owner.toBase58(), rentEpoch: 0 };
        return say({ context: { slot: 1 }, value: [{ pubkey: owner.toBase58(), account }] });
      }
      case "getSignaturesForAddress":
        return say([{ signature: `of ${params[0]}`, slot: 1, err: null, memo: null }]);
      case "getTransaction":
        return say(null);
      default:
        return { jsonrpc: "2.0", id, error: { code: -32005, message: "Node is behind" } };
    }
  };

  const node = http.createServer((req, res) => {
    let body = "";
    req.on("data", (d) => (body += d));
    req.on("end", () => {
      const question = JSON.parse(body);
      asked.push(question);
      res.setHeader("content-type", "application/json");
      // Several answers may come in any order; the id says which is which.
      res.end(JSON.stringify(Array.isArray(question) ? question.map(answerTo).reverse() : answerTo(question)));
    });
  });

  beforeAll(async () => {
    await new Promise<void>((done) => node.listen(0, "127.0.0.1", done));
    connection = new Connection(`http://127.0.0.1:${(node.address() as AddressInfo).port}`, "confirmed");
  });
  beforeEach(() => {
    asked = [];
  });
  afterAll(() => {
    node.close();
  });

  it("reads the balances that the wallet page shows", async () => {
    const { sol, usdc } = await fetchWalletBalances(connection, owner);
    expect(sol).toEqual({ uiAmount: 2.5, rawAmount: "2500000000", decimals: 9 });
    expect(usdc).toEqual({ uiAmount: 12.5, rawAmount: "12500000", decimals: 6 });
    expect(asked[0]).toMatchObject({ jsonrpc: "2.0", method: "getBalance", params: [owner.toBase58(), { commitment: "confirmed" }] });
  });

  it("gives each question a number of its own, also several in one call", async () => {
    await connection.getBalance(owner);
    expect(await connection.getTransactions(["a", "b"], { maxSupportedTransactionVersion: 0 })).toEqual([null, null]);
    expect(asked[1]).toHaveLength(2);
    const ids = asked.flat().map((q) => q.id);
    expect(ids.every((id) => typeof id === "string" && id !== "")).toBe(true);
    expect(new Set(ids).size).toBe(3);
  });

  it("says so when the node refuses", async () => {
    await expect(connection.getSlot()).rejects.toThrow("Node is behind");
  });
});

describe("uuid under the Solflare SDK: questions to the wallet's window", () => {
  it("gives each signature to the question it answers", async () => {
    const adapter = new SolflareWalletAdapter();
    const connecting = adapter.connect();
    const frame = await vi.waitFor(() => {
      const it = document.querySelector<HTMLIFrameElement>(".solflare-wallet-adapter-iframe iframe");
      if (!it?.contentWindow) throw new Error("no window of the wallet yet");
      return it;
    });
    const wallet = frame.contentWindow!;
    const asked = vi.spyOn(wallet, "postMessage").mockImplementation(() => {});
    const fromWallet = (data: unknown) =>
      window.dispatchEvent(
        new MessageEvent("message", { source: wallet, data: { channel: "solflareIframeToWalletAdapter", data } }),
      );

    fromWallet({ type: "event", event: { type: "connect", data: { publicKey: owner.toBase58() } } });
    await connecting;
    expect(adapter.publicKey?.toBase58()).toBe(owner.toBase58());

    const first = adapter.signMessage(new TextEncoder().encode("first"));
    const second = adapter.signMessage(new TextEncoder().encode("second"));
    await vi.waitFor(() => expect(asked).toHaveBeenCalledTimes(2));
    const ids = asked.mock.calls.map(([message]) => message.data.id);
    expect(ids[0]).toMatch(/^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/);
    expect(ids[1]).not.toBe(ids[0]);

    // The person answers the second question first.
    fromWallet({ type: "response", id: ids[1], result: encodeSignature(new Uint8Array(64).fill(2)) });
    fromWallet({ type: "response", id: ids[0], result: encodeSignature(new Uint8Array(64).fill(1)) });
    expect([...(await first)]).toEqual(Array(64).fill(1));
    expect([...(await second)]).toEqual(Array(64).fill(2));
  });
});
