/** What an owner does with a machine: he asks for the check, reads the answer, and removes it. */
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import "@testing-library/jest-dom/vitest";
import { PairedMachinesCard } from "@/components/dashboard/paired-machines-card";
import { ownerTermsVersion } from "@/content/owner-terms";
import type { MacSays, ProviderRef } from "@/lib/types";

const sent: [method: string, path: string, body?: unknown][] = [];
let answer: () => Promise<void>;
vi.mock("@/lib/api", () => ({
  browserApi: () => ({
    post: (path: string, body: unknown) => (sent.push(["POST", path, body]), answer()),
    del: (path: string) => (sent.push(["DELETE", path]), answer()),
  }),
}));
const toasted = vi.hoisted(() => vi.fn());
vi.mock("sonner", () => ({ toast: { success: toasted } }));

const ID = "11111111-0000-4000-8000-0000000094d8";
const mac: ProviderRef = {
  id: { value: ID },
  displayName: "Studio-Mac",
  status: "PROVIDER_STATUS_ACTIVE",
  hostInfo: { platform: "PLATFORM_MACOS" },
  capabilities: { supportedWorkloadTypes: ["WORKLOAD_TYPE_IOS_BUILD"], iosBuildEnabled: true },
  buildCheck: {},
  lastSeenAt: new Date().toISOString(),
};
const onChange = vi.fn();
const show = (more: Partial<ProviderRef> = {}) =>
  render(<PairedMachinesCard providers={[{ ...mac, ...more }]} macs={{}} onChange={onChange} />)
    .container;
const button = (name: string | RegExp) => screen.getByRole("button", { name });
const PATH = `/api/v1/provide/machines/${ID}`;

beforeEach(() => {
  sent.length = 0;
  answer = async () => {};
  onChange.mockClear();
  toasted.mockClear();
});
afterEach(cleanup);

describe("the check of a Mac", () => {
  it("is asked for with the terms that he reads there", async () => {
    const page = show();
    expect(page).toHaveTextContent("Not checked yet. Private apps and phones come only after ioGrid has checked it.");
    expect(page).toHaveTextContent("you do not look into the apps and data of customers, and you keep none of them");
    expect(screen.getByRole("link", { name: "terms for owners" })).toHaveAttribute("href", "/terms#owners");
    fireEvent.click(button("Ask for the check"));
    expect(button("Asking…")).toBeDisabled();
    await waitFor(() => expect(onChange).toHaveBeenCalledTimes(1));
    expect(sent).toEqual([["POST", `${PATH}/build-check`, { terms: ownerTermsVersion(false) }]]);
  });

  it("says that the question waits, since when, and for how long", () => {
    const page = show({ buildCheck: { askedAt: "2026-12-26T06:00:00Z" } });
    expect(page).toHaveTextContent(/Not checked yet\. You asked for the check on .*26.*\d:\d\d.*within a day/);
    expect(screen.queryByRole("button", { name: /ask/i })).toBeNull();
  });

  it("gives the reason of a no, and he may ask again", () => {
    const page = show({
      buildCheck: { askedAt: "2026-12-26T06:00:00Z", answeredAt: "2026-12-26T08:00:00Z", reason: "The disk is full." },
    });
    expect(page).toHaveTextContent("Not checked. ioGrid has looked at it and said no: The disk is full.");
    fireEvent.click(button("Ask again"));
    expect(sent).toHaveLength(1);
  });

  it("is named once it is there, also when the Mac builds nothing now", () => {
    for (const more of [{}, { capabilities: {} }]) {
      const page = show({ buildCheck: { checked: true, answeredAt: "2026-12-26T08:00:00Z", reason: "agreed" }, ...more });
      expect(page).toHaveTextContent("Checked by ioGrid. Private apps and phones may run on it.");
      expect(page).not.toHaveTextContent(/agreed|Not checked/);
      expect(screen.queryByRole("button", { name: /ask/i })).toBeNull();
      cleanup();
    }
  });

  it.each<[string, Partial<ProviderRef>]>([
    ["no Mac", { hostInfo: { platform: "PLATFORM_LINUX" } }],
    ["a Mac that builds nothing", { capabilities: { supportedWorkloadTypes: ["WORKLOAD_TYPE_BANDWIDTH"] } }],
    ["one that ioGrid has stopped", { status: "PROVIDER_STATUS_SUSPENDED" }],
    ["a server that does not know the check yet", { buildCheck: undefined }],
  ])("is no question for %s", (_, more) => {
    show(more);
    expect(screen.queryByTestId("build-check")).toBeNull();
  });

  it("says why asking did not work, and lets him try again", async () => {
    answer = () => Promise.reject(new Error("the service is busy"));
    show();
    fireEvent.click(button("Ask for the check"));
    expect(await screen.findByRole("alert")).toHaveTextContent("That did not work: the service is busy");
    expect(button("Ask for the check")).toBeEnabled();
    expect(onChange).not.toHaveBeenCalled();
  });
});

