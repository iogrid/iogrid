/** /you/team: who is in it, who may press what, how somebody comes in and goes. */
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import "@testing-library/jest-dom/vitest";

import { TeamPage } from "@/components/you/team";
import { ApiError } from "@/lib/api";

const api = { get: vi.fn(), post: vi.fn(), patch: vi.fn(), del: vi.fn() };
vi.mock("@/lib/api", async (real) => ({ ...(await real<typeof import("@/lib/api")>()), browserApi: () => api }));
vi.mock("next/navigation", () => ({ usePathname: () => "/you/team", useSearchParams: () => new URLSearchParams() }));
let workspace: object;
vi.mock("@/lib/use-workspace", () => ({ useWorkspace: () => workspace }));

const WS = "11111111-1111-4111-8111-111111111111";
const member = (id: string, mail: string, role: number) => ({ membership: { user_id: { value: id }, role }, primary_email: mail });
const OWNER = member("o", "ann@example.org", 1);
const ADMIN = member("a", "bob@example.org", 2);
const MEMBER = member("m", "carol@example.org", 4);
let members: object[];
let invitations: object[];
let opens: boolean;
let keys: object[];
let toMe: object[];

const show = async (me: string) => {
  workspace = { id: WS, error: null, all: [{ id: WS, name: "Garden", own: me === "o" }], person: me };
  render(<TeamPage />);
  await screen.findByRole("list", { name: "Who is in it" });
};
const row = (words: string) => screen.getAllByRole("listitem").find((r) => r.textContent?.includes(words))!;
const button = (name: RegExp) => screen.getByRole("button", { name });
/** Nothing in a sheet can be pressed before it has stood there for a moment. */
const inSheet = async (name: string) => {
  const b = await within(await screen.findByRole("dialog")).findByRole("button", { name });
  await waitFor(() => {
    fireEvent.click(b);
    expect(api.del).toHaveBeenCalled();
  });
};

beforeEach(() => {
  members = [MEMBER, OWNER, ADMIN];
  invitations = [];
  opens = true;
  keys = [];
  toMe = [];
  Object.values(api).forEach((f) => f.mockReset().mockResolvedValue(undefined));
  api.get.mockImplementation(async (path: string) =>
    path.endsWith("/members") ? { members } : path === "/api/v1/invitations" ? { invitations: toMe } : path.includes("/api-keys") ? { keys } : { invitations, opens },
  );
});
afterEach(() => vi.unstubAllGlobals());

