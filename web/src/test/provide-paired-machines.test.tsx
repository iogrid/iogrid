/**
 * #318 — the provider overview must show the paired machine (name, status, last
 * seen, registered) above the KPI strip. The fixture has the shape gateway-bff
 * emits: protojson, as pinned by its TestMachineListShape.
 */
import { describe, expect, it } from "vitest";
import { render, screen, within } from "@testing-library/react";
import "@testing-library/jest-dom/vitest";
import { PairedMachinesCard } from "@/components/dashboard/paired-machines-card";
import type { ProviderRef } from "@/lib/types";

// "now" pinned so relative-time output is deterministic.
const NOW_MS = 1_779_222_754_000; // 2026-05-20T... (after the seconds in the fixture)

const mac: ProviderRef = {
  id: { value: "11111111-0000-4000-8000-0000000094d8" },
  ownerUserId: { value: "22222222-0000-4000-8000-000000000002" },
  displayName: "Studio Mac",
  status: "PROVIDER_STATUS_ACTIVE",
  hostInfo: {
    platform: "PLATFORM_UNSPECIFIED",
    architecture: "ARCHITECTURE_UNSPECIFIED",
  },
  registeredAt: "2026-05-19T20:29:14.170369Z",
  lastSeenAt: "2026-05-19T20:29:14.170370Z",
};

