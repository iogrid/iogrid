/** Somebody tells us that ioGrid was misused: from the mail to the decision. */
import "@testing-library/jest-dom/vitest";

import { cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { toast } from "sonner";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { AllMisuse, exitOf } from "@/components/network/all-misuse";
import type { Account, Connection, WorkOrder } from "@/components/network/data";
import { canSay, type Exit, type ExitComputer, type Misuse, openWords, standingOf, usersOf } from "@/components/network/misuse";
import { OneMisuse } from "@/components/network/one-misuse";
import * as api from "@/lib/api";
import type { ApiClient } from "@/lib/api";

const push = vi.hoisted(() => vi.fn());
vi.mock("next/navigation", () => ({ useRouter: () => ({ push }) }));
// A press that comes at once is taken: nobody waits a second here (lib/use-settled.ts).
vi.mock("@/lib/use-settled", () => ({ useSettled: () => true }));

const id = (n: number) => `${n}1111111-0000-4000-8000-000000000001`;
const [REPORT, STUDIO, SAM, HOME, WORK, PHONE] = [1, 2, 3, 4, 5, 6].map(id) as [string, string, string, string, string, string];
const at = (hour: number, minute = 0) => new Date(Date.UTC(2026, 11, 30, hour, minute)).toISOString();
const SAMS: Account = { user: SAM, mail: "sam@example.com", since: at(0), workspaces: [HOME, WORK] };

const report = (more: Partial<Misuse> = {}): Misuse => ({
  id: REPORT,
  arrived_on: "2026-12-31",
  happened_at: at(12),
  address: "203.0.113.9",
  port: 443,
  mail: "teller@example.org",
  says: "Somebody tried many passwords.",
  noted_at: "2026-12-31T08:00:00Z",
  did: [],
  steps: [{ at: "2026-12-31T08:00:00Z", who: "admin@example.org", what: "came", note: "" }],
  ...more,
});
const vpn = (customer: string | undefined, from: number, to?: number): Connection => ({ id: id(9), customer, machine: STUDIO, region: "it-milan", began: at(12, from), ended: to === undefined ? undefined : at(12, to), open: to === undefined });
const order = (customer: string, kind: string, from: number, to?: number): WorkOrder => ({ id: id(8), customer, machine: STUDIO, kind, status: "running", computers: 1, ordered: at(12, from), began: at(12, from), ended: to === undefined ? undefined : at(12, to) });
const computer = (more: Partial<ExitComputer> = {}): ExitComputer => ({ provider_id: STUDIO, address: "203.0.113.9", since: at(3), last_seen: at(13), removed: false, connections: [], orders: [], more: false, ...more });
const exit = (...computers: ExitComputer[]): Exit => ({ from: at(11), to: at(13), forgotten: false, computers, more: false });

let answers: Record<string, unknown>;
const get = vi.fn();
const post = vi.fn();
beforeEach(() => {
  answers = {
    "/misuse?open=yes": { reports: [] },
    "/misuse": { reports: [], more: false },
    [`/misuse/${REPORT}`]: report(),
    [`/misuse/${REPORT}/exit`]: exit(computer({ connections: [vpn(SAM, 0, 9), vpn(PHONE, 5)], orders: [order(HOME, "bandwidth", 4)] })),
    "/people/accounts": { accounts: [SAMS], more: false },
    "/network": { machines: [], customers: [] },
    "/work/offers": { offers: [] },
    "/programs": { machines: [{ provider_id: STUDIO, name: "Studio Mac" }] },
  };
  get.mockImplementation(async (path: string) => {
    const answer = answers[path.replace("/api/v1/admin", "")];
    if (!answer) throw new Error("it does not answer");
    return answer;
  });
  post.mockImplementation(async (path: string) => (path.endsWith("/providers/list") ? { providers: [] } : path.endsWith("/misuse") ? { id: REPORT } : undefined));
  vi.spyOn(api, "browserApi").mockReturnValue({ get, post } as unknown as ApiClient);
  vi.spyOn(toast, "error");
});
afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
  for (const f of [get, post, push]) f.mockReset();
});
const press = (name: string | RegExp) => fireEvent.click(screen.getByRole("button", { name }));
const write = (label: string, value: string) => fireEvent.change(screen.getByLabelText(label), { target: { value } });
const sent = () => post.mock.calls.filter(([path]) => String(path).includes("/misuse")).map(([path, body]) => [String(path).replace("/api/v1/admin/misuse", ""), body]);

