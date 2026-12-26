import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { act, cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import "@testing-library/jest-dom/vitest";
import { ProvideOverview } from "@/app/provider/overview";
import { buildsSince, earnedSince } from "@/lib/earnings";
import type { EarningBuild, OwnerEarnings, ProviderDashboard, RunningNow } from "@/lib/types";

/** The answer per path; none means that the server does not answer. */
let answers: Record<string, unknown>;
const asked: string[] = [];

vi.mock("@/lib/api", () => ({
  browserApi: () => ({
    get: async (path: string) => {
      asked.push(path);
      if (!(path in answers)) throw new Error("no answer");
      return answers[path];
    },
    post: async () => {},
  }),
}));

const DASHBOARD = "/api/v1/provide/dashboard";
const EARNINGS = "/api/v1/provide/earnings";
const BUILDS = `${EARNINGS}/builds`;
const WALLET = `${EARNINGS}/wallet`;
const ago = (minutes: number) => new Date(Date.now() - minutes * 60_000).toISOString();
const sum = (builds: number, grid: number) => ({ builds, amount: String(grid * 1_000_000_000) });
const build = (id: string, more: Partial<EarningBuild> = {}) =>
  ({ build_id: id, minutes: 4, amount: "1700000000", state: "payable", closed_at: ago(0), ...more }) as EarningBuild;
const machine = (id: string, name: string) => ({
  id: { value: id },
  displayName: name,
  status: "PROVIDER_STATUS_ACTIVE",
  hostInfo: { platform: "PLATFORM_MACOS" },
  capabilities: { supportedWorkloadTypes: ["WORKLOAD_TYPE_IOS_BUILD"], iosBuildEnabled: true },
  lastSeenAt: ago(0),
});

let earnings: OwnerEarnings;

beforeEach(() => {
  asked.length = 0;
  earnings = { share: 85, earned: sum(9, 15.3), paid: sum(4, 6.8), stopped: false } as OwnerEarnings;
  answers = {
    [DASHBOARD]: {
      has_provider: true,
      providers: [machine("m1", "Studio Mac")],
      recent_events: [{ kind: "EVENT_KIND_SCHEDULER_TRANSITION", metadata: { to: "SCHEDULER_STATE_ACTIVE" } }],
      state: { state: "SCHEDULER_STATE_PAUSED_BANDWIDTH_CAP" },
    } as unknown as ProviderDashboard,
    [EARNINGS]: earnings,
    [WALLET]: { network: "devnet", wallet: null },
    [BUILDS]: {
      builds: [
        build("now"),
        build("mine", { state: "own", amount: "0", minutes: 1 }),
        build("back", { state: "refunded" }),
        build("old", { closed_at: ago(3 * 24 * 60) }),
      ],
      more: true,
    },
  };
});
afterEach(cleanup);

const tile = (label: string) => screen.getByText(label).parentElement!.parentElement!;

describe("ProvideOverview", () => {
  it("tells how far a Mac is, and asks the server again after a change of its owner", async () => {
    const dash = answers[DASHBOARD] as ProviderDashboard;
    dash.macs = { m1: { cannot_build: "preparing: it fetches macOS" } };
    dash.providers![0].buildCheck = {};
    render(<ProvideOverview />);
    expect(await screen.findByText("Prepares itself")).toBeInTheDocument();
    dash.providers![0].buildCheck = { askedAt: ago(0) };
    const before = asked.filter((p) => p === DASHBOARD).length;
    fireEvent.click(screen.getByRole("button", { name: "Ask for the check" }));
    expect(await screen.findByText(/You asked for the check on/)).toBeInTheDocument();
    expect(asked.filter((p) => p === DASHBOARD).length).toBe(before + 1);
  });

  it("shows the money first: today, in all, what waits and what was paid", async () => {
    const { container } = render(<ProvideOverview />);
    await screen.findByText("15.3 GRID");
    await waitFor(() => expect(tile("Earned today")).toHaveTextContent(/1\.7 GRID/));
    expect(tile("Earned today")).toHaveTextContent("3 builds and phones");
    expect(tile("Earned in all")).toHaveTextContent("9 builds and phones");
    expect(tile("Not paid out yet")).toHaveTextContent("8.5 GRID");
    expect(tile("Paid out")).toHaveTextContent(/6\.8 GRID.*4 builds/);
    const page = container.textContent!;
    expect(page.indexOf("Earned today")).toBeLessThan(page.indexOf("Your Mac"));
    // Neither the words of the program nor a figure for traffic that this Mac does not lend.
    expect(page).not.toMatch(/scheduler|daemon|bandwidth|paused|schedule|\$GRID/i);
    expect(screen.getByTestId("paired-machine-status")).toHaveTextContent("Online");
  });

  it("asks for the money again when somebody comes back to the page", async () => {
    render(<ProvideOverview />);
    await screen.findByText("15.3 GRID");
    earnings.earned = sum(10, 17);
    vi.spyOn(Date, "now").mockReturnValue(Date.now() + 5_000);
    fireEvent.focus(window);
    expect(await screen.findByText("17 GRID")).toBeVisible();
    vi.restoreAllMocks();
  });

  it("follows the switch of paying out, and says when payouts are stopped", async () => {
    render(<ProvideOverview />);
    await screen.findByText("15.3 GRID");
    expect(tile("Not paid out yet")).toHaveTextContent("Paying out is not open yet.");
    cleanup();
    earnings.paying_out = { from: "1000000000", every_seconds: 600 };
    render(<ProvideOverview />);
    await screen.findByText("15.3 GRID");
    expect(tile("Not paid out yet")).toHaveTextContent("It is paid to your wallet by itself.");
    cleanup();
    earnings.stopped = true;
    render(<ProvideOverview />);
    await screen.findByText("15.3 GRID");
    expect(tile("Not paid out yet")).toHaveTextContent("Payouts to you are stopped");
  });

  it("counts what is in his balance as his, and asks for no wallet for it", async () => {
    earnings.goes_to = "balance";
    earnings.credited = { builds: 3, amount: "8000000000" };
    answers[WALLET] = { network: "devnet", wallet: null };
    render(<ProvideOverview />);
    await screen.findByText("15.3 GRID");
    expect(tile("Not paid out yet")).toHaveTextContent("0.5 GRID");
    expect(tile("Not paid out yet")).toHaveTextContent("It goes into your balance by itself, after a while.");
    expect(screen.queryByRole("link", { name: "Connect a wallet" })).toBeNull();
  });

  it("asks for a wallet only while there is none", async () => {
    render(<ProvideOverview />);
    expect(await screen.findByRole("link", { name: "Connect a wallet" })).toHaveAttribute(
      "href",
      "/provider/earnings#wallet",
    );
    for (const answer of [{ network: "devnet", wallet: { id: "1" } }, undefined]) {
      cleanup();
      if (answer) answers[WALLET] = answer;
      else delete answers[WALLET];
      render(<ProvideOverview />);
      await screen.findByText("15.3 GRID");
      expect(screen.queryByText(/next step/)).toBeNull();
    }
  });

  it("lists what ran last, for how long and what it earned", async () => {
    render(<ProvideOverview />);
    const rows = await screen.findAllByTestId("latest-build");
    expect(rows).toHaveLength(4);
    expect(rows[0]).toHaveTextContent(/^Build or phone, 4 minutes.*\+1\.7 GRID$/);
    expect(rows[1]).toHaveTextContent(/^Build or phone, 1 minute\D.*Your own order, earns nothing$/);
    expect(rows[2]).toHaveTextContent(/Refunded to the customer$/);
    cleanup();
    answers[BUILDS] = { builds: [build("phone", { running: true, minutes: 90 })], more: false };
    render(<ProvideOverview />);
    expect(await screen.findByTestId("latest-build")).toHaveTextContent(/^Phone, still running, 90 minutes booked/);
  });

  it("says why nothing was earned today, and the next step, until something is", async () => {
    const dash = answers[DASHBOARD] as ProviderDashboard;
    dash.providers![0].lastSeenAt = "2025-06-12T08:00:00Z";
    dash.providers![0].buildCheck = {};
    answers[BUILDS] = { builds: [], more: false };
    earnings.earned = earnings.paid = sum(0, 0);
    render(<ProvideOverview />);
    expect(await screen.findByText(/has not been seen since 12 June 2025, so it earns nothing\./)).toBeVisible();
    expect(screen.getByRole("link", { name: "Add a machine" })).toHaveAttribute("href", "/onboard");
    expect(screen.getByText("You earn when somebody else's phone or build runs on a Mac of this account.")).toBeVisible();
    // One next step, and a machine that looks switched off.
    await waitFor(() => expect(tile("Earned in all")).toHaveTextContent("0 GRID"));
    expect(screen.queryByText(/next step/)).toBeNull();
    expect(screen.getByTestId("paired-machine-status")).toHaveTextContent("Off or offline since 12 June 2025");
    expect(screen.getByTestId("paired-machine-status")).toHaveAttribute("data-status", "neutral");
    expect(screen.queryByRole("button", { name: /^Ask/ })).toBeNull();
    cleanup();
    answers[BUILDS] = { builds: [build("now")], more: false };
    render(<ProvideOverview />);
    await waitFor(() => expect(tile("Earned today")).toHaveTextContent("1.7 GRID"));
    expect(screen.queryByText(/Nothing earned today/)).toBeNull();
    expect(screen.getByText(/^You earn when somebody else's/)).toBeVisible();
  });

  describe("while somebody uses a Mac", () => {
    const run = (id: string, minutes: number, more: Partial<RunningNow> = {}): RunningNow => ({
      build_id: id, provider_id: "m1", phone: true, minutes, charged: String(minutes * 500_000_000), own: false, ...more,
    });
    const phone = (minutes: number, running = true) =>
      build("phone", { running, minutes, amount: String(minutes * 425_000_000) });
    /** What the services say from now on, and the page has asked again. */
    const later = async (running: RunningNow[] | null | undefined, builds: EarningBuild[]) => {
      (answers[DASHBOARD] as ProviderDashboard).running = running;
      answers[BUILDS] = { builds, more: false };
      await act(() => vi.advanceTimersByTimeAsync(15_000));
    };
    beforeEach(() => vi.useFakeTimers({ shouldAdvanceTime: true }));
    afterEach(() => vi.useRealTimers());

    it("shows a phone from its first minute to its end, and counts no minute twice", async () => {
      answers[BUILDS] = { builds: [], more: false };
      const { container } = render(<ProvideOverview />);
      await waitFor(() => expect(tile("Earned today")).toHaveTextContent(/0 GRID.*0 builds and phones/));
      expect(container).not.toHaveTextContent(/In use now|Running now/);

      // 15 seconds later the page says it, and so it goes on each minute.
      for (const minutes of [1, 5]) {
        await later([run("phone", minutes)], []);
        const earned = `${minutes * 0.425} GRID`;
        expect(screen.getByText(`In use now: a phone in the browser, for ${minutes} minute${minutes > 1 ? "s" : ""}.`)).toBeVisible();
        expect(container).toHaveTextContent(`${earned} so far. It is booked every few minutes.`);
        expect(tile("Earned today, so far")).toHaveTextContent(`${earned}1 build or phone, ${earned} of it not booked yet`);
        // All that he has earned holds it too, or today would be more than all. And what runs stands first.
        expect(tile("Earned in all")).toHaveTextContent(`${minutes === 1 ? "15.725" : "17.425"} GRID9 builds and phones, and ${earned} not booked yet`);
        const words = container.textContent!;
        expect(words.indexOf("Running now")).toBeLessThan(words.indexOf("Earned today"));
      }
      // Its first slice is booked.
      await later([run("phone", 6)], [phone(5)]);
      expect(container).toHaveTextContent("Running now: 6 minutes, 2.55 GRID so far.");
      expect(tile("Earned today, so far")).toHaveTextContent("2.55 GRID1 build or phone, 0.425 GRID of it not booked yet");
      expect(screen.getAllByTestId("latest-build")).toHaveLength(1);
      // Its end, all of it booked.
      await later([], [phone(7, false)]);
      expect(tile("Earned today")).toHaveTextContent(/^Earned today2\.975 GRID1 build or phone$/);
      expect(tile("Earned in all")).toHaveTextContent(/^Earned in all15\.3 GRID9 builds and phones$/);
      expect(container).not.toHaveTextContent(/In use now|Running now|so far/);
    });

    it("says it on each of two Macs, and in one line", async () => {
      (answers[DASHBOARD] as { providers: unknown[] }).providers.push(machine("m2", "Desk"));
      answers[BUILDS] = { builds: [], more: false };
      render(<ProvideOverview />);
      await screen.findByText("Desk");
      await later([run("a", 3), run("b", 2, { provider_id: "m2", phone: false })], []);
      const card = (name: string) => screen.getByText(name).closest("li");
      expect(card("Studio Mac")).toHaveTextContent("In use now: a phone in the browser, for 3 minutes.");
      expect(card("Desk")).toHaveTextContent("In use now: a build, for 2 minutes.");
      expect(screen.getByText(/^Running now: 2 orders, 5 minutes together, 2\.125 GRID so far\./)).toBeVisible();
      expect(tile("Earned today, so far")).toHaveTextContent("2.125 GRID2 builds and phones");
    });

    it("says that his own phone earns nothing", async () => {
      render(<ProvideOverview />);
      await screen.findByText("15.3 GRID");
      await later([run("a", 3, { own: true, charged: "0" })], []);
      expect(screen.getByText(/^In use now: your own phone in the browser, for 3 minutes, earns nothing/)).toBeVisible();
      expect(screen.getByText("Running now: 3 minutes. What you order yourself earns nothing on your own Mac.")).toBeVisible();
      expect(tile("Earned today")).toHaveTextContent("0 GRID");
    });

    it("stays as it was when nobody answers what runs", async () => {
      const { container } = render(<ProvideOverview />);
      await waitFor(() => expect(tile("Earned today")).toHaveTextContent(/1\.7 GRID/));
      for (const running of [null, undefined]) {
        (answers[DASHBOARD] as ProviderDashboard).running = running;
        await act(() => vi.advanceTimersByTimeAsync(30_000));
        expect(tile("Earned today")).toHaveTextContent(/^Earned today1\.7 GRID3 builds and phones$/);
        expect(container).not.toHaveTextContent(/In use now|Running now|so far/);
      }
    });
  });

  it("asks for the state of each other machine", async () => {
    (answers[DASHBOARD] as { providers: unknown[] }).providers.push(
      machine("m2", "Desk"),
      machine("m3", "Attic"),
    );
    // Paused by its owner: protojson leaves the zero out.
    answers[`${DASHBOARD}?provider_id=m2`] = { state: { usage: {} } };
    render(<ProvideOverview />);
    const now = await screen.findAllByTestId("paired-machine-status");
    expect(now.map((n) => n.textContent)).toEqual(["Online", "Paused", "Online"]);
  });

  it("shows dashes and not zeros when the ledger does not answer", async () => {
    answers = { [DASHBOARD]: answers[DASHBOARD] };
    const { container } = render(<ProvideOverview />);
    expect(await screen.findByText(/^The server did not answer\./)).toBeInTheDocument();
    expect(screen.getAllByText("—")).toHaveLength(4);
    expect(container).not.toHaveTextContent(/\d GRID/);
  });
});

describe("what was earned today", () => {
  const since = Date.parse("2026-12-20T00:00:00Z");

  it("takes of one that began before midnight the minutes after it", () => {
    const day = { minutes: 1440, amount: "612000000000" };
    expect(earnedSince([build("a", { ...day, closed_at: "2026-12-20T06:00:00Z" })], since)).toBe("153000000000");
    expect(earnedSince([build("b", { closed_at: "2026-12-20T00:04:00Z" })], since)).toBe("1700000000");
    expect(earnedSince([build("c", { closed_at: "2026-12-19T23:59:00Z" })], since)).toBe("0");
  });

  it("reads on as long as the last one shown is of today", async () => {
    const early = (id: string) => build(id, { closed_at: "2026-12-20T03:00:00Z" });
    answers[BUILDS] = { builds: [early("b1"), early("b2")], more: true };
    answers[`${BUILDS}?before=b2`] = { builds: [early("b2"), build("b3", { closed_at: "2026-12-19T03:00:00Z" })], more: true };
    expect((await buildsSince(since)).map((b) => b.build_id)).toEqual(["b1", "b2", "b3"]);
    expect(asked).toEqual([BUILDS, `${BUILDS}?before=b2`]);
  });
});
