/** Somebody wants to see what we keep about them, or that we erase it: from the day it comes to its end. */
import "@testing-library/jest-dom/vitest";

import { cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { AllRequests, TheirData } from "@/components/people/their-data";
import { type DataRequest, needing, standing, waitWords } from "@/components/people/requests";
import * as api from "@/lib/api";
import { ApiError, type ApiClient } from "@/lib/api";
import * as csv from "@/lib/csv";
import { type DataFile, dataPage } from "@/lib/data-file";

// A press that comes at once is taken: nobody waits a second here (lib/use-settled.ts).
vi.mock("@/lib/use-settled", () => ({ useSettled: () => true }));

const USER = "91111111-0000-4000-8000-000000000001";
const OF = `/api/v1/admin/people/${USER}/requests`;
const id = (n: number) => `${n}2222222-0000-4000-8000-000000000001`;
const request = (n: number, more: Partial<DataRequest> = {}): DataRequest => ({
  id: id(n),
  user: USER,
  mail: "person@example.com",
  wants: "see",
  state: "open",
  arrived_on: "2026-12-20",
  due_on: "2027-01-20",
  noted_at: "2026-12-21T08:00:00Z",
  ended_at: null,
  deleted_at: null,
  held: "",
  files: 0,
  steps: [{ at: "2026-12-21T08:00:00Z", who: "sam@example.com", what: "came", note: "Wrote from the address of the account" }],
  ...more,
});
const FILE: DataFile = {
  person: USER,
  made_at: "2026-12-31T10:00:00Z",
  parts: [
    { from: "identity", name: "users", what: "Your account", rows: [{ email: "person@example.com", since: "2026-12-01T10:00:00Z" }], of: 1 },
    { from: "vpn", name: "vpn_sessions", what: "Your VPN connections", rows: [{ region: "it-milan" }, { region: "<img src=x onerror=alert(1)>" }], of: 700 },
    { from: "billing", name: "invoices", what: "Your invoices", rows: [], of: 0 },
  ],
  not: ["What you have visited: we do not see it."],
};

let requests: DataRequest[];
const get = vi.fn();
const post = vi.fn();
beforeEach(() => {
  requests = [];
  get.mockImplementation(async () => ({ open: requests.filter((r) => !r.ended_at).length, requests }));
  post.mockResolvedValue(undefined);
  vi.spyOn(api, "browserApi").mockReturnValue({ get, post } as unknown as ApiClient);
});
afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
  get.mockReset();
  post.mockReset();
});
const button = (name: string | RegExp) => screen.getByRole("button", { name });
const press = (name: string | RegExp) => fireEvent.click(button(name));
const write = (label: string, value: string) => fireEvent.change(screen.getByLabelText(label), { target: { value } });

describe("how a request stands", () => {
  const now = Date.parse("2027-01-20T23:00:00Z");
  it("says until when, and what is late from the day after", () => {
    expect(standing(request(1), now)).toEqual({ says: "Answer it until 20 Jan 2027." });
    expect(standing(request(1), now + 3_600_000)).toEqual({ says: "The answer was due on 20 Jan 2027.", bad: true });
  });
  it("needs one of us while it is open, or when something holds a deletion up", () => {
    const set = request(2, { wants: "erase", state: "set", deleted_at: "2027-01-02T00:00:00Z" });
    expect(needing([request(1), set, { ...set, held: "payouts" }, request(3, { state: "answered", ended_at: "2027-01-01T00:00:00Z" })]).map((r) => r.state)).toEqual(["open", "set"]);
    expect(standing({ ...set, held: "payouts" }, now).says).toContain("tokens are on their way to their wallet");
    expect(waitWords([set], now)).toBe("Nobody waits for an answer");
    expect(waitWords([request(1), request(2, { due_on: "2027-01-25" })], now)).toBe("2 people wait for an answer, the first until 20 Jan 2027");
  });
});

