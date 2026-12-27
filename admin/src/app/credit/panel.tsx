"use client";

import * as React from "react";
import { toast } from "sonner";

import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { ApiError, browserApi } from "@/lib/api";
import { formatRelativeTime } from "@/lib/format";
import { formatGrid, parseGrid } from "@/lib/grid";

import { WriteDown } from "@/components/money/waiting-money";

type Account = {
  workspace_id: string;
  available: string;
  reserved: string;
  /** What came in from what its owner has earned. Not from a billing-svc before that went into a balance. */
  earned?: string;
  frozen_at?: string;
  frozen_why?: string;
  updated_at: string;
};
type Hold = {
  build_id: string;
  workspace_id: string;
  reserved: string;
  charged: string;
  created_at: string;
};
type Overview = { accounts: Account[]; open_holds: Hold[] };

const UUID = "[0-9a-fA-F]{8}(-[0-9a-fA-F]{4}){3}-[0-9a-fA-F]{12}";
const BUILD = "[0-9a-fA-F]{32}";
const clean = (id: string) => id.trim().toLowerCase();

/**
 * Gives credit and takes it back, gives the charge of a build back, freezes a workspace,
 * writes money down that came to our wallet, and shows the balances and the holds that are still
 * open. What waits for a decision stands on Today.
 */
export function CreditPanel() {
  const [data, setData] = React.useState<Overview | null>(null);
  const [error, setError] = React.useState<string | null>(null);
  const [workspace, setWorkspace] = React.useState("");
  const [build, setBuild] = React.useState("");

  const load = React.useCallback(async () => {
    try {
      setData(await browserApi().get<Overview>("/api/v1/admin/credit"));
      setError(null);
    } catch (e) {
      setError((e as Error).message);
    }
  }, []);
  React.useEffect(() => void load(), [load]);

  const account = data?.accounts.find((a) => a.workspace_id === clean(workspace));

  return (
    <div className="space-y-8">
      <div className="grid grid-cols-1 gap-4 lg:grid-cols-2 2xl:grid-cols-4">
        <AmountForm entry={GIVE} workspace={workspace} setWorkspace={setWorkspace} account={account} known={data !== null} done={load} />
        <AmountForm entry={TAKE} workspace={workspace} setWorkspace={setWorkspace} account={account} known={data !== null} done={load} />
        <RefundForm build={build} setBuild={setBuild} done={load} />
        <FreezeForm workspace={workspace} setWorkspace={setWorkspace} account={account} done={load} />
      </div>

      <Card>
        <CardHeader>
          <CardTitle>Write money down</CardTitle>
        </CardHeader>
        <CardContent>
          <WriteDown />
        </CardContent>
      </Card>

      {error ? (
        <p
          role="alert"
          className="rounded-md border border-bad bg-bad-pale p-3 text-sm text-ink"
        >
          Could not load the balances: {error}
        </p>
      ) : null}
      {data === null ? (
        error ? null : <p className="text-sm text-muted-foreground">Loading balances…</p>
      ) : (
        <>
          <Table
            title="Balances"
            note="The frozen workspaces, then the 200 that changed last."
            empty="No workspace has had credit yet."
            head={["Workspace", "Available", "Held by builds", "Came in as earned", "Last change", ""]}
            rows={data.accounts.map((a) => ({
              key: a.workspace_id,
              cells: [
                <>
                  <span className="font-mono">{a.workspace_id}</span>
                  {a.frozen_at ? (
                    <span className="block text-bad">
                      Frozen {formatRelativeTime(a.frozen_at)}: {a.frozen_why}
                    </span>
                  ) : null}
                </>,
                formatGrid(a.available),
                formatGrid(a.reserved),
                formatGrid(a.earned ?? "0"),
                formatRelativeTime(a.updated_at),
                <Choose key="choose" what={a.workspace_id} onClick={() => setWorkspace(a.workspace_id)} />,
              ],
            }))}
          />
          <Table
            title="Open holds"
            note="Credit that a build holds until it ends, the oldest first, at most 100. After three days there is an alarm about it."
            empty="No build holds credit."
            head={["Build", "Workspace", "Holds", "Since", ""]}
            rows={data.open_holds.map((h) => ({
              key: h.build_id,
              cells: [
                <span key="build" className="font-mono">{h.build_id}</span>,
                <span key="workspace" className="font-mono">{h.workspace_id}</span>,
                formatGrid(h.reserved),
                formatRelativeTime(h.created_at),
                <Choose key="choose" what={h.build_id} onClick={() => setBuild(h.build_id)} />,
              ],
            }))}
          />
        </>
      )}
    </div>
  );
}

