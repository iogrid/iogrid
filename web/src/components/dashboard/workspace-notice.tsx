import * as React from "react";
import Link from "next/link";
import { usePathname } from "next/navigation";
import { Button } from "@/components/ui/button";
import { NOT_YOURS } from "@/lib/use-workspace";

/** Shown in place of a page that needs the workspace, until it is known. */
export function WorkspaceNotice({ error }: { error: string | null }) {
  const pathname = usePathname();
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
  if (error === NOT_YOURS) {
    return (
      <div
        role="alert"
        className="rounded-md border border-border bg-card p-6"
        data-testid="workspace-not-yours"
      >
        <h2 className="text-lg font-semibold">{NOT_YOURS}</h2>
        <p className="mt-1 text-sm text-muted-foreground">
          Perhaps you are signed in with another address.{" "}
          <Link href={pathname} className="underline">
            Go to your own workspace
          </Link>
        </p>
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