describe("how a report stands", () => {
  it("says how long the first one is open", () => {
    const now = Date.parse("2027-01-02T09:00:00Z");
    expect(openWords([], now)).toBe("No report is open");
    expect(openWords([report({ arrived_on: "2027-01-02" })], now)).toBe("1 report is open, it came today");
    expect(openWords([report({ arrived_on: "2027-01-01" }), report()], now)).toBe("2 reports are open, the first came 2 days ago");
  });
  it.each([
    [{}, "It is open."],
    [{ did: ["computer"] }, "We stopped a computer. It is open."],
    [{ did: ["vpn", "vpn", "customer"] }, "We stopped a customer. It is open."],
    [{ did: ["computer", "customer", "answered"], ended_at: "2027-01-02T09:00:00Z", ended_how: "answered" }, "We stopped a computer and a customer. Answered on 2 Jan 2027."],
    [{ did: ["nothing"], ended_at: "2027-01-02T09:00:00Z", ended_how: "nothing" }, "Ended on 2 Jan 2027: nothing had to be done."],
  ] as [Partial<Misuse>, string][])("%j", (more, words) => expect(standingOf(report(more))).toBe(words));
});

describe("who used the computer, and what that says", () => {
  it("counts a person once, whom the VPN names by the account and an order by the workspace", () => {
    const users = usersOf({ connections: [vpn(SAM, 5, 9), vpn(SAM, 2, 20)], orders: [order(WORK, "ios_build", 3, 8)] }, [SAMS]);
    expect(users).toHaveLength(1);
    expect(users[0]).toMatchObject({ workspaces: [HOME, WORK], used: [{ what: "vpn", times: 2, first: at(12, 2), last: at(12, 20), open: false }, { what: "ios_build", times: 1 }] });
  });

  it("says of a proxy connection that it is open only when it was seen to begin", () => {
    const open = (o: WorkOrder) => usersOf({ connections: [], orders: [o] })[0]!.used[0]!.open;
    expect(open(order(WORK, "bandwidth", 3))).toBe(true);
    expect(open(order(WORK, "bandwidth", 3, 8))).toBe(false);
    expect(open({ ...order(WORK, "bandwidth", 3), began: undefined })).toBe(false);
  });

  const said = (e: Exit) => canSay(e, usersOf({ connections: e.computers.flatMap((c) => c.connections), orders: e.computers.flatMap((c) => c.orders) }, [SAMS])).join(" ");
  it("never names one of several", () => {
    expect(said(exit(computer({ connections: [vpn(SAM, 1, 2), vpn(PHONE, 1, 2)] })))).toContain("2 customers used it at that time. Nobody can say which of them it was.");
    expect(said(exit(computer({ connections: [vpn(SAM, 1, 2)], more: true })))).toContain("At least 1 customer used it at that time. Nobody can say");
  });
  // Before the end of a proxy connection was written down, one of more than an hour is not in the answer.
  it("does not point at the only one who is known when others can be missing", () => {
    const unsure = (e: Exit) => said({ ...e, proxy_unsure: true });
    const one = unsure(exit(computer({ connections: [vpn(SAM, 1, 2)] })));
    expect(one).toContain("At least 1 customer used it at that time. Nobody can say");
    expect(one).toContain("for more than an hour can be missing here");
    expect(one).not.toContain("points at them");
    expect(unsure(exit(computer()))).toContain("No customer is written down for that time. For all or a part of that time");
    expect(said(exit(computer()))).not.toContain("missing here");
    expect(said({ ...exit(computer({ connections: [vpn(undefined, 1, 2)] })), forgotten: true, proxy_unsure: true })).not.toContain("missing here");
  });
  it("says that one alone is no proof, and that a home has one address", () => {
    const words = said(exit(computer({ connections: [vpn(SAM, 1, 2)] }), computer({ provider_id: id(7) })));
    expect(words).toContain("proves nothing");
    expect(words).toContain("one address for all of its computers");
    expect(words).toContain("We do not keep what anybody visits");
  });
  it("says what is forgotten, and does not say that nobody was there", () => {
    expect(said({ ...exit(computer({ connections: [vpn(undefined, 1, 2)] })), forgotten: true })).toContain("is forgotten by then");
    expect(said({ ...exit(), forgotten: true })).toContain("is forgotten by then");
    expect(said(exit())).toContain("as far as it is written down");
  });
});

