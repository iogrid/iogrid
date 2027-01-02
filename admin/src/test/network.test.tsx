/** The network for administrators: every computer, every customer, who is on which computer, and what administrators did. */
import "@testing-library/jest-dom/vitest";

import { cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { placeName } from "@/components/network/data";
import { Days, everyDay } from "@/components/network/days";
import { actWords, change, Log, whom } from "@/components/network/log";
import { Network } from "@/components/network/network";
import { OneComputer, OneCustomer } from "@/components/network/one";

// A press that comes at once is taken: nobody waits a second here (lib/use-settled.ts).
vi.mock("@/lib/use-settled", () => ({ useSettled: () => true }));

const id = (n: number) => `${n}1111111-0000-4000-8000-000000000001`;
const past = (minutes: number) => new Date(Date.now() - minutes * 60_000).toISOString();
const [MILAN, STUDIO, OFF, SAM, WORKSPACE, PHONE] = [1, 2, 3, 4, 5, 6].map(id) as [string, string, string, string, string, string];

let answers: Record<string, unknown>;
let asked: string[];
let put: [url: string, body: unknown][];

beforeEach(() => {
  asked = [];
  put = [];
  answers = {
    "/network": {
      machines: [
        { id: MILAN, region: "it-milan", status: "active", online: true, since: past(600), last_seen: past(0), open: 2, active: 1, connections_24h: 3, month_bytes_in: 1_048_576, month_bytes_out: 1_048_576 },
        { id: OFF, region: "in-hyderabad", status: "active", online: false, since: past(900), last_seen: past(180), open: 0, connections_24h: 0 },
      ],
      customers: [
        { id: WORKSPACE, open: 1, connections_month: 4, last: past(5), regions: ["it-milan"], month_bytes_in: 1_048_576, month_bytes_out: 0 },
        { id: PHONE, open: 1, connections_month: 1, last: past(1), regions: ["it-milan"] },
      ],
    },
    "/work/offers": { offers: [{ id: STUDIO, platforms: ["ios"], ai: ["voice"], country: "OM", open: 1, orders_month: 7, seconds_month: 4_200 }] },
    "/programs": {
      machines: [
        { provider_id: STUDIO, name: "Studio Mac", platform: "PLATFORM_MACOS", version: "0.1.16", state: "runs", customers: 1, seen_at: past(1), silent: false, always: true, pressed: false, refused: false },
      ],
    },
    "/providers/list": { providers: [{ id: { value: STUDIO }, displayName: "Studio Mac", ownerUserId: { value: SAM }, lastSeenAt: past(1) }] },
    "/people/accounts": { accounts: [{ user: SAM, mail: "sam@example.com", since: past(5_000), last: past(9), workspaces: [WORKSPACE] }], more: false },
    "/network/connections": {
      connections: [
        { id: id(7), customer: WORKSPACE, machine: MILAN, region: "it-milan", began: past(5), open: true, last_seen: past(1), bytes_in: 1_048_576, bytes_out: 0 },
        { id: id(8), customer: PHONE, machine: MILAN, region: "it-milan", began: past(9), ended: past(8), why: "replaced_by_same_device", open: false },
      ],
      more: false,
    },
    "/work/orders": { orders: [{ id: "a".repeat(32), customer: WORKSPACE, person: SAM, machine: STUDIO, kind: "ios_build", status: "running", computers: 2, ordered: past(3), began: past(2) }], more: false },
    "/network/traffic": { days: [{ day: past(0), region: "it-milan", connections: 4, customers: 2, bytes_in: 2_097_152, bytes_out: 0 }], refusals: [
      { day: past(1500), region: "it-milan", why: "no_peer", times: 2 }, { day: past(0), region: "it-milan", why: "no_peer", times: 3 }, { day: past(0), region: "", why: "share_used", times: 7 },
    ] },
    "/network/used-up": { networks: [], more: false },
    "/work/days": { days: [{ day: past(0), kind: "ios_build", orders: 7, failed: 1, customers: 2, seconds: 4_200 }] },
    "/acts": { acts: [{ id: 9, at: past(3), by: SAM, who: "sam@example.com", act: `GET /network/connections machine=${MILAN}`, said: {}, status: 200 }], more: true },
  };
  vi.stubGlobal("fetch", vi.fn(async (url: string, init?: RequestInit) => {
    asked.push(url);
    if (init?.method === "PUT") put.push([url, JSON.parse(String(init.body))]);
    const path = url.replace(/^.*\/api\/v1(\/admin)?/, "").split("?")[0]!;
    const answer = answers[path];
    return answer ? Response.json(answer) : Response.json({ message: "vpn-svc does not answer" }, { status: 503 });
  }));
});
afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

const cells = (row: HTMLElement) => [...row.children].map((c) => c.textContent);
const part = async (name: string) => within(await screen.findByRole("region", { name }));
const fact = (name: string) => screen.getByText(name).nextSibling;

describe("the network", () => {
  it("shows each computer once, those that are there first, with all that it does", async () => {
    render(<Network />);
    const rows = await screen.findAllByTestId("computer");
    expect(rows.map((r) => cells(r).slice(0, 4))).toEqual([
      ["Computer 11111111", "Italy, Milan", "Yes", "VPN"],
      ["Studio Mac", "Oman", "Yes", "iPhone builds, AI: voice"],
      ["Computer 31111111", "India, Hyderabad", "No, seen 3 hours ago", "nothing now"],
    ]);
    expect(within(rows[0]!).getByRole("link")).toHaveAttribute("href", `/network/computer/${MILAN}`);
    expect(fact("Computers that are there now")).toHaveTextContent("2 of 3");
    expect(fact("Countries with the VPN")).toHaveTextContent("1");
    expect(fact("Went through the VPN this month")).toHaveTextContent("2.0 MB");
  });

  it("draws a computer as the box that it is, whatever its name is", async () => {
    answers["/providers/list"] = { providers: [{ id: { value: STUDIO }, displayName: "Studio Mac", hostInfo: { platform: "PLATFORM_MACOS", model: "Mac16,10" }, lastSeenAt: past(1) }] };
    render(<Network />);
    expect((await screen.findAllByTestId("computer"))[1]!.querySelector(".os")).toHaveClass("dev", "mini");
    cleanup();
    const { container } = render(<OneComputer id={STUDIO} />);
    await screen.findByRole("heading", { level: 1, name: "Studio Mac" });
    expect(container.querySelector(".os")).toHaveClass("dev", "mini");
  });

  it("says that nobody has measured it, and never zero, of a computer that does not count", async () => {
    render(<Network />);
    const rows = await screen.findAllByTestId("computer");
    expect(cells(rows[0]!).slice(4)).toEqual(["1", "2.0 MB", "0"]);
    expect(cells(rows[2]!).slice(4)).toEqual(["0", "not measured", "0"]);
  });

  it("says who is connected over which computer, by the address where there is an account", async () => {
    render(<Network />);
    const now = await part("Connected to the VPN now");
    const [first, second] = await now.findAllByTestId("connection");
    await waitFor(() => expect(cells(first!)).toEqual(["sam@example.com", "Computer 11111111", "Italy, Milan", "5 minutes ago", "Open, heard 1 minute ago", "1.0 MB"]));
    expect(cells(second!)[0]).toBe("Customer 61111111");
    expect(cells(second!)[4]).toBe("Ended 8 minutes ago: the phone made a new one");
    expect(asked).toContain("/api/v1/admin/network/connections?open=yes");
    const order = (await screen.findAllByTestId("order"))[0]!;
    expect(cells(order)).toEqual(["iPhone build aaaaaaaa", "sam@example.com", "Studio Mac", "3 minutes ago", "running, on 2 computers one after another", "2 min"]);
  });

  it("has a customer with an account once, also when the VPN knows the workspace only", async () => {
    render(<Network />);
    const rows = await screen.findAllByTestId("customer");
    expect(rows.map((r) => cells(r)[0])).toEqual(["Customer 61111111", "sam@example.com"]);
    expect(cells(rows[0]!)[1]).toBe("has no account");
    expect(within(rows[1]!).getByRole("link")).toHaveAttribute("href", `/network/customer/${WORKSPACE}`);
  });

  it("shows what it has when one service is away, and says which part is not there", async () => {
    delete answers["/network"];
    render(<Network />);
    expect(cells((await screen.findAllByTestId("computer"))[0]!)[0]).toBe("Studio Mac");
    expect(screen.getByText(/^Not all of it could be loaded/)).toHaveTextContent("vpn-svc does not answer");
    expect(screen.queryByText("Customers of the VPN this month")).toBeNull();
  });

  it("finds a computer by what it does", async () => {
    answers["/network"] = { customers: [], machines: Array.from({ length: 14 }, (_, i) => ({ id: `${40 + i}111111-0000-4000-8000-000000000001`, region: "it-milan", status: "active", online: true, since: past(9), open: 0, connections_24h: 0 })) };
    render(<Network />);
    expect(await screen.findAllByTestId("computer")).toHaveLength(12);
    fireEvent.click(screen.getByRole("button", { name: "Show all 15" }));
    expect(screen.getAllByTestId("computer")).toHaveLength(15);
    fireEvent.change(screen.getByLabelText("A part of the name, place, number or work"), { target: { value: "voice" } });
    expect(screen.getAllByTestId("computer").map((r) => cells(r)[0])).toEqual(["Studio Mac"]);
  });
});

it("says where and why somebody did not get the VPN", async () => {
  render(<Network />);
  expect((await screen.findAllByTestId("refusal")).map(cells)).toEqual([
    ["a place that we do not have", "the free share of the month was used up", "7"],
    ["Italy, Milan", "no computer was there", "5"],
  ]);
  expect(screen.getByRole("img", { name: /^Asked for the VPN and did not get it/ })).toBeInTheDocument();
});

describe("many new numbers from one network", () => {
  const TITLE = "Many new numbers from one network";

  it("names the network, and the code of a month or those that nobody can tell only as what they are", async () => {
    answers["/network/used-up"] = {
      networks: [
        { of: "unknown", came: 6_000, turned_away: 0, since: past(600), last: past(0) },
        { of: "network", network: "203.0.113.7", came: 1_240, turned_away: 3_417, since: past(1_500), last: past(6) },
        { of: "month", came: 20, turned_away: 1, since: past(120), last: past(60) },
      ],
      more: true,
    };
    render(<Network />);
    expect((await screen.findAllByTestId("many-new")).map(cells)).toEqual([
      ["All whose network nobody can tell", "10 hours ago", "just now", "6,000", "0", "–"],
      ["203.0.113.7", "25 hours ago", "6 minutes ago", "1,240", "3,417", "–"],
      ["The code of a month", "2 hours ago", "1 hour ago", "20", "1", "–"],
    ]);
    expect(screen.getByText("There are more. These have the most.")).toBeInTheDocument();
  });

  it("says so when there is none, and looks again only when somebody asks, for a look at an address is written down", async () => {
    render(<Network />);
    expect(await screen.findByText("No network has brought so many.")).toBeInTheDocument();
    const looks = () => asked.filter((url) => url.endsWith("/network/used-up")).length;
    expect(looks()).toBe(1);
    const section = screen.getByRole("heading", { name: TITLE }).closest("section")!;
    fireEvent.click(within(section).getByRole("button", { name: "Look again" }));
    await waitFor(() => expect(looks()).toBe(2));
  });

  it("does not say that there is none while vpn-svc does not say", async () => {
    delete answers["/network/used-up"];
    render(<Network />);
    expect(await screen.findByText(/^The networks could not be loaded/)).toHaveTextContent("vpn-svc does not answer");
    expect(screen.queryByText("No network has brought so many.")).toBeNull();
  });

  const many = (network: string) => ({ of: "network", network, came: 1_240, turned_away: 3, since: past(1_500), last: past(6) });
  const stop = (network: string, more = {}) => ({ network, why: "many_new", stopped_at: past(3), until: null, ...more });

  it("stops the new free numbers of one that stands there, and says so", async () => {
    answers["/network/used-up"] = { networks: [many("203.0.113.7"), { ...many(""), of: "unknown", network: undefined }], more: false, stops: [] };
    answers["/network/stops"] = { stopped: true };
    render(<Network />);
    fireEvent.click(await screen.findByRole("button", { name: "Stop new free numbers from 203.0.113.7" }));
    const sheet = within(screen.getByRole("dialog", { name: "Stop new free numbers?" }));
    expect(sheet.getByText(/Every number that exists goes on, and so does whoever has an account or a paid month/)).toBeInTheDocument();
    expect(sheet.queryByLabelText("The address of the network")).toBeNull();
    fireEvent.click(sheet.getByLabelText("A week"));
    fireEvent.click(sheet.getByLabelText("Misuse was reported from it"));
    answers["/network/used-up"] = { networks: [many("203.0.113.7")], more: false, stops: [stop("203.0.113.7", { why: "misuse" })] };
    fireEvent.click(sheet.getByRole("button", { name: "Stop them" }));
    expect(await screen.findByText("No new free numbers come from 203.0.113.7 now.")).toBeInTheDocument();
    expect(put).toEqual([[expect.stringMatching(/\/network\/stops$/), { network: "203.0.113.7", stopped: true, for: "week", why: "misuse" }]]);
    expect(cells(await screen.findByTestId("stopped-network"))).toEqual(["203.0.113.7", "3 minutes ago", "somebody lifts it", "Misuse was reported from it", "Let them come"]);
    expect(cells(screen.getByTestId("many-new")).at(-1)).toBe("stopped");
    expect(screen.queryByRole("dialog")).toBeNull();
  });

  it("stops another one by its address, and asks for it first", async () => {
    answers["/network/used-up"] = { networks: [], more: false, stops: [] };
    render(<Network />);
    fireEvent.click(await screen.findByRole("button", { name: "Stop another network" }));
    const sheet = within(screen.getByRole("dialog"));
    fireEvent.click(sheet.getByLabelText("Until somebody lifts it"));
    fireEvent.click(sheet.getByLabelText("A trial of our own"));
    fireEvent.click(sheet.getByRole("button", { name: "Stop them" }));
    expect(sheet.getByText("Write the address first.")).toBeInTheDocument();
    expect(put).toEqual([]);
    fireEvent.change(sheet.getByLabelText("The address of the network"), { target: { value: " 2001:db8:1:2::5 " } });
    fireEvent.click(sheet.getByRole("button", { name: "Stop them" }));
    await waitFor(() => expect(put.map(([, body]) => body)).toEqual([{ network: "2001:db8:1:2::5", stopped: true, for: "until_lifted", why: "trial" }]));
    // vpn-svc did not do it, so the question stays.
    await waitFor(() => expect(sheet.getByRole("button", { name: "Stop them" })).toBeEnabled());
    expect(screen.getByRole("dialog")).toBeInTheDocument();
  });

  it("lifts one, also when nothing is counted any more", async () => {
    answers["/network/used-up"] = { networks: [], more: false, stops: [stop("2001:db8:1:2::/64", { until: "2027-01-09T08:00:00Z" })] };
    answers["/network/stops"] = { stopped: false };
    render(<Network />);
    expect(cells(await screen.findByTestId("stopped-network"))[2]).toMatch(/Jan 2027/);
    answers["/network/used-up"] = { networks: [], more: false, stops: [] };
    fireEvent.click(screen.getByRole("button", { name: "Let new free numbers come from 2001:db8:1:2::/64 again" }));
    expect(await screen.findByText("New free numbers can come from 2001:db8:1:2::/64 again.")).toBeInTheDocument();
    expect(put.map(([, body]) => body)).toEqual([{ network: "2001:db8:1:2::/64", stopped: false }]);
    await waitFor(() => expect(screen.queryByTestId("stopped-network")).toBeNull());
  });
});

describe("one of them", () => {
  it("says that it is forgotten whose an old connection was", async () => {
    const { connections } = answers["/network/connections"] as { connections: { customer?: string }[] };
    delete connections[1]!.customer;
    render(<OneComputer id={MILAN} />);
    const lines = await screen.findAllByTestId("connection");
    expect(cells(lines[1]!)[0]).toBe("Forgotten");
  });

  it("says of a computer whose it is, and asks only for what was on it", async () => {
    render(<OneComputer id={STUDIO} />);
    expect(await screen.findByRole("heading", { level: 1, name: "Studio Mac" })).toBeInTheDocument();
    await waitFor(() => expect(fact("Belongs to")).toHaveTextContent("sam@example.com"));
    expect(fact("Orders in 30 days")).toHaveTextContent("7, for 1 h 10 min");
    expect(asked).toContain(`/api/v1/admin/network/connections?machine=${STUDIO}`);
    expect(asked).toContain(`/api/v1/admin/work/orders?machine=${STUDIO}`);
    expect(screen.queryByRole("columnheader", { name: "Computer" })).toBeNull();
  });

  it("shows a customer that is only a number, and one that has an account", async () => {
    render(<OneCustomer id={PHONE} />);
    expect(await screen.findByText(/Has no account here/)).toBeInTheDocument();
    expect(await screen.findByText("Went through this month")).toBeInTheDocument();
    expect(fact("Went through this month")).toHaveTextContent("not measured");
    cleanup();
    render(<OneCustomer id={WORKSPACE} />);
    expect(await screen.findByRole("heading", { level: 1, name: "sam@example.com" })).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Balance and computers" })).toHaveAttribute("href", `/people/person?u=${SAM}&b=${WORKSPACE}`);
  });
});

describe("a customer whose VPN we stop", () => {
  const stop = `/vpn/customers/${PHONE}/stop`;

  it("is a phone without an account, and hears why", async () => {
    answers[stop] = { stopped: false };
    render(<OneCustomer id={PHONE} />);
    fireEvent.click(await screen.findByRole("button", { name: "Stop the VPN" }));
    expect(screen.getByTestId("whom")).toHaveTextContent("It stops this number only: no account is known for it.");
    expect(screen.getByRole("dialog")).toHaveTextContent("on another phone, or in the app without their account they are somebody new");
    fireEvent.click(screen.getByRole("button", { name: "Stop it" }));
    expect(put).toEqual([]);
    fireEvent.change(screen.getByLabelText("What the customer reads"), { target: { value: "It sent spam" } });
    fireEvent.click(screen.getByRole("button", { name: "Stop it" }));
    await waitFor(() => expect(put).toEqual([[`/api/v1/admin${stop}`, { stopped: true, reason: "It sent spam" }]]));
    expect(await screen.findByText("The VPN of the customer is stopped. They read why.")).toBeInTheDocument();
    cleanup();
    answers[stop] = { stopped: true, reason: "It sent spam", stopped_at: past(1) };
    render(<OneCustomer id={PHONE} />);
    expect(await screen.findByText("VPN stopped by us")).toBeInTheDocument();
    expect(fact("Why")).toHaveTextContent("It sent spam.");
    expect(screen.getByRole("button", { name: "Let the VPN go on" })).toBeInTheDocument();
  });

  it("has the stops before this one, with who, when and why", async () => {
    const stopped = { reason: "It sent spam", stopped_at: past(600), stopped_by: SAM, ended_at: past(60), ended_by: PHONE };
    answers[stop] = { stopped: false, earlier: [stopped] };
    render(<OneCustomer id={PHONE} />);
    await screen.findByText("VPN stopped before");
    expect(fact("VPN stopped before")).toHaveTextContent(/^.+, by sam@example\.com, until .+, by a person, 61111111: “It sent spam”$/);
    expect(screen.queryByText("VPN stopped by us")).toBeNull();
  });

  // The list of accounts ends somewhere. Then a stop can reach less than all, and nobody may read that it was all.
  it("says when there may be numbers that this page does not see", async () => {
    answers["/people/accounts"] = { accounts: [], more: true };
    for (const [number, says] of [
      [WORKSPACE, /^It stops only this number, 51111111\. Their account is not on this page, so they may have others that go on\.$/],
      [PHONE.replace("-4", "-5"), /^It stops this number only: no account is known for it\.$/],
    ] as const) {
      answers[`/vpn/customers/${number}/stop`] = { stopped: false };
      render(<OneCustomer id={number} />);
      fireEvent.click(await screen.findByRole("button", { name: "Stop the VPN" }));
      expect(screen.getByTestId("whom")).toHaveTextContent(says);
      cleanup();
    }
  });

  it("says before and after the lift when it may not be whole", async () => {
    answers["/people/accounts"] = { accounts: [], more: true };
    answers[`/vpn/customers/${WORKSPACE}/stop`] = { stopped: true, reason: "It sent spam", stopped_at: past(60) };
    render(<OneCustomer id={WORKSPACE} />);
    fireEvent.click(await screen.findByRole("button", { name: "Let the VPN go on" }));
    expect(screen.getByTestId("whom")).toHaveTextContent("It lets only this number, 51111111, go on. Their account is not on this page, so others of theirs can still be stopped.");
    fireEvent.click(screen.getByRole("button", { name: "Let it go on" }));
    expect(await screen.findByText("The VPN of this number goes on. Other numbers of theirs can still be stopped.")).toBeInTheDocument();
  });

  it("is not shown as free while vpn-svc does not say", async () => {
    render(<OneCustomer id={PHONE} />);
    expect(await screen.findByText(/Not all of it could be loaded: vpn-svc does not answer/)).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /VPN/ })).toBeNull();
  });
});

