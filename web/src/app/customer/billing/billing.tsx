"use client";

import { WorkspaceNotice } from "@/components/dashboard/workspace-notice";
import { useWorkspace } from "@/lib/use-workspace";
import { Balance } from "./balance";
import { BuyTokens, Returned } from "./buy-tokens";
import { useShop } from "./shop";

/** The tokens of a workspace: what is there, what became of them, and how to buy more. */
export function Billing() {
  const { id: workspace, error } = useWorkspace();
  const { shop, returned, failed, again } = useShop(workspace);
  if (!workspace) return <WorkspaceNotice error={error} />;
  // Changes when a purchase has come into the balance, or has gone out of it again.
  const moved = shop?.topups.map((t) => `${t.added}-${t.taken_back}`).join() ?? "";
  return (
    <div className="space-y-6">
      {returned ? <Returned top={returned} /> : null}
      <Balance key={workspace} workspace={workspace} moved={moved} sells={shop?.sells ?? false} />
      <BuyTokens workspace={workspace} shop={shop} failed={failed} again={again} />
    </div>
  );
}