it.each([
  ["203.0.113.9", { address: "203.0.113.9" }],
  [" 203.0.113.9:51820 ", { address: "203.0.113.9", port: "51820" }],
  ["[2001:db8::7]:443", { address: "2001:db8::7", port: "443" }],
  ["2001:db8::7", { address: "2001:db8::7" }],
  ["", { address: undefined }],
])("reads the exit out of %j", (text, is) => expect(exitOf(text)).toEqual(is));

describe("the list", () => {
  it("has the open ones on top, and the ended ones below", async () => {
    answers["/misuse?open=yes"] = { reports: [report({ says: undefined })] };
    answers["/misuse"] = { reports: [report({ says: undefined }), report({ id: id(7), mail: undefined, ended_at: at(20), ended_how: "nothing", did: ["nothing"] })], more: false };
    render(<AllMisuse />);
    expect(await within(await screen.findByRole("region", { name: "Open" })).findByText("From teller@example.org")).toBeInTheDocument();
    const ended = within(await screen.findByRole("region", { name: "Ended" }));
    expect(ended.getByText("Report of 31 Dec 2026")).toBeInTheDocument();
    expect(ended.getAllByRole("link")).toHaveLength(1);
    expect(ended.getByRole("link")).toHaveAttribute("href", `/network/misuse/${id(7)}`);
  });

  it("writes one down with what is there, and leads to it", async () => {
    render(<AllMisuse />);
    press("Write one down");
    press("Write it down");
    expect(await screen.findByText("Say about when it was.")).toBeInTheDocument();
    expect(screen.getByText(/Write down the exit or the order/)).toBeInTheDocument();
    expect(sent()).toEqual([]);
    write("It came on", "2026-12-31");
    write("It happened about", "2026-12-30T12:00");
    write("The exit that they saw", "203.0.113.9:443");
    write("What they say", " Somebody tried many passwords. ");
    press("Write it down");
    await waitFor(() => expect(push).toHaveBeenCalledWith(`/network/misuse/${REPORT}`));
    const body = sent()[0]![1];
    expect(JSON.parse(JSON.stringify(body))).toEqual({ arrived: "2026-12-31", happened: new Date("2026-12-30T12:00").toISOString(), address: "203.0.113.9", port: 443, says: "Somebody tried many passwords." });
  });
});