describe("a computer that we stop", () => {
  const press = (name: string) => fireEvent.click(screen.getByRole("button", { name }));
  const inSheet = (name: string) => fireEvent.click(within(screen.getByRole("dialog")).getByRole("button", { name }));
  const write = (value: string) => fireEvent.change(screen.getByLabelText("What its owner reads"), { target: { value } });
  const studio = (more: object) => Object.assign((answers["/programs"] as { machines: object[] }).machines[0]!, more);

  it("is stopped with a reason, and says since when and why", async () => {
    answers[`/providers/${STUDIO}/stop`] = { stopped: true, before: false };
    render(<OneComputer id={STUDIO} />);
    await screen.findByRole("button", { name: "Stop this computer" });
    press("Stop this computer");
    // The stop lies on the key of the computer, and whoever deletes the folder of the program gets a new one.
    expect(screen.getByRole("dialog")).toHaveTextContent("It stays stopped when its owner takes it out and adds it again. But when they first delete all that ioGrid has on it, it comes back as a new computer, and that one is not stopped. If it has the same name or the same internet address as this one, the page Network says so.");
    expect(screen.getByRole("dialog")).toHaveTextContent("A build that runs there is finished, a phone in the browser stays until its user closes it, and a program without an end leaves at once.");
    inSheet("Stop it");
    expect(screen.getByRole("alert")).toHaveTextContent("Write a reason first.");
    expect(put).toEqual([]);
    write(" It gives wrong answers ");
    inSheet("Stop it");
    await waitFor(() => expect(put).toEqual([[`/api/v1/admin/providers/${STUDIO}/stop`, { stopped: true, reason: "It gives wrong answers" }]]));
    studio({ stopped_at: past(1), stopped_why: "It gives wrong answers" });
    expect(await screen.findByText("Studio Mac is stopped and gets nothing new. Its owner reads why.")).toBeInTheDocument();
  });

  it("works again, and the list says which one is stopped", async () => {
    studio({ stopped_at: past(60), stopped_why: "It gives wrong answers" });
    answers[`/providers/${STUDIO}/stop`] = { stopped: false, before: true };
    render(<Network />);
    expect((await screen.findAllByTestId("computer")).map((r) => cells(r)[3])).toContain("stopped by us");
    cleanup();
    render(<OneComputer id={STUDIO} />);
    expect(await screen.findByText(/It is there now\. We have stopped it: it gets nothing new\.$/)).toBeInTheDocument();
    expect(fact("Why")).toHaveTextContent("It gives wrong answers.");
    expect(screen.getByText("Stopped by us")).toBeInTheDocument();
    press("Let it work again");
    write("Its owner has repaired it");
    inSheet("Let it work again");
    await waitFor(() => expect(put).toEqual([[`/api/v1/admin/providers/${STUDIO}/stop`, { stopped: false, reason: "Its owner has repaired it" }]]));
  });

  it("is seen when it comes back as a new one", async () => {
    render(<Network />);
    await screen.findAllByTestId("computer");
    expect(screen.queryByTestId("like-stopped")).toBeNull();
    cleanup();
    studio({ like_stopped: { provider_id: MILAN, name: "Old Mac", stopped_at: past(60), stopped_why: "It gives wrong answers", same_name: false, same_address: true } });
    render(<Network />);
    expect(await screen.findByTestId("like-stopped")).toHaveTextContent("Studio Mac may be a computer that we have stopped. Its page says why.");
    cleanup();
    render(<OneComputer id={STUDIO} />);
    await screen.findByText("May be one that we stopped");
    expect(fact("May be one that we stopped")).toHaveTextContent(/^Old Mac, stopped .+\. It has the same owner and the same internet address\. We wrote then: It gives wrong answers\.$/);
    expect(screen.getByRole("link", { name: "Old Mac" })).toHaveAttribute("href", `/network/computer/${MILAN}`);
  });

  it("is not stopped a second time when somebody else was faster", async () => {
    render(<OneComputer id={STUDIO} />);
    await screen.findByRole("button", { name: "Stop this computer" });
    press("Stop this computer");
    write("It is slow");
    studio({ stopped_at: past(0), stopped_why: "another reason" });
    inSheet("Stop it");
    expect(await screen.findByText("Studio Mac is stopped: somebody has done it already.")).toBeInTheDocument();
    expect(put).toEqual([]);
  });

  it("has no button for one that no service names", async () => {
    render(<OneComputer id={MILAN} />);
    expect(await screen.findByRole("heading", { level: 1, name: "Computer 11111111" })).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Stop this computer" })).toBeNull();
  });
});