describe("all requests", () => {
  it("names a person who is erased by the number only, and leads to the person", async () => {
    requests = [request(1), request(2, { user: id(8), mail: null, wants: "erase", state: "erased", ended_at: "2026-12-30T00:00:00Z" })];
    render(<AllRequests />);
    expect(await screen.findByText("person@example.com")).toBeInTheDocument();
    expect(screen.getByText("Somebody who is erased, number 82222222")).toBeInTheDocument();
    expect(screen.getByRole("heading", { name: "Ended" })).toBeInTheDocument();
    expect(screen.getAllByRole("link", { name: /^Open/ })[0]).toHaveAttribute("href", `/people/person?u=${USER}`);
    expect(get).toHaveBeenCalledWith("/api/v1/admin/requests");
  });
});

describe("what a person asked", () => {
  it("is written down with its day and how we know who it is, and not without", async () => {
    render(<TheirData user={USER} />);
    expect(await screen.findByText("They have asked for nothing.")).toBeInTheDocument();
    press("They want to see it");
    expect(screen.getByRole("dialog")).toHaveTextContent("The person can read this: it is in the file about them.");
    write("It came on", "2026-12-20");
    press("Write it down");
    expect(await screen.findByText("Write it down first.")).toBeInTheDocument();
    expect(post).not.toHaveBeenCalled();
    write("How we know that it is them", " Wrote from the address of the account ");
    press("Write it down");
    await waitFor(() => expect(post).toHaveBeenCalledWith(OF, { kind: "see", arrived: "2026-12-20", reason: "Wrote from the address of the account" }));
    expect(await screen.findByText("It is written down.")).toBeInTheDocument();
    expect(get).toHaveBeenCalledTimes(2);
  });

  it("is offered once: who waits for the file cannot ask for it a second time", async () => {
    requests = [request(1)];
    render(<TheirData user={USER} />);
    expect(await screen.findByText(/sam@example\.com\. “Wrote from the address of the account”/)).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "They want to see it" })).toBeNull();
    expect(button("They want it erased")).toBeInTheDocument();
  });

  it("is answered with a file, which the page shows no line of", async () => {
    requests = [request(1)];
    const saved = vi.spyOn(csv, "save").mockImplementation(() => {});
    post.mockResolvedValue(FILE);
    render(<TheirData user={USER} />);
    await screen.findByTestId("request");
    press("It has ended");
    expect(await screen.findByText("The answer is the file. Make it first.")).toBeInTheDocument();
    press("Not now");
    press("Make the file");
    expect(await screen.findByTestId("file")).toHaveTextContent("3 lines in 2 tables");
    expect(post).toHaveBeenCalledWith(`${OF}/${id(1)}/file`, {});
    expect(document.body).not.toHaveTextContent("it-milan");
    press("Save it to read");
    press("Save it as JSON");
    expect(saved.mock.calls.map(([name, , type]) => [name, type])).toEqual([
      ["iogrid-data-91111111-2026-12-31.html", "text/html"],
      ["iogrid-data-91111111-2026-12-31.json", "application/json"],
    ]);
    expect(JSON.parse(saved.mock.calls[1]![1])).toEqual(FILE);
  });

  it("says so when a service did not answer, and offers no half of a file", async () => {
    requests = [request(1)];
    post.mockRejectedValue(new ApiError(503, "unavailable", "billing-svc does not answer"));
    render(<TheirData user={USER} />);
    await screen.findByTestId("request");
    press("Make the file");
    await waitFor(() => expect(button("Make the file")).not.toHaveAttribute("aria-busy"));
    expect(screen.queryByTestId("file")).toBeNull();
  });

  it("ends as one of us says, with a sentence", async () => {
    requests = [request(1, { files: 1 })];
    render(<TheirData user={USER} />);
    await screen.findByTestId("request");
    press("It has ended");
    expect(screen.getByRole("dialog")).toHaveTextContent("The person can read this: it is in the file about them.");
    fireEvent.click(screen.getByRole("radio", { name: "We refuse it" }));
    expect(screen.getByRole("dialog")).toHaveTextContent("The person can read this: it is in the file about them.");
    write("Why we refuse it", "Somebody else asked");
    press("End it");
    await waitFor(() => expect(post).toHaveBeenCalledWith(`${OF}/${id(1)}/end`, { how: "refused", reason: "Somebody else asked" }));
  });
});

