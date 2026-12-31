"use client";

import * as React from "react";

import {
  AppSign, Bar, Button, ButtonLink, Choice, Choices, CodeInput, CodeLine, Device, Details, Face, Field, Flow, Foot, GRID, Head,
  HomeDrawing, Input, Ledger, LinkBox, Name, News, OsSign, Phone, PhoneCard, Plate, Progress, Rate, Receipt, Row, Rows, Said,
  Section, Sheet, Shelf, Skip, Stage, Steps, Stepper, Switch, Tag, TopLine, UseBar, useSay,
} from "@/design";

const g = (n: number) => BigInt(Math.round(n * 100)) * (GRID / 100n);

export function AllParts() {
  return (
    <Said>
      <Shown />
    </Said>
  );
}

function Shown() {
  const say = useSay();
  const [open, setOpen] = React.useState(false);
  const [on, setOn] = React.useState(true);
  const [n, setN] = React.useState(100);
  const [code, setCode] = React.useState("204");
  return (
    <div className="io">
      <Skip />
      <TopLine me="Sam" left="#0a1330" right="#fff" />
      <Bar macs={{ name: "Mac mini", says: "earns", on: true }} phones={{ name: "My iPhone", says: "is open", on: true }} balance={g(178)} here="balance" />
      <main id="page" className="has-bar">
        <h1 className="vh">The parts</h1>
        <Stage
          in={{
            tone: "sun",
            on: true,
            children: (
              <>
                <News href="/parts">
                  <Name>Mac mini</Name> is earning.
                </News>
                <div className="lane">
                  <span className="macl" style={{ fontSize: 120 }}>
                    <OsSign os="mac" />
                  </span>
                  <Flow kind="i" on />
                </div>
                <Rate nano={g(0.43)}>Somebody’s phone, 14 minutes so far.</Rate>
                <div className="acts row">
                  <Button look="line" small about="Mac mini">
                    Pause
                  </Button>
                  <ButtonLink look="word" href="/parts">
                    A new version is ready
                  </ButtonLink>
                </div>
              </>
            ),
          }}
          out={{
            tone: "night",
            on: true,
            children: (
              <>
                <News href="/parts">
                  <Name>My iPhone</Name> is open.
                </News>
                <div className="lane">
                  <Flow kind="o" on />
                  <Shelf label="My phones">
                    <PhoneCard name="My iPhone" says="Open" picture={<Phone kind="ios" size={3} apps={["Shopping list", "Notes"]} />}>
                      <ButtonLink small href="/parts" about="My iPhone">
                        Go in
                      </ButtonLink>
                    </PhoneCard>
                    <PhoneCard name="My Android" says="Paused" picture={<Phone kind="android" size={3} state="paused" apps={["Notes"]} />}>
                      <ButtonLink small href="/parts" about="My Android">
                        Open
                      </ButtonLink>
                    </PhoneCard>
                  </Shelf>
                </div>
                <Rate nano={g(-0.5)}>Never more than 24.2 a day.</Rate>
              </>
            ),
          }}
        >
          <Plate
            balance={g(178)}
            bought={g(100)}
            earned={g(78)}
            coming={g(5.95)}
            dollars="14.24 dollars"
            testMoney
            actions={
              <>
                <ButtonLink look="line" small href="/parts">
                  Buy
                </ButtonLink>
                <ButtonLink look="line" small href="/parts">
                  Send
                </ButtonLink>
              </>
            }
            below={
              <>
                <span>Two things are on.</span>
                <Button look="word">Pause all</Button>
              </>
            }
          />
        </Stage>

        <Section title="Long numbers">
          <div className="row" style={{ marginTop: 20, alignItems: "flex-start" }}>
            {[24.36, 1240, 12523.67, 1234745.89].map((n) => (
              <div key={n} className="card" style={{ width: 320, maxWidth: "100%" }}>
                <Plate balance={g(n)} testMoney dollars="as an example" />
              </div>
            ))}
          </div>
        </Section>

        <Section title="Fields">
          <div style={{ display: "grid", gap: 12, marginTop: 20 }}>
            {(["sun", "night", "bad", "ink"] as const).flatMap((tone) =>
              [false, true].map((full) => (
                <Field key={`${tone}${full}`} tone={tone} on={full} as="div" style={{ padding: 22, borderRadius: 22 }}>
                  <div className="row between">
                    <b>
                      {tone}
                      {full ? ", on" : ""} <span className="soft">and its second text</span>
                    </b>
                    <span className="row">
                      <Button small>Full</Button>
                      <Button small look="line">
                        Line
                      </Button>
                      <Button look="word">A word</Button>
                    </span>
                  </div>
                </Field>
              )),
            )}
          </div>
        </Section>

        <Section title="Buttons">
          <div className="row" style={{ marginTop: 20 }}>
            <Button onClick={() => say("Mac mini is paused. It takes no work until you say so.")}>Say something</Button>
            <Button look="line" onClick={() => setOpen(true)}>
              Ask something
            </Button>
            <Button busy>Buy 100 GRID</Button>
            <Button disabled>Not now</Button>
            <Button small>Small</Button>
            <Button look="word">A word</Button>
          </div>
        </Section>

        <Section title="To choose and to write">
          <div className="two" style={{ marginTop: 20 }}>
            <Choices label="Which phone?">
              <Choice name="kind" value="android" title="Android" more="Opens in 40 seconds" defaultChecked />
              <Choice name="kind" value="ios" title="iPhone" more="iPhones are not open for your account yet." disabled />
            </Choices>
            <div style={{ display: "grid", gap: 22 }}>
              <Input label="Your mail address" placeholder="person@example.com" hint="We send a code there." />
              <Input label="Your mail address" defaultValue="person" mistake="This is not a mail address." />
              <CodeInput label="The code from the mail" value={code} onValue={setCode} />
              <div className="row">
                <Switch on={on} label="Android phones" onSwitch={setOn} /> Android phones
                <Switch on={false} label="iPhones" /> iPhones
              </div>
              <Stepper value={n} min={10} max={1000} step={10} of="GRID" onValue={setN} />
            </div>
          </div>
        </Section>

        <Section title="In and out" more={<ButtonLink look="word" href="/parts">All of it</ButtonLink>}>
          <Ledger
            lines={[
              { id: "1", amount: g(100), then: g(178), title: "Bought", more: "8.00 dollars, paid with Ping", when: "Today, 09:12", link: { href: "/parts", word: "receipt" } },
              { id: "2", amount: g(-10.2), then: g(78), title: "My iPhone", more: "Open for 40 minutes", when: "Yesterday, 20:43" },
              { id: "3", amount: g(11.9), then: g(88.2), title: "Mac mini", more: "Built an app, 28 minutes", when: "Yesterday, 18:10" },
            ]}
          />
        </Section>

        <Section title="Rows">
          <Rows>
            <Row mark="in" title="What a Mac earns comes in" more="85 % of what others pay for it." />
            <Row mark="out" title="What you use goes out" more="A phone takes 0.5 GRID a minute." />
            <Row picture={<AppSign name="Shopping list" />} title="Shopping list, shown to 3 people" more="14 minutes, 7 GRID">
              <Button look="line" small>
                End it
              </Button>
            </Row>
            <Row picture={<Face name="Sam" />} title="Sam" more="Uses phones and builds">
              <UseBar part={0.6} />
            </Row>
            <Row title="The VPN" more="Your internet through a home elsewhere.">
              <Tag>Not open yet</Tag>
            </Row>
          </Rows>
        </Section>

        <Section title="Small ones">
          <div className="two" style={{ marginTop: 20 }}>
            <div style={{ display: "grid", gap: 20 }}>
              <Progress label="Mac mini gets ready" value={42} />
              <Steps steps={["Paid at Ping", "On its way to us", "In your balance"]} now={1} />
              <LinkBox address="iogrid.org/t#k7">
                <Button small>Copy</Button>
              </LinkBox>
              <CodeLine>curl -fsSL https://iogrid.org/install | sh</CodeLine>
            </div>
            <div>
              <Receipt facts={[{ name: "Bought", value: "100 GRID" }, { name: "Paid", value: "8.00 dollars" }]} />
              <Details title="Does it slow my Mac down?">It pauses while you use it.</Details>
              <Details title="And when I need it myself?" open>
                One press, and it takes no work.
              </Details>
            </div>
          </div>
        </Section>

        <Section title="Drawings">
          <div className="row" style={{ marginTop: 20, alignItems: "flex-end" }}>
            <span className="row" style={{ fontSize: 72 }}>
              {(["win", "linux", "mac", "android"] as const).map((os) => (
                <OsSign key={os} os={os} />
              ))}
              <OsSign os="mac" mark="paused" />
              <OsSign os="mac" mark="silent" />
              {(["mini", "laptop", "imac", "studio"] as const).map((box) => (
                <Device key={box} os="mac" box={box} />
              ))}
              {(["win", "linux", "ios", "android"] as const).map((os) => (
                <Device key={os} os={os} />
              ))}
              <Device os="win" box="laptop" mark="paused" />
            </span>
            <HomeDrawing />
            <Phone size={2} kind="ios" state="starts" />
            <Phone size={2} state="new" />
          </div>
        </Section>

        <Head tone="bad" title="Mac mini is silent." lead="No sign since 09:12. It sleeps, is off, or has no internet." back={{ href: "/parts", word: "My computers" }} />
        <Foot />
      </main>
      <Sheet open={open} title="Take My Android away?" onClose={() => setOpen(false)}>
        <p>Everything on it goes with it, and nobody can bring it back.</p>
        <div className="row" style={{ marginTop: 20 }}>
          <Button onClick={() => setOpen(false)}>Keep it</Button>
          <Button look="line" onClick={() => setOpen(false)}>
            Take it away
          </Button>
        </div>
      </Sheet>
    </div>
  );
}
