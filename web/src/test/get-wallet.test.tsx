import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen } from "@testing-library/react";
import "@testing-library/jest-dom/vitest";
import { WalletReadyState, type Adapter } from "@solana/wallet-adapter-base";
import { useWallet } from "@solana/wallet-adapter-react";
import { GetWallet } from "@/components/wallet/get-wallet";
import { SolanaWalletProvider } from "@/lib/solana/provider";

/** As much of an adapter as the list needs. */
const adapter = (name: string, readyState: WalletReadyState) =>
  ({ name, readyState, icon: "", url: "", on: vi.fn(), off: vi.fn() }) as unknown as Adapter;

function Names() {
  return <p>list: {useWallet().wallets.map((w) => w.adapter.name).join(", ")}</p>;
}
const show = (...adapters: Adapter[]) =>
  render(
    <SolanaWalletProvider adapters={adapters}>
      <Names />
      <GetWallet>Five minutes.</GetWallet>
    </SolanaWalletProvider>,
  );
const phantom = (state: WalletReadyState) => adapter("Phantom", state);
const solflare = adapter("Solflare", WalletReadyState.Loadable);

const reload = vi.fn();
const comeBack = () => fireEvent(document, new Event("visibilitychange"));

beforeEach(() => {
  reload.mockReset();
  sessionStorage.clear();
  vi.stubGlobal("location", { href: "https://iogrid.test/provider/earnings", origin: "https://iogrid.test", reload });
});
afterEach(() => {
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

describe("who has no wallet", () => {
  it("finds only wallets that open in the list", () => {
    show(phantom(WalletReadyState.NotDetected), solflare);
    expect(screen.getByText("list: Solflare")).toBeVisible();
  });

  it("reads what a wallet is and gets one in a new tab", () => {
    show(phantom(WalletReadyState.NotDetected), solflare);
    expect(screen.getByText("A wallet is a free app that holds your GRID.")).toBeVisible();
    expect(screen.getByText("Five minutes.")).toBeVisible();
    const link = screen.getByRole("link", { name: "Get Phantom" });
    expect(link).toHaveAttribute("href", "https://phantom.com/download");
    expect(link).toHaveAttribute("target", "_blank");
    expect(screen.queryByRole("link", { name: /Open this page/ })).toBeNull();
  });

  it("comes back to a page that sees the new wallet", () => {
    const first = show(phantom(WalletReadyState.NotDetected));
    comeBack();
    expect(reload).not.toHaveBeenCalled(); // he was away for something else
    fireEvent.click(screen.getByRole("link", { name: "Get Phantom" }));
    comeBack();
    expect(reload).toHaveBeenCalledTimes(1);
    first.unmount();

    // He looked too early: still none. The next time it is there.
    const second = show(phantom(WalletReadyState.NotDetected));
    comeBack();
    expect(reload).toHaveBeenCalledTimes(2);
    second.unmount();

    show(phantom(WalletReadyState.Installed));
    expect(screen.getByText("list: Phantom")).toBeVisible();
    expect(screen.queryByText(/A wallet is/)).toBeNull();
    comeBack();
    expect(reload).toHaveBeenCalledTimes(2);
  });

  it.each([
    ["an iPhone", "Mozilla/5.0 (iPhone; CPU iPhone OS 26_1 like Mac OS X)", 5],
    ["an iPad, which calls itself a Mac", "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7)", 5],
    ["Android", "Mozilla/5.0 (Linux; Android 16)", 5],
  ])("opens the page in the wallet's own browser on %s", (_, agent, touch) => {
    vi.spyOn(navigator, "userAgent", "get").mockReturnValue(agent);
    vi.stubGlobal("navigator", Object.create(navigator, { maxTouchPoints: { value: touch }, userAgent: { value: agent } }));
    show(phantom(WalletReadyState.NotDetected));
    expect(screen.getByRole("link", { name: "Open this page in Phantom" })).toHaveAttribute(
      "href",
      "https://phantom.com/ul/browse/https%3A%2F%2Fiogrid.test%2Fprovider%2Fearnings?ref=https%3A%2F%2Fiogrid.test",
    );
    expect(screen.getByText(/You can also do this on a computer/)).toBeVisible();
    fireEvent.click(screen.getByRole("link", { name: "Get Phantom" }));
    comeBack();
    expect(reload).not.toHaveBeenCalled(); // his browser never sees the app
  });
});
