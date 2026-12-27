/** /phone/<id> without its workspace: the page finds it. What the phone does after that is in own-phone.test.tsx. */
import { act, cleanup, render, screen } from "@testing-library/react";
import "@testing-library/jest-dom/vitest";
import { afterEach, beforeEach, expect, it, vi } from "vitest";

import { ItsWorkspace } from "@/app/phone/[id]/its-workspace";

const ID = "a".repeat(32);
const [OWN, TEAM] = ["22222222-2222-4222-8222-222222222222", "33333333-3333-4333-8333-333333333333"];

let mine: { id: string | null; error: string | null; all: { id: string }[] };
vi.mock("@/lib/use-workspace", () => ({ useWorkspace: () => mine }));
vi.mock("@/app/phone/[id]/own-phone", () => ({ OwnPhone: ({ id, workspace }: { id: string; workspace: string }) => <p>{`the phone ${id} of ${workspace}`}</p> }));

/** What our service says in each workspace: a status without a phone in it. */
let says: Record<string, number>;
const asked: string[] = [];
const go = vi.fn();
beforeEach(() => {
  mine = { id: OWN, error: null, all: [{ id: OWN }, { id: TEAM }] };
  asked.length = 0;
  go.mockReset();
  window.history.replaceState(null, "", `/phone/${ID}`);
  vi.stubGlobal("fetch", async (url: string) => {
    const address = new URL(url, "http://localhost");
    expect(address.pathname).toBe(`/api/v1/customer/phones/${ID}`);
    const workspace = address.searchParams.get("workspace_id")!;
    asked.push(workspace);
    const status = says[workspace];
    return status === 200 ? Response.json({ id: ID }) : Response.json({ error: status === 404 ? "not_found" : "no" }, { status });
  });
});
afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

const show = async () => {
  const page = render(<ItsWorkspace buildUrl="https://build.example" id={ID} />);
  for (let i = 0; i < 6; i++) await act(async () => {});
  return page;
};

it("goes on in the workspace that has the phone, and the address names it from then on", async () => {
  says = { [OWN]: 404, [TEAM]: 200 };
  await show();
  expect(screen.getByText(`the phone ${ID} of ${TEAM}`)).toBeInTheDocument();
  expect(asked).toEqual([OWN, TEAM]);
  expect(window.location.pathname + window.location.search).toBe(`/phone/${ID}?workspace=${TEAM}`);
});

it("asks in no more of them than it needs", async () => {
  says = { [OWN]: 200, [TEAM]: 200 };
  await show();
  expect(asked).toEqual([OWN]);
});

it("lets the page of the phone say it when it is in none of them, and keeps the address", async () => {
  says = { [OWN]: 404, [TEAM]: 403 };
  await show();
  expect(screen.getByText(`the phone ${ID} of ${OWN}`)).toBeInTheDocument();
  expect(window.location.search).toBe("");
});

it("waits until the workspaces are known, and says so when nobody answers", async () => {
  mine = { id: null, error: null, all: [] };
  says = {};
  const { rerender } = await show();
  expect(screen.getByRole("status")).toHaveTextContent("One moment.");
  expect(asked).toEqual([]);
  mine = { id: null, error: "HTTP 503", all: [] };
  rerender(<ItsWorkspace buildUrl="https://build.example" id={ID} />);
  expect(screen.getByRole("heading", { level: 1 })).toHaveTextContent("We cannot reach ioGrid.");
  expect(screen.getByRole("button", { name: "Try again" })).toBeInTheDocument();
});

it("does not take a fault for a phone that is gone", async () => {
  says = { [OWN]: 503, [TEAM]: 200 };
  await show();
  expect(asked).toEqual([OWN]);
  expect(screen.getByRole("heading", { level: 1 })).toHaveTextContent("We cannot reach ioGrid.");
});

it("leads to the sign-in and back when the session is over", async () => {
  says = { [OWN]: 401, [TEAM]: 401 };
  vi.stubGlobal("location", { pathname: `/phone/${ID}`, search: "", origin: "http://localhost", href: `http://localhost/phone/${ID}`, assign: go });
  await show();
  expect(go).toHaveBeenCalledTimes(1);
  expect(decodeURIComponent(String(go.mock.calls[0]![0]))).toContain(`/phone/${ID}`);
});