describe("an account that is to be deleted", () => {
  beforeEach(() => (requests = [request(1, { wants: "erase" })]));

  it("is not said to be answered by hand", async () => {
    render(<TheirData user={USER} />);
    await screen.findByTestId("request");
    press("It has ended");
    expect((await screen.findAllByRole("radio")).map((r) => (r as HTMLInputElement).value)).toEqual(["withdrawn", "refused"]);
  });

  it("asks a second time when tokens are lost with it, and gives up exactly what it showed", async () => {
    post.mockRejectedValueOnce(new ApiError(409, "balance", "They still have tokens", { code: "balance", balance: "1500000000" })).mockResolvedValue({ ends_at: "2027-01-07T10:00:00Z" });
    render(<TheirData user={USER} />);
    await screen.findByTestId("request");
    press("Delete the account");
    const sheet = within(await screen.findByRole("dialog"));
    expect(sheet.getByText("person@example.com")).toBeInTheDocument();
    fireEvent.click(sheet.getByRole("button", { name: "Delete it in seven days" }));
    expect(await sheet.findByTestId("balance-left")).toHaveTextContent("1.5");
    expect(post).toHaveBeenLastCalledWith(`${OF}/${id(1)}/erase`, { gives_up: "0" });
    fireEvent.click(sheet.getByRole("button", { name: "They give it up: delete it" }));
    expect(await screen.findByText(/^The account is deleted on/)).toBeInTheDocument();
    expect(post).toHaveBeenLastCalledWith(`${OF}/${id(1)}/erase`, { gives_up: "1500000000" });
  });
});

describe("an account that one of us has set to be deleted", () => {
  const set = (who: string | null) => [request(1, { wants: "erase", state: "set", deleted_at: "2027-01-07T10:00:00Z", steps: [{ at: "2026-12-31T10:00:00Z", who, what: "set", note: "" }] })];

  it.each([
    [true, "They get a mail about it."],
    [false, "No mail leaves here: write to them yourself that they can keep it until then."],
  ])("says whether its owner hears of it: %s", async (mailed, says) => {
    requests = [request(1, { wants: "erase" })];
    post.mockResolvedValue({ ends_at: "2027-01-07T10:00:00Z", mailed });
    render(<TheirData user={USER} />);
    await screen.findByTestId("request");
    press("Delete the account");
    fireEvent.click(within(await screen.findByRole("dialog")).getByRole("button", { name: "Delete it in seven days" }));
    expect(await screen.findByText(/^The account is deleted on/)).toHaveTextContent(says);
  });

  it("is kept with one press, and the request is open again", async () => {
    requests = set("sam@example.com");
    post.mockImplementation(async () => void (requests = [request(1, { wants: "erase", steps: [{ at: "2026-12-31T11:00:00Z", who: "sam@example.com", what: "kept", note: "" }] })]));
    render(<TheirData user={USER} />);
    await screen.findByTestId("request");
    press("Keep the account");
    expect(await screen.findByText("The account stays. The request is open again.")).toBeInTheDocument();
    expect(post).toHaveBeenCalledWith(`${OF}/${id(1)}/keep`, {});
    expect(await screen.findByText(/Took that back: the account stays, sam@example\.com/)).toBeInTheDocument();
    expect(button("It has ended")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Keep the account" })).toBeNull();
  });

  it("is not kept by us when its owner has set it on the website", async () => {
    requests = set(null);
    render(<TheirData user={USER} />);
    expect(await screen.findByText(/by themselves on the website/)).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Keep the account" })).toBeNull();
  });
});

describe("the page to read", () => {
  const page = dataPage(FILE);
  it("shows what others have typed as text, and asks for nothing from anywhere", () => {
    expect(page).not.toContain("<img");
    expect(page).toContain("&lt;img src=x onerror=alert(1)&gt;");
    expect(page).toContain(`content="default-src 'none'; style-src 'unsafe-inline'"`);
    expect(page).not.toMatch(/<(script|img|link|a|iframe)\b/);
  });
  it("says how much is there, where there is nothing, and what does not stand in it", () => {
    const read = new DOMParser().parseFromString(page, "text/html").body.textContent!;
    expect(read).toContain("The newest 2 of 700 lines.");
    expect(read).toContain("1 Dec 2026, 10:00 UTC");
    expect(read).toMatch(/Where there is nothing about you\s*Your invoices/);
    expect(read).toContain("What you have visited: we do not see it.");
  });
});
