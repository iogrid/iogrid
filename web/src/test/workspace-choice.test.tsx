import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { render, screen } from "@testing-library/react";
import "@testing-library/jest-dom/vitest";

const OWN = "11111111-1111-4111-8111-111111111111";
const OTHER = "22222222-2222-4222-8222-222222222222";

let address = "";
vi.mock("next/navigation", () => ({
  usePathname: () => "/customer/api-keys",
  useSearchParams: () => new URLSearchParams(address),
}));

const both = [
  { id: OWN, name: "the first" },
  { id: OTHER, name: "the second" },
];

/** A page with everything that knows the workspace, after a fresh load. */
async function open(search: string, workspaces = both) {
  address = search;
  vi.stubGlobal("fetch", async () =>
    Response.json({ workspace_id: OWN, workspaces }),
  );
  vi.resetModules();
  const { useWorkspace } = await import("@/lib/use-workspace");
  const { WorkspaceChoice } = await import("@/components/dashboard/workspace-choice");
  const { WorkspaceNotice } = await import("@/components/dashboard/workspace-notice");
  const { PersonaSidebar } = await import("@/components/layout/persona-sidebar");
  function Page() {
    const { id, error } = useWorkspace();
    return id ? <p data-testid="shown">{id}</p> : <WorkspaceNotice error={error} />;
  }
  render(
    <>
      <PersonaSidebar title="Customer" items={[{ href: "/customer/usage", label: "Usage" }]} />
      <WorkspaceChoice>
        <Page />
      </WorkspaceChoice>
    </>,
  );
}

const link = (name: RegExp) => screen.getByRole("link", { name });

describe("the workspace of the customer pages", () => {
  beforeEach(() => {
    document.body.innerHTML = "";
  });
  afterEach(() => vi.unstubAllGlobals());

  it("is the first one, and the others can be chosen", async () => {
    await open("");
    expect(await screen.findByTestId("shown")).toHaveTextContent(OWN);
    expect(link(/the first/)).toHaveAttribute("aria-current", "true");
    expect(link(/the second/)).not.toHaveAttribute("aria-current");
    expect(link(/the second/)).toHaveAttribute(
      "href",
      `/customer/api-keys?workspace=${OTHER}`,
    );
    expect(link(/Usage/)).toHaveAttribute("href", "/customer/usage");
  });

  it("is the one in the address, also on the next page", async () => {
    await open(`workspace=${OTHER}`);
    expect(await screen.findByTestId("shown")).toHaveTextContent(OTHER);
    expect(link(/the second/)).toHaveAttribute("aria-current", "true");
    expect(link(/Usage/)).toHaveAttribute(
      "href",
      `/customer/usage?workspace=${OTHER}`,
    );
  });

  it("is never one of somebody else", async () => {
    await open("workspace=33333333-3333-4333-8333-333333333333");
    expect(await screen.findByTestId("workspace-not-yours")).toBeVisible();
    expect(screen.queryByTestId("shown")).toBeNull();
    expect(link(/your own workspace/)).toHaveAttribute("href", "/customer/api-keys");
  });

  it("is no question for a person with one", async () => {
    await open("", both.slice(0, 1));
    expect(await screen.findByTestId("shown")).toHaveTextContent(OWN);
    expect(screen.queryByRole("navigation")).toBeNull();
  });
});
