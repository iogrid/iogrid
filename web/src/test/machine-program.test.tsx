/** Which version of the program a machine has, and how its owner takes the next one (docs/adr/0012). */
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import "@testing-library/jest-dom/vitest";
import { PairedMachinesCard } from "@/components/dashboard/paired-machines-card";
import { UPDATES } from "@/lib/machine";
import type { MachineProgram, ProviderRef } from "@/lib/types";

const sent: [path: string, body?: unknown][] = [];
let answer: () => Promise<void>;
vi.mock("@/lib/api", () => ({
  browserApi: () => ({ post: (path: string, body: unknown) => (sent.push([path, body]), answer()) }),
}));
const toasted = vi.hoisted(() => vi.fn());
vi.mock("sonner", () => ({ toast: { success: toasted } }));

const ID = "11111111-0000-4000-8000-0000000094d8";
const PATH = `/api/v1/provide/machines/${ID}/program`;
const mac: ProviderRef = {
  id: { value: ID },
  displayName: "Studio-Mac",
  status: "PROVIDER_STATUS_ACTIVE",
  hostInfo: { platform: "PLATFORM_MACOS", daemonVersion: "0.1.7" },
  capabilities: { supportedWorkloadTypes: ["WORKLOAD_TYPE_IOS_BUILD"], iosBuildEnabled: true },
  buildCheck: { checked: true },
  lastSeenAt: new Date().toISOString(),
};
const program: MachineProgram = {
  version: "0.1.7",
  platform: "macos",
  state: "current",
  customers: 0,
  can: true,
  always: false,
  refused: false,
};
const wanted = { version: "0.1.8", go: false, now: false, what: "Phones start faster." };
const onChange = vi.fn();
const show = (more: Partial<MachineProgram> = {}, cannot_build = "", provider = mac) =>
  render(
    <PairedMachinesCard
      providers={[provider]}
      macs={{ [ID]: { cannot_build } }}
      programs={{ [ID]: { ...program, ...more } }}
      onChange={onChange}
    />,
  ).container;
const box = () => screen.queryByTestId("machine-program");
const button = () => screen.queryByRole("button", { name: "Update Studio-Mac now" });

beforeEach(() => {
  sent.length = 0;
  answer = async () => {};
  onChange.mockClear();
  toasted.mockClear();
});
afterEach(cleanup);

describe("the version of a machine", () => {
  it("is up to date when we want no newer one there", () => {
    show();
    expect(box()).toHaveTextContent("The program on it is up to date.");
    expect(button()).toBeNull();
  });

  it("is updated with one button, when nobody uses the machine", async () => {
    show({ state: "offered", wanted });
    expect(box()).toHaveTextContent("Version 0.1.8 is there. Phones start faster.");
    expect(box()).toHaveTextContent("It changes when the last customer has ended. Nothing is switched on by it.");
    fireEvent.click(button()!);
    await waitFor(() => expect(onChange).toHaveBeenCalledTimes(1));
    expect(sent).toEqual([[PATH, { version: "0.1.8" }]]);
    expect(toasted).toHaveBeenCalledWith("Studio-Mac gets it, and changes when nobody uses it.");
  });

  it("says why the button did not work", async () => {
    answer = async () => {
      throw new Error("no line");
    };
    show({ state: "offered", wanted });
    fireEvent.click(button()!);
    expect(await screen.findByRole("alert")).toHaveTextContent("That did not work: no line");
    expect(onChange).not.toHaveBeenCalled();
  });

  it.each([true, false])("comes by itself each time when its owner wants that: %s", async (always) => {
    show({ always });
    const choice = screen.getByRole("checkbox", { name: /Always update Studio-Mac by itself/ });
    expect((choice as HTMLInputElement).checked).toBe(always);
    fireEvent.click(choice);
    await waitFor(() => expect(sent).toEqual([[PATH, { always: !always }]]));
  });

  it.each<[Partial<MachineProgram>, string]>([
    [{ state: "offered" }, "Version 0.1.8 comes now."],
    [{ state: "fetching" }, "Version 0.1.8 is on its way."],
    [{ state: "fetching", why: "not enough room on the disk" }, "Version 0.1.8 is not here yet: not enough room on the disk. It tries again by itself."],
    [{ state: "waiting", customers: 2 }, "Version 0.1.8 is here. It takes over when nobody uses the machine; now 2 do."],
    [{ state: "waiting", customers: 2, wanted: { ...wanted, go: true, now: true } }, "Version 0.1.8 takes over now."],
    [{ state: "installing" }, "Version 0.1.8 takes over now."],
    [{ state: "failed", why: "it does not start" }, "Version 0.1.8 does not run on it: it does not start. The one before goes on"],
  ])("tells how far it is: %o", (more, words) => {
    show({ wanted: { ...wanted, go: true }, ...more });
    expect(box()).toHaveTextContent(words);
    expect(button()).toBeNull();
  });

  it("needs the command where the program cannot do it alone, and says nothing for an old one", () => {
    show({ state: "offered", wanted, can: false, platform: "linux" });
    expect(box()).toHaveTextContent("To get it, run the command of the installation there again, without a code.");
    expect(button()).toBeNull();
    expect(screen.queryByRole("checkbox")).toBeNull();
    cleanup();
    show({ state: "old", wanted, can: false });
    expect(box()).toBeNull();
  });

  it("says until when a machine has to have it, and what is after that", () => {
    const by = "2030-01-02T10:30:00Z";
    show({ state: "waiting", customers: 1, wanted: { ...wanted, go: true, by } });
    expect(box()).toHaveTextContent(/Without it this machine gets no orders from .*2.* on\./);
    cleanup();
    const page = show({ state: "failed", why: "x", refused: true, wanted: { ...wanted, go: true, by } });
    expect(screen.getByTestId("paired-machine-status")).toHaveTextContent("Needs its new version");
    expect(page).toHaveTextContent("It gets no orders until it has version 0.1.8.");
    expect(page).not.toHaveTextContent(/Ready for orders|earns you|from .* on\./);
  });

  it("is no fault of the Mac while it waits for its customers", () => {
    show({ state: "waiting", customers: 1, wanted: { ...wanted, go: true } }, UPDATES);
    expect(screen.getByTestId("paired-machine-status")).toHaveTextContent("Updates itself");
    expect(screen.getByTestId("paired-machine-status")).toHaveAttribute("data-status", "waits");
  });

  it("is not shown for a machine that is off", () => {
    show({ state: "offered", wanted }, "", { ...mac, lastSeenAt: "2026-12-01T10:00:00Z" });
    expect(box()).toBeNull();
  });
});