/** Sends one change, says what became of it, and shows the balances anew. */
function useSend(done: () => Promise<void>) {
  const [busy, setBusy] = React.useState(false);
  async function send(call: () => Promise<string>) {
    setBusy(true);
    try {
      toast.success(await call());
    } catch (e) {
      toast.error((e as Error).message);
    }
    await done();
    setBusy(false);
  }
  return { busy, send };
}

type WorkspaceProps = {
  workspace: string;
  setWorkspace: (id: string) => void;
  account?: Account;
  done: () => Promise<void>;
};

const GIVE = { title: "Give credit", path: "/api/v1/admin/credit/grants", said: "given" };
const TAKE = {
  title: "Take credit back",
  path: "/api/v1/admin/credit/takebacks",
  said: "taken back",
  note: "At most what the workspace was given. When it is spent already, the balance goes below zero, and new builds wait until it is filled up.",
};

/** Gives an amount to a workspace, or takes it from there. */
function AmountForm({
  entry,
  workspace,
  setWorkspace,
  account,
  known,
  done,
}: WorkspaceProps & { known: boolean; entry: { title: string; path: string; said: string; note?: string } }) {
  // Made when the form opens and kept until the answer is there: a second press, or
  // one more try after a lost connection, books the same entry once.
  const [id, setId] = React.useState(() => crypto.randomUUID());
  const [amount, setAmount] = React.useState("");
  const [reason, setReason] = React.useState("");
  const { busy, send } = useSend(done);

  function submit(e: React.FormEvent) {
    e.preventDefault();
    const units = parseGrid(amount);
    if (!units) {
      toast.error("The amount is a number of GRID above 0, such as 100 or 0.5.");
      return;
    }
    void send(async () => {
      try {
        await browserApi().post(entry.path, {
          id,
          workspace_id: clean(workspace),
          amount: units,
          reason,
        });
      } catch (e) {
        if (!(e instanceof ApiError && e.code === "other_content")) throw e;
        setId(crypto.randomUUID());
        throw new Error("Your last try has arrived after all, with what stood here then. Look at the balance before you send this too.");
      }
      setId(crypto.randomUUID());
      setAmount("");
      setReason("");
      return `${formatGrid(units)} ${entry.said}.`;
    });
  }

  return (
    <Form title={entry.title} onSubmit={submit}>
      <Field label="Workspace" value={workspace} set={setWorkspace} pattern={UUID} />
      {known && new RegExp(`^${UUID}$`).test(workspace.trim()) ? (
        <p className="text-xs text-muted-foreground" data-testid="workspace-balance">
          {account ? `Has ${formatGrid(account.available)} now.` : "Not in the list below. Check the id: nobody else does."}
        </p>
      ) : null}
      <Field label="Amount in GRID" value={amount} set={setAmount} />
      {entry.note ? <p className="text-xs text-muted-foreground">{entry.note}</p> : null}
      <Field label="Reason" value={reason} set={setReason} />
      <Button type="submit" disabled={busy}>{entry.title}</Button>
    </Form>
  );
}