describe("the page of a team", () => {
  it("shows its owner everybody, the owner first, and what the owner may do with each", async () => {
    await show("o");
    expect(screen.getByRole("heading", { level: 1 })).toHaveTextContent("3 people use my balance.");
    const people = within(screen.getByRole("list", { name: "Who is in it" })).getAllByRole("listitem");
    expect(people.map((p) => p.textContent?.replaceAll(/@example\.org/g, "@ "))).toEqual([
      "You, ann@ Owner",
      "bob@ AdminMake a member bob@ Take out bob@ ",
      "carol@ MemberMake an admin carol@ Take out carol@ ",
    ]);
    fireEvent.click(button(/^Make an admin/));
    await waitFor(() => expect(api.patch).toHaveBeenCalledWith(`/api/v1/workspaces/${WS}/members/m`, { role: "ADMIN" }));
  });

  it("lets an admin take out members only, and ask in members only", async () => {
    await show("a");
    expect(within(row("ann@")).queryByRole("button")).toBeNull();
    expect(within(row("carol@")).getAllByRole("button").map((b) => b.textContent)).toEqual(["Take out carol@example.org"]);
    expect(within(row("You, bob@")).getByRole("button")).toHaveTextContent("Leave");
    expect(screen.queryByRole("radio")).toBeNull();
    fireEvent.change(screen.getByLabelText("Their mail address"), { target: { value: " dan@example.org " } });
    fireEvent.click(button(/^Ask them in/));
    await waitFor(() =>
      expect(api.post).toHaveBeenCalledWith(`/api/v1/workspaces/${WS}/invitations`, { user_email: "dan@example.org", role: "READ_ONLY" }),
    );
    expect(await screen.findByText(/We do not write to them/)).toHaveTextContent("dan@example.org is asked in.");
  });

  it("lets a member only leave, and asks for no list that a member may not see", async () => {
    await show("m");
    expect(screen.getByRole("heading", { level: 1 })).toHaveTextContent("3 people use the balance of Garden.");
    expect(screen.getAllByRole("button").map((b) => b.textContent)).toEqual(["Leave this team"]);
    expect(api.get).not.toHaveBeenCalledWith(`/api/v1/workspaces/${WS}/invitations`);
    const assign = vi.fn();
    vi.stubGlobal("location", { ...window.location, assign });
    fireEvent.click(button(/^Leave/));
    expect(await screen.findByRole("dialog")).toHaveTextContent("The keys that you made there stop");
    await inSheet("Leave");
    expect(api.del).toHaveBeenCalledWith(`/api/v1/workspaces/${WS}/members/m`);
    await waitFor(() => expect(assign).toHaveBeenCalledWith("/you/team"));
  });

  it("does not call another member of a team by address for who only looks", async () => {
    members = [MEMBER, OWNER, ADMIN, member("d", "", 4)];
    await show("m");
    expect(row("Another member")).toHaveTextContent("Another memberMember");
    expect(row("ann@")).toHaveTextContent("Owner");
  });

  it("says so when somebody has no address, to who runs the team", async () => {
    members = [OWNER, member("d", "", 4)];
    await show("o");
    expect(row("Somebody without an address")).toHaveTextContent("Member");
  });

  it("takes somebody out after one question, and says when that did not work", async () => {
    await show("o");
    fireEvent.click(within(row("carol@")).getByRole("button", { name: /^Take out/ }));
    expect(api.del).not.toHaveBeenCalled();
    api.del.mockRejectedValue(new ApiError(403, "permission_denied", "no"));
    await inSheet("Take out");
    expect(await screen.findByRole("alert")).toHaveTextContent("Your role in this team does not allow that.");
  });

  it("shows who was asked and has not come, and takes that back", async () => {
    invitations = [{ id: "i", address: "dan@example.org", role: "ADMIN", asked_at: new Date().toISOString() }];
    await show("o");
    const asked = await screen.findByRole("list", { name: "Asked in, not here yet" });
    expect(asked).toHaveTextContent(/dan@example\.orgAdmin\. Asked: Today/);
    fireEvent.click(within(asked).getByRole("button"));
    await waitFor(() => expect(api.del).toHaveBeenCalledWith(`/api/v1/workspaces/${WS}/invitations/i`));
  });

  it("says each refusal of an address in plain words", async () => {
    await show("o");
    const send = (to: string) => {
      fireEvent.change(screen.getByLabelText("Their mail address"), { target: { value: to } });
      fireEvent.click(button(/^Ask them in/));
    };
    send("dan");
    expect(await screen.findByText(/Write the whole mail address/)).toBeInTheDocument();
    expect(api.post).not.toHaveBeenCalled();
    for (const [code, words] of [
      ["already_exists", /in this team already/],
      ["team_full", /at most 20 people/],
      ["too_many_asked", /ten people in within 30 days/],
    ] as const) {
      api.post.mockRejectedValue(new ApiError(409, code, "English for programs"));
      send("dan@example.org");
      expect(await screen.findByText(words)).toBeInTheDocument();
      expect(screen.queryByText(/English for programs/)).toBeNull();
    }
  });

  it("says before and after asking that a team of a guest lets nobody new in, whoever the address is of", async () => {
    opens = false;
    await show("o");
    expect(await screen.findByText(/the owner of this team came by a team/)).toBeInTheDocument();
    for (const to of ["dan@example.org", "nobody@example.org"]) {
      fireEvent.change(screen.getByLabelText("Their mail address"), { target: { value: to } });
      fireEvent.click(button(/^Ask them in/));
      expect((await screen.findByText(to)).closest("p")).toHaveTextContent(`${to} is asked in. We do not write to them: tell them yourself to sign in here with exactly this address. They need an account here, or an invitation to ioGrid of their own. We cannot tell you whether they have one.`);
    }
  });

  it("names the keys that nobody made, with the day of the last one, and only those that still open something", async () => {
    const key = (created_at: string, more: object = {}) => ({ created_at, no_maker: true, ...more });
    keys = [key("2026-01-02T12:00:00Z"), key("2026-03-04T12:00:00Z"), key("2026-05-06T12:00:00Z", { revoked_at: "2026-05-07T12:00:00Z" }), key("2026-07-08T12:00:00Z", { no_maker: false })];
    await show("o");
    expect(await screen.findByText(/2 keys here do not say who made them, the last from 4 March 2026\./)).toHaveTextContent("Whoever goes takes nothing along.");
    expect(api.get).toHaveBeenCalledWith(`/api/v1/customer/api-keys?workspace_id=${WS}`);
  });

  it("says nothing of keys when each has a maker", async () => {
    keys = [{ created_at: "2026-07-08T12:00:00Z" }];
    await show("a");
    await waitFor(() => expect(api.get).toHaveBeenCalledWith(`/api/v1/customer/api-keys?workspace_id=${WS}`));
    expect(screen.getByText(/Whoever goes takes nothing along/)).toHaveTextContent(/along\.$/);
  });

  it("asks the reader before a team has them", async () => {
    toMe = [{ id: "t", workspace: "Lab", role: "READ_ONLY", from: "eve@example.org", asked_at: new Date().toISOString() }];
    members = [OWNER];
    await show("o");
    expect(screen.getByRole("heading", { level: 1 })).toHaveTextContent("Only you use your balance.");
    const asks = await screen.findByRole("list", { name: "You are asked into a team" });
    expect(asks).toHaveTextContent("eve@example.org asks you in as a member.");
    fireEvent.click(within(asks).getByRole("button", { name: /^No/ }));
    await waitFor(() => expect(api.del).toHaveBeenCalledWith("/api/v1/invitations/t"));
    const assign = vi.fn();
    vi.stubGlobal("location", { ...window.location, assign });
    fireEvent.click(within(asks).getByRole("button", { name: /^Join/ }));
    await waitFor(() => expect(api.post).toHaveBeenCalledWith("/api/v1/invitations/t"));
    await waitFor(() => expect(assign).toHaveBeenCalledWith("/you/team"));
  });
});