describe("one report", () => {
  it("shows the computer and who was on it, and stops the computer for its reason", async () => {
    render(<OneMisuse id={REPORT} />);
    const box = within(await screen.findByTestId("exit"));
    expect(box.getByRole("link", { name: "Studio Mac" })).toHaveAttribute("href", `/network/computer/${STUDIO}`);
    expect(box.getByText(/^1 VPN connection, .*; 1 proxy connection, /)).toBeInTheDocument();
    expect(box.getByText(/No account is known here for this number/)).toBeInTheDocument();
    expect(screen.getByText("2 customers used it at that time. Nobody can say which of them it was.")).toBeInTheDocument();
    press("Stop the computer Studio Mac");
    press("Stop it");
    expect(await screen.findByText("Write it down first.")).toBeInTheDocument();
    expect(sent()).toEqual([]);
    write("What its owner reads", "Somebody misused the address of this computer.");
    press("Stop it");
    expect(await screen.findByText("Studio Mac is stopped and gets nothing new. Its owner reads why.")).toBeInTheDocument();
    expect(sent()).toEqual([[`/${REPORT}/computers/${STUDIO}/stop`, { reason: "Somebody misused the address of this computer." }]]);
  });

  it("stops every balance of a customer, and says how far it came", async () => {
    render(<OneMisuse id={REPORT} />);
    await screen.findByTestId("exit");
    press("Stop the balance sam@example.com");
    write("Why", "Tried passwords of others.");
    post.mockResolvedValueOnce(undefined).mockRejectedValueOnce(new Error("billing-svc does not answer"));
    press("Stop it");
    await waitFor(() => expect(toast.error).toHaveBeenCalledWith("Only 1 of 2 balances are stopped for certain. Try it again: billing-svc does not answer"));
    press("Stop it");
    expect(await screen.findByText("The balances of the customer are stopped. Nothing new starts from them.")).toBeInTheDocument();
    expect(sent().map(([path]) => path)).toEqual([HOME, WORK, HOME, WORK].map((w) => `/${REPORT}/customers/${w}/stop`));
  });

  it("stops the VPN of a customer by every number of theirs, also of a phone without an account", async () => {
    render(<OneMisuse id={REPORT} />);
    await screen.findByTestId("exit");
    press("Stop the VPN sam@example.com");
    expect(screen.getByTestId("whom")).toHaveTextContent(
      `It stops all that this person has: their account and their 2 workspaces ${HOME.slice(0, 8)} and ${WORK.slice(0, 8)}. Whoever else works there loses the VPN there too.`,
    );
    expect(screen.getByRole("dialog")).toHaveTextContent("Their open connections end within two minutes and no new one starts");
    press("Stop it");
    expect(sent()).toEqual([]);
    write("What the customer reads", "Somebody tried passwords of others with it.");
    post.mockResolvedValueOnce(undefined).mockRejectedValueOnce(new Error("vpn-svc does not answer"));
    press("Stop it");
    await waitFor(() => expect(toast.error).toHaveBeenCalledWith("Only 1 of 3 numbers of this customer are changed for certain. Try it again: vpn-svc does not answer"));
    press("Stop it");
    expect(await screen.findByText("The VPN of the customer is stopped. They read why.")).toBeInTheDocument();
    expect(sent().map(([path]) => path)).toEqual([SAM, HOME, SAM, HOME, WORK].map((w) => `/${REPORT}/vpn/${w}/stop`));
    expect(sent()[0]![1]).toEqual({ reason: "Somebody tried passwords of others with it." });

    expect(screen.queryByRole("button", { name: `Stop the balance Customer ${PHONE.slice(0, 8)}` })).toBeNull();
    press(`Stop the VPN Customer ${PHONE.slice(0, 8)}`);
    write("What the customer reads", "Somebody sent spam with it.");
    press("Stop it");
    await waitFor(() => expect(sent().at(-1)).toEqual([`/${REPORT}/vpn/${PHONE}/stop`, { reason: "Somebody sent spam with it." }]));
  });

  it("says that it may have been a member, and leads to the one who ordered", async () => {
    answers[`/misuse/${REPORT}/exit`] = exit(computer({ orders: [{ ...order(HOME, "ios_build", 4), person: PHONE }, { ...order(HOME, "ios_build", 5), person: SAM }] }));
    render(<OneMisuse id={REPORT} />);
    await screen.findByTestId("exit");
    press("Stop the VPN sam@example.com");
    expect(screen.getByTestId("whom")).toHaveTextContent("It may have been one of them and not this person");
    expect(screen.getByTestId("whom")).toHaveTextContent(`Something there was ordered by a person, ${PHONE.slice(0, 8)}: on the page of a person`);
    expect(screen.getByRole("link", { name: `a person, ${PHONE.slice(0, 8)}` })).toHaveAttribute("href", `/people/person?u=${PHONE}`);
  });

  it("ends with a sentence, and forgets who told us when they want that", async () => {
    render(<OneMisuse id={REPORT} />);
    expect(await screen.findByRole("link", { name: "Write to them" })).toHaveAttribute("href", "mailto:teller%40example.org");
    press("Forget who told us");
    press("Forget them");
    expect(await screen.findByText("Who told us is forgotten.")).toBeInTheDocument();
    press("It has ended");
    fireEvent.click(screen.getByLabelText("Nothing more has to be done"));
    write("In a few words", "It was never one of ours.");
    press("End it");
    await waitFor(() => expect(sent().at(-1)).toEqual([`/${REPORT}/end`, { how: "nothing", reason: "It was never one of ours." }]));
    expect(sent()[0]).toEqual([`/${REPORT}/forget`, {}]);
  });

  it("cannot be changed after its end, and shows what was done", async () => {
    answers[`/misuse/${REPORT}`] = report({
      mail: undefined, says: undefined, ended_at: at(20), ended_how: "answered", did: ["computer", "answered"],
      steps: [...report().steps!, { at: at(19), who: null, what: "computer", note: "Misused", machine: STUDIO }, { at: at(20), who: "admin@example.org", what: "answered", note: "" }],
    });
    render(<OneMisuse id={REPORT} />);
    await screen.findByTestId("exit");
    expect(screen.queryByRole("button", { name: /^(Stop|It has ended|Forget)/ })).toBeNull();
    expect(screen.getAllByTestId("step").map((s) => s.querySelector("b")!.textContent)).toEqual(["Written down", "Stopped a computer", "Answered"]);
  });

  it("says so when a service did not answer, and names nobody", async () => {
    delete answers[`/misuse/${REPORT}/exit`];
    render(<OneMisuse id={REPORT} />);
    expect(await screen.findByText("It could not be looked up: it does not answer")).toBeInTheDocument();
    expect(screen.queryByTestId("exit")).toBeNull();
    expect(screen.queryByRole("heading", { name: "What we can say" })).toBeNull();
  });
});