function RefundForm({ build, setBuild, done }: { build: string; setBuild: (id: string) => void; done: () => Promise<void> }) {
  const [reason, setReason] = React.useState("");
  const { busy, send } = useSend(done);

  function submit(e: React.FormEvent) {
    e.preventDefault();
    void send(async () => {
      const hold = await browserApi().post<Hold>(`/api/v1/admin/credit/holds/${clean(build)}/refund`, { reason });
      setBuild("");
      setReason("");
      return hold.charged === "0"
        ? "This build costs nothing: it holds no credit any more."
        : `${formatGrid(hold.charged)} given back, once for this build.`;
    });
  }

  return (
    <Form title="Give the charge of a build back" onSubmit={submit}>
      <Field label="Build" value={build} set={setBuild} pattern={BUILD} />
      <p className="text-xs text-muted-foreground">The whole charge. An open hold ends with this and costs nothing.</p>
      <Field label="Reason" value={reason} set={setReason} />
      <Button type="submit" disabled={busy}>Refund</Button>
    </Form>
  );
}

function FreezeForm({ workspace, setWorkspace, account, done }: WorkspaceProps) {
  const [reason, setReason] = React.useState("");
  const { busy, send } = useSend(done);
  const frozen = Boolean(account?.frozen_at);

  function submit(e: React.FormEvent) {
    e.preventDefault();
    void send(async () => {
      await browserApi().post(`/api/v1/admin/credit/accounts/${clean(workspace)}/freeze`, { frozen: !frozen, reason });
      setReason("");
      return frozen ? "The workspace can build again." : "The workspace is frozen.";
    });
  }

  return (
    <Form title={frozen ? "Unfreeze a workspace" : "Freeze a workspace"} onSubmit={submit}>
      <Field label="Workspace" value={workspace} set={setWorkspace} pattern={UUID} />
      <p className="text-xs text-muted-foreground">
        While it is frozen, no iOS build of it is accepted or started. One that runs goes on and is charged.
      </p>
      <Field label="Reason" value={reason} set={setReason} />
      <Button type="submit" disabled={busy}>{frozen ? "Unfreeze" : "Freeze"}</Button>
    </Form>
  );
}

function Form({ title, onSubmit, children }: { title: string; onSubmit: (e: React.FormEvent) => void; children: React.ReactNode }) {
  return (
    <Card>
      <CardHeader>
        <CardTitle>{title}</CardTitle>
      </CardHeader>
      <CardContent>
        <form aria-label={title} onSubmit={onSubmit} className="space-y-3">
          {children}
        </form>
      </CardContent>
    </Card>
  );
}

function Field({ label, value, set, pattern }: { label: string; value: string; set: (v: string) => void; pattern?: string }) {
  return (
    <label className="block space-y-1 text-sm">
      <span>{label}</span>
      <Input
        type="text"
        required
        value={value}
        onChange={(e) => set(e.target.value)}
        // Pasted ids often bring a space along; it is taken off before they are sent.
        pattern={pattern && `\\s*${pattern}\\s*`}
        className={pattern && "font-mono"}
      />
    </label>
  );
}

function Choose({ what, onClick }: { what: string; onClick: () => void }) {
  return (
    <Button size="sm" variant="outline" aria-label={`Choose ${what}`} onClick={onClick}>
      Choose
    </Button>
  );
}

function Table({
  title,
  note,
  empty,
  head,
  rows,
}: {
  title: string;
  note: string;
  empty: string;
  head: string[];
  rows: { key: string; cells: React.ReactNode[] }[];
}) {
  return (
    <section aria-label={title} className="space-y-3">
      <h2 className="text-sm font-medium uppercase tracking-wide text-muted-foreground">{title}</h2>
      <p className="text-xs text-muted-foreground">{note}</p>
      {rows.length === 0 ? (
        <p className="rounded-md border p-3 text-sm text-muted-foreground">{empty}</p>
      ) : (
        <div className="overflow-x-auto rounded-md border">
          <table className="w-full text-left text-xs">
            <thead className="bg-muted/50">
              <tr>
                {head.map((h) => (
                  <th key={h} className="px-3 py-2 font-medium">{h}</th>
                ))}
              </tr>
            </thead>
            <tbody>
              {rows.map((row) => (
                <tr key={row.key} className="border-t">
                  {row.cells.map((cell, i) => (
                    <td key={head[i]} className="px-3 py-2">{cell}</td>
                  ))}
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
    </section>
  );
}
