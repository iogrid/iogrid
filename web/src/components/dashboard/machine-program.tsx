"use client";

import Link from "next/link";
import { toast } from "sonner";
import { useCall } from "@/components/dashboard/ask-first";
import { Button } from "@/components/ui/button";
import { browserApi } from "@/lib/api";
import { formatMoment } from "@/lib/format";
import type { MachineProgram as Program } from "@/lib/types";

/** What is with the newer version, in the words of `iogridd status`. */
function progress({ state, why, customers, wanted }: Program): string {
  const version = `Version ${wanted?.version}`;
  switch (state) {
    case "failed":
      return `${version} does not run on it: ${why}. The one before goes on, and ioGrid has a look.`;
    case "installing":
      return `${version} takes over now. That takes a minute or two.`;
    case "waiting":
      return customers > 0 && !wanted?.now
        ? `${version} is here. It takes over when nobody uses the machine; now ${customers} do.`
        : `${version} takes over now.`;
    case "fetching":
      return why ? `${version} is not here yet: ${why}. It tries again by itself.` : `${version} is on its way.`;
    default:
      return wanted?.go ? `${version} comes now.` : `${version} is there.`;
  }
}

/**
 * Which version of the program a machine has, and the next one: its owner takes it with one
 * button, or once for all. ioGrid can also set a time for it (docs/adr/0012). Nothing for a
 * program from before that: MachineServices says how he updates it.
 */
export function MachineProgram({
  program,
  id,
  name,
  onChange,
}: {
  program?: Program;
  id: string;
  name: string;
  onChange: () => void;
}) {
  const call = (body: object, said: string) => ({
    call: () => browserApi().post(`/api/v1/provide/machines/${encodeURIComponent(id)}/program`, body),
    done: () => {
      toast.success(said);
      onChange();
    },
  });
  const wanted = program?.wanted;
  const now = call({ version: wanted?.version }, `${name} gets it, and changes when nobody uses it.`);
  const always = call(
    { always: !program?.always },
    program?.always ? `${name} asks you before each new version.` : `${name} gets each new version by itself.`,
  );
  const update = useCall(now.call, now.done);
  const change = useCall(always.call, always.done);
  if (!program || program.state === "old") return null;

  return (
    <div className="space-y-2 py-1" data-testid="machine-program">
      {wanted ? (
        <p>
          {progress(program)} {wanted.what}
        </p>
      ) : (
        <p>The program on it is up to date.</p>
      )}
      {wanted?.by && !program.refused ? (
        <p className="font-medium">Without it this machine gets no orders from {formatMoment(wanted.by)} on.</p>
      ) : null}
      {wanted && !wanted.go && program.can ? (
        <div className="flex flex-wrap items-center gap-x-3 gap-y-1">
          <Button size="sm" onClick={update.run} disabled={update.busy} aria-label={`Update ${name} now`}>
            {update.busy ? "One moment…" : "Update now"}
          </Button>
          <span className="text-muted-foreground">
            It changes when the last customer has ended. Nothing is switched on by it.
          </span>
        </div>
      ) : null}
      {wanted && !program.can ? (
        <p>
          To get it, run the command of the{" "}
          <Link href="/onboard" className="underline">
            installation
          </Link>{" "}
          there again, without a code.
        </p>
      ) : null}
      {update.failed}
      {program.can ? (
        <label className="flex items-center gap-2">
          <input type="checkbox" checked={program.always} onChange={change.run} disabled={change.busy} />
          Always update {name} by itself, when nobody uses it
        </label>
      ) : null}
      {change.failed}
    </div>
  );
}
