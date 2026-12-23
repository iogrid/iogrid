import * as React from "react";
import { Button } from "@/components/ui/button";

/** Shown in place of a page that needs the workspace, until it is known. */
export function WorkspaceNotice({ error }: { error: string | null }) {
  if (!error) {
    return (
      <div
        className="rounded-md border border-border p-8 text-center text-sm text-muted-foreground"
        data-testid="workspace-loading"
      >
        Setting up your workspace…
      </div>
    );
  }
  return (
    <div
      role="alert"
      className="rounded-md border border-border bg-card p-6"
      data-testid="workspace-unavailable"
    >
      <h2 className="text-lg font-semibold">
        Your workspace is not available right now
      </h2>
      <p className="mt-1 text-sm text-muted-foreground">
        Nothing is lost. Please try again in a few minutes. ({error})
      </p>
      <Button
        className="mt-4"
        variant="outline"
        onClick={() => window.location.reload()}
      >
        Try again
      </Button>
    </div>
  );
}