describe("the days", () => {
  const now = Date.parse("2026-12-30T21:00:00Z");
  it("leaves no day out, and adds up the regions of one day", () => {
    const all = everyDay([{ day: "2026-12-30T00:00:00Z", value: 2 }, { day: "2026-12-30T00:00:00Z", value: 3 }, { day: "2026-12-28T00:00:00Z", value: 1 }], now, 3);
    expect(all.map((d) => d.value)).toEqual([1, 0, 5]);
  });

  it("says the number of a day under the arrow keys, and has them all in a table", () => {
    render(<Days title="Orders" days={[{ day: "2026-12-29T00:00:00Z", value: 4 }]} words={String} now={now} length={3} />);
    const bars = screen.getByRole("img");
    expect(bars).toHaveAccessibleName("Orders, one bar for each of the last 3 days. The most on one day: 4.");
    expect(screen.getByText("4 in 3 days")).toBeInTheDocument();
    fireEvent.keyDown(bars, { key: "ArrowLeft" });
    fireEvent.keyDown(bars, { key: "ArrowLeft" });
    expect(screen.getByText("29 Dec: 4")).toBeInTheDocument();
    expect(screen.getAllByRole("row", { hidden: true })).toHaveLength(4);
  });
});

describe("the log", () => {
  it("says who did what and to whom, and goes back in time", async () => {
    render(<Log />);
    const row = (await screen.findAllByTestId("act"))[0]!;
    expect(cells(row).slice(1)).toEqual(["sam@example.com", "Looked at VPN connections", "Computer 11111111", "–", "–", "Done"]);
    answers["/acts"] = { acts: [{ id: 4, at: past(99), by: SAM, act: "POST /credit/grants", said: { workspace_id: WORKSPACE, amount: "5000000000" }, status: 403 }], more: false };
    fireEvent.click(screen.getByRole("button", { name: "Show older ones" }));
    await waitFor(() => expect(screen.getAllByTestId("act")).toHaveLength(2));
    expect(asked.at(-1)).toBe("/api/v1/admin/acts?before=9");
    expect(cells(screen.getAllByTestId("act")[1]!).slice(1)).toEqual(["a person, 41111111", "Gave GRID", "Customer 51111111", "amount: 5 GRID", "–", "Refused (403)"]);
    expect(screen.queryByRole("button", { name: "Show older ones" })).toBeNull();
  });

  it.each([
    [{ before: { held: false }, after: { held: true } }, "stopped: no, then yes"],
    [{ before: { available: "5000000000" }, after: { available: "8000000000" } }, "balance: 5 GRID, then 8 GRID"],
    [{ before: { frozen: true } }, "stopped: yes"],
    [{ after: { trusted: false } }, "may work with private apps: now no"],
    [{ act: `PUT /vpn/customers/${WORKSPACE}/stop`, before: { stopped: false }, after: { stopped: true } }, "stopped: no, then yes"],
    [{}, ""],
  ])("says how it stood and how it stands: %j", (act, words) => expect(change({ act: "", ...act })).toBe(words));

  it("says which part of the network somebody looked at", () => {
    expect(["GET /network", "GET /network/connections", "GET /network/used-up"].map(actWords)).toEqual([
      "Looked at the network",
      "Looked at VPN connections",
      "Looked at the networks that bring many new numbers",
    ]);
  });

  it("says that new free numbers of a network were stopped, for how long and why, and keeps no address", async () => {
    answers["/acts"] = { acts: [{ id: 5, at: past(9), by: SAM, act: "PUT /network/stops", said: { network: "(not kept)", stopped: true, for: "until_lifted", why: "many_new" }, status: 200 }], more: false };
    render(<Log />);
    expect(cells(await screen.findByTestId("act")).slice(2, 5)).toEqual([
      "Stopped new free numbers from a network, or let them come again", "–", "network: not kept here, stopped: yes, for: until lifted, why: many new",
    ]);
  });

  it("names the person whose data was asked for", async () => {
    answers["/acts"] = { acts: [{ id: 4, at: past(9), by: SAM, act: `POST /people/${WORKSPACE}/requests/${MILAN}/erase`, said: { gives_up: "0" }, status: 201, before: { state: "open" }, after: { state: "set" } }], more: false };
    render(<Log />);
    const row = (await screen.findAllByTestId("act"))[0]!;
    expect(cells(row).slice(2)).toEqual(["Set the account of a person to be deleted", "Person 51111111", "gives up: 0", "the request is: open, then set", "Done"]);
    expect(within(row).getByRole("link", { name: "Person 51111111" })).toHaveAttribute("href", `/people/person?u=${WORKSPACE}`);
    expect(["GET /requests", `GET /people/${WORKSPACE}/requests`, `POST /people/${WORKSPACE}/requests`, `POST /people/${WORKSPACE}/requests/${MILAN}/file`, `POST /people/${WORKSPACE}/requests/${MILAN}/keep`, `POST /people/${WORKSPACE}/requests/${MILAN}/end`].map(actWords)).toEqual([
      "Looked at the requests about personal data",
      "Looked at what a person asked about their data",
      "Wrote down a request about personal data",
      "Made the file with the data of a person",
      "Took back that an account is to be deleted",
      "Ended a request about personal data",
    ]);
  });

  it("says what was done about a report of misuse, and to whom", () => {
    const acts = ["GET /misuse open=yes", `GET /misuse/${SAM}`, `GET /misuse/${SAM}/exit`, "POST /misuse", `POST /misuse/${SAM}/computers/${MILAN}/stop`, `POST /misuse/${SAM}/customers/${WORKSPACE}/stop`, `POST /misuse/${SAM}/vpn/${PHONE}/stop`, `PUT /vpn/customers/${PHONE}/stop`, `POST /misuse/${SAM}/end`, `POST /misuse/${SAM}/forget`];
    expect(acts.map((act) => [actWords(act), whom({ act })?.name])).toEqual([
      ["Looked at the reports of misuse", undefined],
      ["Looked at a report of misuse", "Report 41111111"],
      ["Looked up who had the exit of a report of misuse", "Report 41111111"],
      ["Wrote down a report of misuse", undefined],
      ["Stopped a computer because of a report", "Computer 11111111"],
      ["Stopped a balance because of a report", "Customer 51111111"],
      ["Stopped the VPN of a customer because of a report", `Customer ${PHONE.slice(0, 8)}`],
      ["Stopped the VPN of a customer, or let it go on", `Customer ${PHONE.slice(0, 8)}`],
      ["Ended a report of misuse", "Report 41111111"],
      ["Forgot who told us of a misuse", "Report 41111111"],
    ]);
  });

  it("shows an act that has no words yet as it was called", () => {
    expect(actWords("POST /something/new")).toBe("POST /something/new");
  });
});

it.each([
  ["it-milan", "Italy, Milan"],
  ["us-north-virginia", "United States, North Virginia"],
  ["sg-singapore", "Singapore"],
  ["eu-1", "eu-1"],
  ["", ""],
])("calls %s %s", (region, name) => expect(placeName(region)).toBe(name));