describe("what a Mac does for others", () => {
  const both = { ...mac.capabilities, androidBuildEnabled: true };
  const card = (says: MacSays | undefined, more: Partial<ProviderRef> = {}) => (
    <PairedMachinesCard providers={[{ ...mac, ...more }]} macs={says ? { [ID]: says } : {}} onChange={onChange} />
  );
  const section = () => screen.queryByRole("region", { name: "What it does for others" });

  it("is switched off here, and the Mac takes it over by itself", async () => {
    const { rerender } = render(card({ cannot_build: "", hears: true }, { capabilities: both }));
    expect(section()).toHaveTextContent(/iPhone is on.*Android is on/);
    expect(section()).not.toHaveTextContent("only at the Mac itself");
    fireEvent.click(button("Switch off iPhone on Studio-Mac"));
    expect(sent).toEqual([]);
    const question = screen.getByRole("region", { name: "Switch off iPhone on Studio-Mac?" });
    expect(screen.getByRole("heading", { name: /^Switch off iPhone/ })).toHaveFocus();
    for (const words of [
      "no more builds of iPhone apps",
      "A build that runs there goes to its end. An open phone is saved first",
      "up to 85 GB",
      "again only at the Mac itself",
    ]) {
      expect(question).toHaveTextContent(words);
    }
    fireEvent.click(button("Switch it off"));
    await waitFor(() => expect(onChange).toHaveBeenCalledTimes(1));
    expect(sent).toEqual([["POST", `${PATH}/switch-off`, { platforms: ["ios"] }]]);

    rerender(card({ cannot_build: "", hears: true, renews: true }, { capabilities: both }));
    expect(section()).toHaveTextContent(/iPhone is on and goes off.*Android is on/);
    expect(section()).toHaveTextContent("when the last customer has ended. Nobody works on it now.");
    expect(screen.queryByRole("button", { name: /^Switch off iPhone/ })).toBeNull();
    expect(button("Switch off Android on Studio-Mac")).toBeEnabled();

    const android = { ...both, iosBuildEnabled: false };
    rerender(card({ cannot_build: "", hears: true }, { capabilities: android }));
    expect(section()).toHaveTextContent(/iPhone is off.*Android is on/);
    expect(section()).toHaveTextContent(/You switch on only at the Mac itself.*nobody who has got into your account.*iogridd connect/);
    expect(screen.queryByRole("button", { name: /switch on/i }), "there is no such button").toBeNull();
    // It was switched on again at the Mac, and something else changes now.
    rerender(card({ cannot_build: "", hears: true, renews: true }, { capabilities: both }));
    expect(section()).toHaveTextContent(/iPhone is on\s*Switch off/);
  });

  it("stays on when he keeps it, and when it did not work", async () => {
    answer = () => Promise.reject(new Error("no answer"));
    render(card({ cannot_build: "", hears: true }));
    fireEvent.click(button("Switch off iPhone on Studio-Mac"));
    fireEvent.click(button("Switch it off"));
    expect(await screen.findByRole("alert")).toHaveTextContent("That did not work: no answer");
    fireEvent.click(button("Keep it on"));
    expect(button("Switch off iPhone on Studio-Mac")).toHaveFocus();
    expect(onChange).not.toHaveBeenCalled();
  });

  it("has a line for the internet connection, which only the Mac itself changes", () => {
    const says = { cannot_build: "", hears: true };
    const { rerender } = render(card(says));
    expect(section()).toHaveTextContent("Your internet connection is offNot open yet");
    const shares = { iosBuildEnabled: true, supportedWorkloadTypes: ["WORKLOAD_TYPE_BANDWIDTH"] };
    rerender(card(says, { capabilities: shares }));
    expect(section()).toHaveTextContent(
      "Your internet connection is shared with customersTo stop that, run on the Mac: sudo iogridd configure --share-connection no",
    );
  });

  it.each<[string, MacSays | undefined, Partial<ProviderRef>]>([
    ["an older program", { cannot_build: "" }, {}],
    ["a Mac that says nothing now", undefined, {}],
    ["one that is off", { cannot_build: "", hears: true }, { lastSeenAt: "2026-01-01T00:00:00Z" }],
    ["one that ioGrid has stopped", { cannot_build: "", hears: true }, { status: "PROVIDER_STATUS_SUSPENDED" }],
  ])("has no switch for %s", (_, says, more) => {
    render(card(says, more));
    expect(section()).toBeNull();
  });
});

