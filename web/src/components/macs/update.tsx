"use client";

import { Button, Row, Section, Switch, useSay } from "@/design";
import type { HomeMac } from "@/lib/home/answer";
import { kind, onThatDay } from "@/lib/home/macs";
import { onMachine } from "@/lib/home/use-pauses";
import type { MachineProgram } from "@/lib/types";
import { CopyLine, useCall } from "./parts";

/** The installer once more. It needs no code on a machine that is in the account. */
export function installLine({ mac, about }: HomeMac, settings = ""): string {
  const at = `${window.location.origin}/install`;
  if (!mac && /windows/i.test(about.system ?? about.program?.platform ?? "")) return `iwr -useb ${at}/win | iex`;
  return `curl -fsSL ${at}/${mac ? "mac" : "linux"} | ${settings}sh`;
}

/** The program begins its words small, and without a full stop. */
const sentence = (text: string) => `${text.charAt(0).toUpperCase()}${text.slice(1).replace(/\.$/, "")}.`;

/** How far the newer version is. */
function told({ state, why, customers, wanted }: MachineProgram): [title: string, text?: string] {
  const version = `Version ${wanted?.version}`;
  switch (state) {
    case "failed":
      return [`${version} does not run on it.`, `${sentence(why ?? "")} The one before goes on, and we have a look.`];
    case "installing":
      return [`${version} takes over now.`, "That takes a minute or two."];
    case "waiting":
      return customers > 0 && !wanted?.now
        ? [`${version} is on it.`, `It takes over when nobody uses it. Now ${customers === 1 ? "one person does" : `${customers} do`}.`]
        : [`${version} takes over now.`];
    case "fetching":
      return why ? [`${version} is not on it yet.`, `${sentence(why)} It tries again by itself.`] : [`${version} is on its way to it.`];
    default:
      return wanted?.go ? [`${version} comes now.`] : [`${version} is there.`];
  }
}

/**
 * A new version of the program: its owner takes it with one button where the program can change itself, and ioGrid can
 * set a time for it (docs/adr/0012 and 0029). `switches`: see programHasSwitches(): without them there is no newer one for an old program.
 */
export function NewVersion({ mac, switches, again }: { mac: HomeMac; switches: boolean; again: () => void }) {
  const say = useSay();
  const { program, older } = mac.about;
  const wanted = program?.wanted;
  const update = useCall(
    () => onMachine.post(mac.id, "program", { version: wanted?.version }),
    () => {
      say(`${mac.name} gets it, and takes it over when nobody uses it.`);
      again();
    },
  );
  if (mac.state === "silent" || mac.state === "stopped") return null;

  if (!program || program.state === "old") {
    if (!switches || !older) return null;
    return (
      <Section>
        <div className="card">
          <h2 className="h3">A new version of ioGrid is there for it.</h2>
          <p className="soft">It brings a switch for each thing that it may do. The one that it has now passes on the internet traffic of others as long as it runs. Run this line once in its Terminal. Nothing is switched on by it.</p>
          <div className="mt-3 grid justify-items-start gap-3">
            <CopyLine text={installLine(mac)} small />
          </div>
        </div>
      </Section>
    );
  }
  if (!wanted) return null;

  const [title, text] = told(program);
  const mine = !wanted.go && program.can;
  return (
    <Section>
      <div className="card" data-testid="new-version">
        <div className="upd">
          <div className="w" role="status">
            <b>{title}</b>
            <span>
              {[wanted.what, text, mine ? `It takes over when nobody uses the ${kind(mac)}: a build goes to its end, an open phone closes for it. Nothing is switched on by it.` : ""].filter(Boolean).join(" ")}
            </span>
          </div>
          {mine ? (
            <Button about={mac.name} busy={update.busy} onClick={update.run}>
              Update
            </Button>
          ) : null}
        </div>
        {wanted.by && !program.refused ? <p className="mt-2 font-semibold">From {onThatDay(wanted.by)} on it takes no work without it.</p> : null}
        {program.can ? null : (
          <div className="mt-3 grid justify-items-start gap-3">
            <p>To get it, run this line once in its Terminal:</p>
            <CopyLine text={installLine(mac)} small />
          </div>
        )}
        {update.failed}
      </div>
    </Section>
  );
}

/** Whether it takes each new version by itself. Nothing for one that cannot. */
export function ByItself({ mac, again }: { mac: HomeMac; again: () => void }) {
  const say = useSay();
  const program = mac.about.program;
  const always = !!program?.always;
  const change = useCall(
    () => onMachine.post(mac.id, "program", { always: !always }),
    () => {
      say(always ? `You are told of each new version for ${mac.name}, and press Update.` : `${mac.name} takes each new version by itself.`);
      again();
    },
  );
  if (!program?.can) return null;
  return (
    <Row
      title="New versions by themselves"
      more={
        <>
          {always ? "On: it takes them when nobody uses it. An open phone has a day for that, then it closes." : "Off: you are told here, and press Update."}
          {change.failed}
        </>
      }
    >
      <Switch on={always} label={`New versions of ${mac.name} by themselves`} disabled={change.busy} onSwitch={change.run} />
    </Row>
  );
}
