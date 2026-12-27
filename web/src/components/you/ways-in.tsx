"use client";

import * as React from "react";
import { Button, Row, Rows, Section, Sheet, useSay } from "@/design";
import { ApiError, browserApi } from "@/lib/api";
import { identifierKindLabel, protoEnumName, IdentifierKindNames } from "@/lib/proto-enum";
import type { Identifier, MeResponse } from "@/lib/types";
import { useFresh } from "@/lib/use-while-seen";

/** `kind` is a name or a number; what is shown has three spellings on the wire (#371, #801). */
const read = (i: Identifier) => {
  const kind = protoEnumName(i.kind, IdentifierKindNames);
  const mail = i.verifiedEmail ?? i.verified_email;
  return {
    id: i.id?.value ?? "",
    name: identifierKindLabel(i.kind),
    mail,
    shown: mail || i.subject || i.value || "",
    byMail: kind === "IDENTIFIER_KIND_MAGIC_LINK",
    wallet: kind === "IDENTIFIER_KIND_SOLANA",
    confirmed: Boolean(mail) || i.verified === true,
  };
};
type Way = ReturnType<typeof read>;

const ending = (address: string) => (address.length > 8 ? `ends in ${address.slice(-4)}` : address);

/** What is different afterwards. Whoever signs in with an address that another way has too is the same person. */
function after(way: Way, others: Way[]): string {
  if (way.wallet) return "It goes from this list. Nothing changes for the wallet, and none of your GRID moves.";
  const same = others.find((o) => o.mail && o.mail === way.mail);
  if (way.byMail) {
    return same
      ? `${same.name} has the same address. Whoever signs in with a code to it is still you, and it then stands here again.`
      : `${way.shown} then no longer opens this account.`;
  }
  const mail = others.find((o) => o.byMail && o.mail);
  return `${way.name} then never opens this account again.${mail ? ` A code to ${mail.mail} still does.` : ""}`;
}

/** What opens this account, and the way to take one of it away. */
export function WaysIn() {
  const { value: me, failed, set, ask } = useFresh<MeResponse>("/api/v1/me");
  const say = useSay();
  const [asked, setAsked] = React.useState<Way | null>(null);
  const [open, setOpen] = React.useState(false);
  const [busy, setBusy] = React.useState(false);
  const [mistake, setMistake] = React.useState("");

  const all = (me?.identifiers ?? []).map(read);
  const ways = all.filter((w) => !w.wallet);
  const others = asked ? ways.filter((w) => w.id !== asked.id) : [];

  const remove = async (way: Way) => {
    setBusy(true);
    try {
      await browserApi().del(`/api/v1/me/identifiers/${way.id}`);
      if (me) set({ ...me, identifiers: me.identifiers.filter((i) => i.id?.value !== way.id) });
      say("Removed.");
    } catch (e) {
      setMistake(
        e instanceof ApiError && e.code === "last_identifier"
          ? "Nothing is removed: it is your only way in."
          : "We do not know if it is removed. Here is what we see now.",
      );
    } finally {
      ask();
      setBusy(false);
      setOpen(false);
    }
  };

  return (
    <Section id="identifiers" title="How I sign in">
      {mistake ? (
        <p role="alert" className="needs bad" style={{ marginTop: 16 }}>
          {mistake}
        </p>
      ) : null}
      {!me ? (
        <p role="status" className="soft" style={{ marginTop: 16 }}>
          {failed ? "This list does not answer right now. We ask again by ourselves." : "One moment."}
        </p>
      ) : all.length === 0 ? (
        <p className="soft" style={{ marginTop: 16 }}>
          Nothing stands here yet. A code or a link to your address opens this account.
        </p>
      ) : (
        <Rows label="What opens this account">
          {all.map((way) => (
            <Row
              key={way.id || way.shown}
              title={way.name}
              more={
                <>
                  <span className="break-all">{way.wallet ? ending(way.shown) : way.shown}</span>
                  {way.wallet ? ". From earlier: ioGrid does not use it." : null}
                  {way.byMail && !way.confirmed ? ". Not confirmed yet." : null}
                </>
              }
            >
              {way.id && (way.wallet || ways.length > 1) ? (
                <Button
                  look="line"
                  small
                  about={way.wallet ? `the wallet that ${ending(way.shown)}` : `${way.name}, ${way.shown}`}
                  data-testid="remove-identifier"
                  onClick={() => {
                    setMistake("");
                    setAsked(way);
                    setOpen(true);
                  }}
                >
                  Remove
                </Button>
              ) : (
                <span className="soft">Your only way in</span>
              )}
            </Row>
          ))}
        </Rows>
      )}
      <p className="soft small" style={{ marginTop: 14 }}>
        Google and the code by mail open this same account, as long as the address is the same.
      </p>
      <Sheet
        open={open}
        title={asked?.wallet ? `Remove the wallet that ${ending(asked.shown)}?` : asked?.byMail ? "Remove this address?" : `Remove ${asked?.name}?`}
        onClose={() => setOpen(false)}
      >
        {asked ? (
          <>
            <p className="soft break-words">{after(asked, others)}</p>
            <div className="row" style={{ marginTop: 20 }}>
              <Button onClick={() => setOpen(false)}>Keep it</Button>
              <Button look="line" busy={busy} onClick={() => remove(asked)}>
                Remove
              </Button>
            </div>
          </>
        ) : null}
      </Sheet>
    </Section>
  );
}
