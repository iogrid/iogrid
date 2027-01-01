/** People: who or what one looks for. An address that somebody types stays in the body of one question. */
import "@testing-library/jest-dom/vitest";

import { cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { Everybody } from "@/components/people/everybody";
import { search } from "@/components/people/find";
import * as api from "@/lib/api";
import { ApiError, type ApiClient } from "@/lib/api";
import nextConfig from "../../next.config";

// A press that comes at once is taken: nobody waits a second here (lib/use-settled.ts).
vi.mock("@/lib/use-settled", () => ({ useSettled: () => true }));

const id = (n: number) => `${n}1111111-0000-4000-8000-000000000001`;
const BUILD = "0123456789abcdef0123456789abcdef";
const now = new Date().toISOString();
const MAIL = "person+one@example.com";

const get = vi.fn();
const post = vi.fn();
let found: object | Error;
beforeEach(() => {
  found = {};
  const answers: Record<string, unknown> = {
    "/api/v1/admin/wishes": {
      wishes: [
        { mail: "a@example.org", what: "invitation", wants: "mac", asked_at: now, invited: false },
        { mail: "b@example.org", what: "invitation", wants: "phone", asked_at: now, invited: true },
        { mail: "c@example.org", what: "invitation", wants: "both", asked_at: now, invited: true, account: true },
      ],
      all: 3,
    },
    "/api/v1/admin/credit": {
      accounts: [{ workspace_id: id(7), available: "1500000000", reserved: "0", updated_at: now }],
      open_holds: [{ build_id: BUILD, workspace_id: id(7), reserved: "4000000000", charged: "0", created_at: now, phone_id: id(4) }],
    },
    "/api/v1/admin/credit/receipts": {
      receipts: [{ id: 5, text: "The payer is another one.", token: "USDC", decimals: 6, amount: "10000000", credit: "100000000000", transaction: "5h6xBEauJ3PK", ping_id: "rcp_01", payer: "somebody", reference: "x" }],
      all: 1,
    },
    "/api/v1/admin/credit/money": { money: [], all: 0 },
    "/api/v1/admin/requests": { requests: [{ id: id(3), user: id(9), mail: MAIL, wants: "see", state: "open", arrived_on: "2098-12-20", due_on: "2099-01-20", held: "", files: 0 }] },
  };
  get.mockImplementation(async (path: string) => answers[path]);
  post.mockImplementation(async (path: string) => {
    if (path === "/api/v1/admin/providers/list") {
      return { providers: [{ id: { value: id(1) }, ownerUserId: { value: id(9) }, displayName: "Mac mini" }, { id: { value: id(2) }, displayName: "<b>Studio</b>" }] };
    }
    if (path === "/api/v1/admin/people/find") {
      if (found instanceof Error) throw found;
      return found;
    }
    return undefined;
  });
  vi.spyOn(api, "browserApi").mockReturnValue({ get, post } as unknown as ApiClient);
});
afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
  get.mockReset();
  post.mockReset();
});

const look = async (text: string) => {
  render(<Everybody />);
  await screen.findByText("b@example.org");
  fireEvent.change(screen.getByRole("searchbox"), { target: { value: text } });
  fireEvent.submit(screen.getByRole("search"));
};
const button = (name: string) => screen.getByRole("button", { name });
const hits = async () => (await screen.findAllByTestId("hit")).map((h) => h.querySelector("b")!.textContent);

