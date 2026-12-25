import { afterEach, describe, expect, it, vi } from "vitest";
import { render, screen } from "@testing-library/react";
import "@testing-library/jest-dom/vitest";

import { ProviderList } from "@/app/providers/provider-list";

afterEach(() => vi.unstubAllGlobals());

describe("ProviderList", () => {
  it("says what each machine is", async () => {
    // As ListProviders answers: what is empty is not in it.
    const providers = [
      {
        id: { value: "11111111-0000-4000-8000-000000000001" },
        displayName: "Studio Mac",
        hostInfo: {
          platform: "PLATFORM_MACOS",
          architecture: "ARCHITECTURE_ARM64",
          osVersion: "macOS 26.5.1 Tahoe",
          daemonVersion: "0.1.4",
          totalMemoryMib: "16384",
          cpuModel: "Apple M1",
          cpuLogicalCores: 8,
        },
      },
      {
        id: { value: "11111111-0000-4000-8000-000000000002" },
        displayName: "Old laptop",
        hostInfo: {},
      },
    ];
    const answer = (url: string) =>
      Promise.resolve(
        Response.json(url.endsWith("/list") ? { providers } : { summary: {} }),
      );
    vi.stubGlobal("fetch", vi.fn(answer));
    render(<ProviderList />);

    expect(await screen.findByText("Studio Mac")).toBeInTheDocument();
    const machines = screen.getAllByTestId("machine");
    expect(machines[0]).toHaveTextContent(
      "macOS 26.5.1 Tahoe · arm64 · iogrid 0.1.4Apple M1 · 8 processors · 16 GB memory",
    );
    expect(machines[1]).toBeEmptyDOMElement();
  });
});
