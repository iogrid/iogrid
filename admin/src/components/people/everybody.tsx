"use client";

import * as React from "react";

import { ButtonLink, Head, Row, Rows, Section, Trouble } from "@/design";
import { useNow } from "@/lib/look";
import { ago, count } from "@/lib/words";

import { asking, notHereYet, people, useWishes, writeTo } from "../asked/people";
import { useMacs, waiting } from "../macs/macs";
import { useBalances } from "../money/balances";
import { useReceipts } from "../money/receipts";
import { useWaitingMoney } from "../money/waiting-money";
import { search } from "./find";
import { useRequests, waitWords } from "./requests";
import { Find, Results } from "./search";

/** People: look for one, or for something of theirs; and who may come in and was not here yet. */
export function Everybody() {
  const now = useNow();
  const wishes = useWishes();
  const macs = useMacs();
  const balances = useBalances();
  const { look: receipts } = useReceipts();
  const money = useWaitingMoney();
  const requests = useRequests();
  // What was typed on Today comes along. It is taken after the first draw, so that this draws what the server drew.
  const [text, setText] = React.useState("");
  const [start, setStart] = React.useState("");
  React.useEffect(() => {
    const typed = search.take();
    if (!typed) return;
    setStart(typed);
    setText(typed);
  }, []);

  const everybody = wishes.data && people(wishes.data.wishes);
  const expected = everybody && notHereYet(everybody);
  const ask = everybody && asking(everybody).length;
  const wait = macs.data && waiting(macs.data.macs).length;
  const all = macs.data && macs.data.macs.filter((m) => !m.removedAt).length;

  return (
    <>
      <Head title="People" lead="Everybody, their Macs and their balances.">
        <Find key={start} start={start} onFind={setText} />
      </Head>
      <div className="sec end">
        {text ? (
          <Results text={text} macs={macs} balances={balances} receipts={receipts} money={money} />
        ) : (
          <>
            <Rows>
              <Row title="Who asked" more={ask === null ? "Who left an address at the website" : `${ask === 0 ? "Nobody waits" : count(ask, "person waits", "people wait")} for an invitation`}>
                <ButtonLink href="/people/asked" look="line" small about="who asked">
                  Open
                </ButtonLink>
              </Row>
              <Row
                title="Macs"
                more={all === null ? "Every machine that was added" : `${count(all, "machine")}${macs.data?.more ? " or more" : ""}. ${wait === 0 ? "Nobody waits for a yes" : `${wait} ${wait === 1 ? "waits" : "wait"} for a yes`}`}
              >
                <ButtonLink href="/people/macs" look="line" small about="the Macs">
                  Open
                </ButtonLink>
              </Row>
              <Row title="Balances" more="What is there and what is held now, and money to write down">
                <ButtonLink href="/people/balances" look="line" small about="the balances">
                  Open
                </ButtonLink>
              </Row>
              <Row
                title="Requests about personal data"
                more={requests.data ? waitWords(requests.data.requests, now) : requests.error ? `They could not be loaded: ${requests.error}` : "Who wants to see their data, or that we erase it"}
              >
                <ButtonLink href="/people/requests" look="line" small about="the requests about personal data">
                  Open
                </ButtonLink>
              </Row>
            </Rows>
            <Section title="Invited, not here yet" style={{ marginTop: 44 }}>
              {wishes.error ? <Trouble>Who is invited could not be loaded: {wishes.error}</Trouble> : null}
              {expected ? (
                <>
                  <p className="soft none">
                    {expected.length ? "Of those who asked at the website." : "Everybody who asked at the website and was invited has been here."} Whoever was invited without
                    asking is found by the address.
                  </p>
                  <ul className="list">
                    {expected.map((p) => (
                      <Row key={p.mail} title={p.mail} more={`Asked ${ago(p.since, now)}.`}>
                        <a className="txt" href={writeTo(p.mail)} aria-label={`Write to ${p.mail}`}>
                          Write
                        </a>
                      </Row>
                    ))}
                  </ul>
                </>
              ) : null}
            </Section>
          </>
        )}
      </div>
    </>
  );
}