describe("a person", () => {
  it("is found by the whole address, which goes in the body and nowhere else", async () => {
    found = { user: id(9), workspace: id(7), invited: true, since: now };
    await look(` ${MAIL} `);
    expect(await screen.findByRole("heading", { name: "One person" })).toBeInTheDocument();
    expect(post).toHaveBeenCalledWith("/api/v1/admin/people/find", { mail: MAIL });
    const paths = [...get.mock.calls, ...post.mock.calls].map(([path]) => path).join(" ");
    expect(paths).not.toMatch(/example\.com|%40/);
    const to = screen.getByRole("link", { name: "Open" }).getAttribute("href")!;
    expect(to).toBe(`/people/person?u=${id(9)}&b=${id(7)}`);
    expect(window.location.href).not.toContain("example.com");
  });

  it("who is nobody yet can be invited, and it says only what is true then", async () => {
    await look(MAIL);
    expect(await screen.findByRole("heading", { name: "Nobody with this address" })).toBeInTheDocument();
    fireEvent.click(button("Invite"));
    expect(await screen.findByText(/^Can sign in now/)).toBeInTheDocument();
    expect(screen.getByText(/No mail has left/)).toBeInTheDocument();
    expect(post).toHaveBeenCalledWith("/api/v1/admin/wishes/invite", { mail: MAIL });
  });

  it("who has an account and was taken off the list is said so", async () => {
    found = { user: id(9), workspace: id(7), since: now };
    await look(MAIL);
    expect(await screen.findByText(/Is not on the list of the invited/)).toBeInTheDocument();
    expect(button("Invite")).toBeInTheDocument();
  });

  it("is not called unknown when the service did not answer", async () => {
    found = new Error("identity-svc does not answer");
    await look(MAIL);
    expect(await screen.findByRole("alert")).toHaveTextContent("Nobody could be looked for: identity-svc does not answer");
    found = { invited: true, since: now };
    fireEvent.click(button("Try again"));
    expect(await screen.findByRole("heading", { name: "Not here yet" })).toBeInTheDocument();
  });

  it("a part of an address is told apart", async () => {
    found = new ApiError(400, "invalid_argument", "this is not one address");
    await look("person@");
    expect(await screen.findByRole("alert")).toHaveTextContent("This is not one whole address.");
  });
});

describe("a Mac, a balance or a payment", () => {
  it("is found by a part of its name or number, and a strange name is text", async () => {
    await look("MINI");
    expect(await hits()).toEqual(["Mac mini"]);
    expect(screen.getByRole("link", { name: "Open Mac mini" })).toHaveAttribute("href", `/people/macs/${id(1)}`);
    cleanup();
    await look("studio");
    expect(await hits()).toEqual(["<b>Studio</b>"]);
    expect(post.mock.calls.some(([path]) => path === "/api/v1/admin/people/find")).toBe(false);
  });

  it("names the owner of a Mac by a number", async () => {
    await look(id(9));
    expect(await hits()).toEqual(["The owner of a Mac"]);
  });

  it("a payment that waits is on Today", async () => {
    await look("5h6xBEau");
    expect(await hits()).toEqual([expect.stringContaining("through Ping, in no balance yet")]);
    expect(screen.getByRole("link", { name: /^See it on Today/ })).toHaveAttribute("href", "/");
  });

  it("what holds GRID can give them back at once", async () => {
    await look(BUILD);
    expect(await hits()).toEqual(["A phone that holds 4 GRID"]);
    fireEvent.click(button(`Give the GRID back of ${BUILD}`));
    expect(screen.getByRole("dialog", { name: "Give the GRID back?" })).toBeInTheDocument();
  });

  it("a whole number opens also when no list has it", async () => {
    await look(id(5));
    expect(await hits()).toEqual(["A balance, if this is the number of one"]);
    cleanup();
    await look("f".repeat(32));
    expect(await hits()).toEqual(["A build, if this is the number of one"]);
    cleanup();
    await look("nothing like this");
    expect(await screen.findByRole("heading", { name: "Nothing with this name or number" })).toBeInTheDocument();
  });
});

describe("the page itself", () => {
  it("shows who is invited and was not here yet, and the way to every list", async () => {
    render(<Everybody />);
    const expected = within(await screen.findByRole("region", { name: "Invited, not here yet" }));
    await waitFor(() => expect(expected.getByText("b@example.org")).toBeInTheDocument());
    expect(expected.queryByText("a@example.org")).toBeNull();
    expect(expected.queryByText("c@example.org")).toBeNull();
    for (const [name, to] of [["Open who asked", "/people/asked"], ["Open the Macs", "/people/macs"], ["Open the balances", "/people/balances"], ["Open the requests about personal data", "/people/requests"]]) {
      expect(screen.getByRole("link", { name })).toHaveAttribute("href", to);
    }
  });

  it("goes on with what was typed on Today, once", async () => {
    search.carry("mini");
    render(<Everybody />);
    expect(await hits()).toEqual(["Mac mini"]);
    expect(screen.getByRole("searchbox")).toHaveValue("mini");
    cleanup();
    render(<Everybody />);
    expect(await screen.findByText("b@example.org")).toBeInTheDocument();
  });
});

it("the addresses of before lead on, and none for good", async () => {
  const all = await nextConfig.redirects!();
  expect(all.map((r) => [r.source, r.destination])).toEqual([
    ["/home", "/"],
    ["/alarms", "/"],
    ["/asked", "/people/asked"],
    ["/providers", "/people/macs"],
    ["/credit", "/people/balances"],
  ]);
  expect(all.every((r) => "permanent" in r && r.permanent === false)).toBe(true);
});