describe("PairedMachinesCard", () => {
  it("shows name, status, id and times of a machine", () => {
    render(<PairedMachinesCard providers={[mac]} nowMs={NOW_MS} />);

    // Section heading present.
    expect(screen.getByText("Paired machines")).toBeInTheDocument();
    expect(screen.getByText("1 daemon")).toBeInTheDocument();

    expect(screen.getByText("Studio Mac")).toBeInTheDocument();

    const badge = screen.getByTestId("paired-machine-status");
    expect(badge).toHaveTextContent(/Active/i);
    expect(badge).toHaveAttribute("data-status", "active");

    // ID is truncated middle-style (first 8 + last 4).
    const id = screen.getByTestId("paired-machine-id");
    expect(id.textContent).toMatch(/^11111111/);
    expect(id.textContent).toMatch(/94d8$/);
    expect(id.textContent).toContain("…");
    // Hover-title carries the full UUID for copy.
    expect(id).toHaveAttribute("title", mac.id!.value);

    // Last seen rendered as relative time (3m20s before NOW_MS → "3m ago").
    const lastSeen = screen.getByTestId("paired-machine-last-seen");
    expect(lastSeen.textContent).toMatch(/ago|just now/);
    expect(lastSeen.textContent).not.toBe("never");

    // Registered rendered as an absolute date (year present).
    const registered = screen.getByTestId("paired-machine-registered");
    expect(registered.textContent).toMatch(/2026/);

    // The daemon has reported no platform/architecture: no row.
    expect(screen.queryByTestId("paired-machine-host")).toBeNull();
  });

  it("renders multiple paired machines as separate rows", () => {
    const second: ProviderRef = {
      ...mac,
      id: { value: "11111111-2222-3333-4444-555555555555" },
      displayName: "Attic Mac mini",
      status: "PROVIDER_STATUS_OFFLINE",
      lastSeenAt: "2026-05-19T19:29:14Z",
    };
    render(
      <PairedMachinesCard providers={[mac, second]} nowMs={NOW_MS} />,
    );

    expect(screen.getByText("2 daemons")).toBeInTheDocument();
    expect(screen.getByText("Studio Mac")).toBeInTheDocument();
    expect(screen.getByText("Attic Mac mini")).toBeInTheDocument();

    const statuses = screen.getAllByTestId("paired-machine-status");
    expect(statuses).toHaveLength(2);
    expect(statuses[0]).toHaveAttribute("data-status", "active");
    expect(statuses[1]).toHaveAttribute("data-status", "offline");
    expect(statuses[1]).toHaveTextContent(/Offline/i);
  });

  it("returns null when providers[] is empty (avoid double empty-state)", () => {
    // Empty array → component renders nothing so the #313 install CTA
    // (rendered by a sibling) owns the empty-state surface entirely.
    const { container } = render(<PairedMachinesCard providers={[]} />);
    expect(container.firstChild).toBeNull();
    expect(screen.queryByText("Paired machines")).toBeNull();
  });

  it("returns null when providers prop is undefined", () => {
    const { container } = render(
      <PairedMachinesCard providers={undefined} />,
    );
    expect(container.firstChild).toBeNull();
  });

  it("returns null when providers prop is null (BFF returns providers:null)", () => {
    const { container } = render(<PairedMachinesCard providers={null} />);
    expect(container.firstChild).toBeNull();
  });

  it("falls back to 'Unnamed daemon' when the name is empty", () => {
    const unnamed: ProviderRef = { ...mac, displayName: "" };
    render(<PairedMachinesCard providers={[unnamed]} nowMs={NOW_MS} />);
    expect(screen.getByText("Unnamed daemon")).toBeInTheDocument();
  });

  it("renders 'never' without a lastSeenAt", () => {
    const fresh: ProviderRef = {
      ...mac,
      lastSeenAt: null,
    };
    render(<PairedMachinesCard providers={[fresh]} nowMs={NOW_MS} />);
    const lastSeen = screen.getByTestId("paired-machine-last-seen");
    expect(lastSeen).toHaveTextContent("never");
  });

  it("shows system, processor and memory once the daemon has reported them", () => {
    const lines = (hostInfo: ProviderRef["hostInfo"]) => {
      const { unmount } = render(
        <PairedMachinesCard providers={[{ ...mac, hostInfo }]} nowMs={NOW_MS} />,
      );
      const said = screen.getAllByTestId("paired-machine-host").map((l) => l.textContent);
      unmount();
      return said;
    };
    expect(
      lines({
        platform: "PLATFORM_MACOS",
        architecture: "ARCHITECTURE_ARM64",
        osVersion: "macOS 26.5.1 Tahoe",
        daemonVersion: "0.1.4",
        totalMemoryMib: "16384",
        cpuModel: "Apple M1",
        cpuLogicalCores: 8,
      }),
    ).toEqual([
      "macOS 26.5.1 Tahoe · arm64 · iogrid 0.1.4",
      "Apple M1 · 8 processors · 16 GB memory",
    ]);
    // What the machine does not say is left out.
    expect(
      lines({ platform: "PLATFORM_LINUX", totalMemoryMib: "15900", cpuLogicalCores: 1 }),
    ).toEqual(["Linux", "1 processor · 16 GB memory"]);
  });

  it("shows nothing of a machine that has not reported it (no 'Unknown')", () => {
    const empty: ProviderRef = {
      ...mac,
      hostInfo: {
        ...mac.hostInfo,
        osVersion: "",
        daemonVersion: "",
        totalMemoryMib: "0",
        cpuModel: "",
        cpuLogicalCores: 0,
      },
    };
    render(<PairedMachinesCard providers={[mac, empty]} nowMs={NOW_MS} />);
    expect(screen.queryByTestId("paired-machine-host")).toBeNull();
  });

  it("renders status='Pairing' for UNSPECIFIED instead of hiding the row", () => {
    const pairing: ProviderRef = { ...mac, status: "PROVIDER_STATUS_UNSPECIFIED" };
    render(<PairedMachinesCard providers={[pairing]} nowMs={NOW_MS} />);
    const badge = screen.getByTestId("paired-machine-status");
    expect(badge).toHaveTextContent(/Pairing/i);
    expect(badge).toHaveAttribute("data-status", "neutral");
    // Row still renders the daemon's name even when status is unknown.
    expect(screen.getByText("Studio Mac")).toBeInTheDocument();
  });

  it("preserves row order from the providers array", () => {
    const second: ProviderRef = {
      ...mac,
      id: { value: "11111111-2222-3333-4444-555555555555" },
      displayName: "Attic Mac mini",
    };
    render(
      <PairedMachinesCard providers={[mac, second]} nowMs={NOW_MS} />,
    );
    const list = screen.getByTestId("paired-machines-card").querySelector("ul");
    expect(list).not.toBeNull();
    const items = within(list!).getAllByRole("listitem");
    expect(items[0]).toHaveTextContent("Studio Mac");
    expect(items[1]).toHaveTextContent("Attic Mac mini");
  });
});