describe("a machine with an older program", () => {
  const card = (hostInfo: ProviderRef["hostInfo"], says: MacSays = { cannot_build: "" }, switches = true) =>
    render(
      <PairedMachinesCard providers={[{ ...mac, hostInfo }]} macs={{ [ID]: says }} onChange={onChange} switches={switches} />,
    ).container;
  const LINE = "Update it once: the switches for each service come with the new version.";

  it.each([
    ["0.1.6", "PLATFORM_MACOS", "Run there: curl -fsSL http://localhost:3000/install/mac | sh"],
    ["0.1.0", "PLATFORM_LINUX", "Run there: curl -fsSL http://localhost:3000/install/linux | sh"],
    ["0.0.9", "PLATFORM_WINDOWS", ""],
  ])("%s on %s: he reads what to do once", (daemonVersion, platform, command) => {
    const page = card({ daemonVersion, platform });
    expect(page).toHaveTextContent(`${LINE}${command && ` ${command}`}`);
    if (!command) expect(page).not.toHaveTextContent("Run there: curl");
  });

  it.each(["0.1.7", "0.1.10", "0.2.0", "1.0.0", undefined])("not with %s", (daemonVersion) => {
    expect(card({ daemonVersion, platform: "PLATFORM_MACOS" })).not.toHaveTextContent("Update it once");
  });

  it("not before there is a version with the switches", () => {
    const page = card({ daemonVersion: "0.1.6", platform: "PLATFORM_MACOS" }, { cannot_build: "" }, false);
    expect(page).not.toHaveTextContent("Update it once");
  });

  it("not beside the switches", () => {
    const page = card({ daemonVersion: "0.1.6", platform: "PLATFORM_MACOS" }, { cannot_build: "", hears: true });
    expect(page).not.toHaveTextContent("Update it once");
  });
});

describe("removing a machine", () => {
  const open = () => fireEvent.click(button("Remove this machine: Studio-Mac"));

  it("asks once, says what ends and what stays, and does it then", async () => {
    show();
    open();
    expect(sent).toEqual([]);
    const question = screen.getByRole("region", { name: "Remove Studio-Mac from your account?" });
    expect(screen.getByRole("heading", { name: /^Remove Studio-Mac/ })).toHaveFocus();
    expect(question).toHaveTextContent("A build or a phone that runs on it ends at once.");
    expect(question).toHaveTextContent("What it has earned stays yours and is paid out as before.");
    expect(question).toHaveTextContent("iogridd uninstall");
    expect(question).toHaveTextContent("You can add it again with a new command.");
    expect(question).not.toHaveTextContent("checks it anew");
    fireEvent.click(button("Remove it"));
    expect(button("Removing…")).toBeDisabled();
    await waitFor(() => expect(onChange).toHaveBeenCalledTimes(1));
    expect(sent).toEqual([["DELETE", PATH]]);
    expect(toasted).toHaveBeenCalledWith("Studio-Mac is removed from your account. What it has earned stays yours.");
  });

  it("does nothing when he keeps it, and the focus is back on the button", () => {
    show();
    open();
    fireEvent.click(button("Keep it"));
    expect(sent).toEqual([]);
    expect(button("Remove this machine: Studio-Mac")).toHaveFocus();
  });

  it("says that a checked Mac is checked anew", () => {
    show({ buildCheck: { checked: true } });
    open();
    expect(screen.getByRole("region", { name: /^Remove/ })).toHaveTextContent("ioGrid then checks it anew.");
  });

  it("promises no way back for a machine that ioGrid has stopped", () => {
    show({ status: "PROVIDER_STATUS_SUSPENDED" });
    open();
    const question = screen.getByRole("region", { name: /^Remove/ });
    expect(question).toHaveTextContent("You cannot add it again as long as ioGrid has stopped it.");
    expect(question).not.toHaveTextContent("You can add it again");
  });

  it("says why it did not work", async () => {
    answer = () => Promise.reject(new Error("no answer"));
    show();
    open();
    fireEvent.click(button("Remove it"));
    expect(await screen.findByRole("alert")).toHaveTextContent("That did not work: no answer");
    expect(onChange).not.toHaveBeenCalled();
    expect(toasted).not.toHaveBeenCalled();
  });
});
