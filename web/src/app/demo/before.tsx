"use client";

import * as React from "react";

import { Button } from "@/components/ui/button";
import { isPhone, recall } from "@/lib/demo/calls";
import { fromHomeScreen, isApple } from "@/lib/demo/full-screen";
import { A_WAIT_ENDS, THE_APP } from "@/lib/demo/words";
import { cn } from "@/lib/utils";

import { Cover, NAME, Stage } from "./full-view";
import { press, Sheet } from "./sheet";

interface BeforeProps {
  /** The page has read its link. */
  ready: boolean;
  asking: boolean;
  onStart(): void;
  apart: boolean;
  onApart(on: boolean): void;
}

/** The page before the start. */
export function Before(props: BeforeProps) {
  // Our server does not know what he holds in his hand. Until the page has read its link it is both,
  // and the browser shows the right one from its first moment.
  if (!props.ready) {
    return (
      <>
        <div className="pointer-coarse:hidden">
          <Intro {...props} />
        </div>
        <div className="hidden pointer-coarse:block">
          <Stage>
            <Front {...props} />
          </Stage>
        </div>
      </>
    );
  }
  if (!isPhone()) return <Intro {...props} />;
  return (
    <Stage of="wait">
      <Front {...props} />
    </Stage>
  );
}

/** On a phone: as if the app lay there already. The wait that follows has the same face (full-view.tsx). */
function Front({ ready, onStart, apart, onApart }: BeforeProps) {
  const how = React.useRef<HTMLDialogElement>(null);
  const [reads, setReads] = React.useState(false);
  const address = React.useId();
  return (
    <>
      <Cover app={THE_APP} title={<h1 className={NAME}>Try an app</h1>}>
        <div className="mt-auto">
          <p id={address} className="text-balance text-center text-sm text-muted-foreground">
            {apart
              ? "Everything goes through iogrid. The machine that runs the app does not see your internet address (IP address)."
              : "Where the picture comes straight from the machine that runs the app, that machine and the app can see your internet address (IP address)."}
          </p>
          <Button size="lg" className="mt-4 h-14 w-full rounded-2xl text-lg" disabled={!ready} aria-describedby={address} onClick={onStart}>
            Open
          </Button>
          <button
            type="button"
            className={cn(press, "mt-2 min-h-11 w-full text-sm text-muted-foreground underline underline-offset-4")}
            onClick={() => {
              setReads(true);
              how.current!.showModal();
            }}
          >
            How this works
          </button>
        </div>
      </Cover>
      <Sheet ref={how} title="How this works" close="Close" onClose={() => setReads(false)}>
        <div className="px-3 pb-[max(1rem,env(safe-area-inset-bottom))]">
          <p className="mt-2">{WHAT_IT_IS}</p>
          {reads && isApple() && !fromHomeScreen() && <HomeScreen />}
          <h3 className="mt-6 font-semibold">Your internet address</h3>
          <Address />
          <Apart ready={ready} apart={apart} onApart={onApart} />
          <h3 className="mt-6 font-semibold">What happens</h3>
          <Steps begin="You tap Open." />
          <h3 className="mt-6 font-semibold">Good to know</h3>
          <GoodToKnow />
          {/* Plain links, as in the frame of the website (visitor-page.tsx). */}
          <nav aria-label="iogrid" className="mt-4 flex gap-6 border-t border-border pt-2 text-sm text-muted-foreground">
            {[
              ["/", "iogrid"],
              ["/privacy", "Privacy"],
              ["/terms", "Terms"],
            ].map(([to, name]) => (
              <a key={to} href={to} className="inline-flex min-h-11 min-w-11 items-center rounded-md underline-offset-4 hover:underline focus-visible:outline-hidden focus-visible:ring-2 focus-visible:ring-ring">
                {name}
              </a>
            ))}
          </nav>
        </div>
      </Sheet>
    </>
  );
}

/** On a computer. */
function Intro({ ready, asking, onStart, apart, onApart }: BeforeProps) {
  return (
    <div className="container-page max-w-3xl py-10 sm:py-16">
      <h1 className="text-3xl font-bold tracking-tight sm:text-4xl">Try an app in your browser</h1>
      <p className="mt-4 text-lg text-muted-foreground">{WHAT_IT_IS}</p>

      <div className="mt-8">
        {/* Not `disabled`: the focus would be lost while it asks. */}
        <Button size="lg" className="min-w-40 aria-disabled:opacity-60" disabled={!ready} aria-disabled={asking} onClick={asking ? undefined : onStart}>
          {asking ? "One moment …" : "Start"}
        </Button>
      </div>
      <p role="status" className="sr-only">
        {asking ? "One moment. We are asking for a machine." : ""}
      </p>
      <Address className="mt-6" />
      <Apart ready={ready} apart={apart} onApart={onApart} />

      <h2 className="mt-10 text-xl font-semibold tracking-tight">What happens</h2>
      <Steps begin="You press Start." />

      <h2 className="mt-8 text-xl font-semibold tracking-tight">Good to know</h2>
      <GoodToKnow />
    </div>
  );
}

const WHAT_IT_IS =
  "This link opens an app for iPhone or Android. It runs on a simulated phone, on one of our Macs. You see its screen here and use it with your finger, your mouse or your keyboard. You do not need such a phone, or an account.";

function Address({ className }: { className?: string }) {
  return (
    <p className={className}>
      Where your network allows it, the picture comes straight from the machine, because that is faster. The machine,
      and with it the app, can then see your internet address (IP address).
    </p>
  );
}

function Apart({ ready, apart, onApart }: Pick<BeforeProps, "ready" | "apart" | "onApart">) {
  return (
    <label className="mt-1 inline-flex min-h-11 cursor-pointer items-center gap-3">
      <input type="checkbox" className="h-5 w-5 shrink-0 accent-primary" checked={apart} disabled={!ready} onChange={(e) => onApart(e.target.checked)} />
      Send everything through iogrid instead
    </label>
  );
}

function Steps({ begin }: { begin: string }) {
  return (
    <ol className="mt-3 list-decimal space-y-2 pl-6 marker:text-muted-foreground">
      <li>{begin} Nothing happens before that.</li>
      <li>
        You wait for a free Mac, and see how many people and other jobs are ahead of you. Then the Mac prepares a fresh
        machine for you. This can take a few minutes. {A_WAIT_ENDS}
      </li>
      <li>You use the app. When you are done, press “End the demo”.</li>
      <li>The machine is deleted, along with everything you typed. We do not store the picture or your touches.</li>
    </ol>
  );
}

function GoodToKnow() {
  return (
    <ul className="mt-3 list-disc space-y-2 pl-6 marker:text-muted-foreground">
      <li>A simulated phone has no camera, no push notifications, no VPN and no phone calls.</li>
      <li>
        A simulated Android phone has no Google services: signing in with Google, Google Maps and purchases do not work
        in it. A video inside the app can stay black.
      </li>
      <li>The app is not ours. Do not type a real password or card number into it.</li>
    </ul>
  );
}

/**
 * Safari on an iPhone gives no page the whole screen, only one that is opened from the Home Screen.
 * That one begins with the address it was put there with, and shares nothing with this tab. So the
 * link stands in the address again for as long as he reads this, behind the # as it came.
 */
function HomeScreen() {
  const address = (hash: string) => window.history.replaceState(window.history.state, "", window.location.pathname + hash);
  React.useEffect(() => () => address(""), []);
  return (
    <details className="mt-3" onToggle={(e) => address(e.currentTarget.open ? `#${recall().reference}` : "")}>
      <summary className="min-h-11 cursor-pointer py-2.5 font-medium">Without the bars of Safari</summary>
      <p className="text-muted-foreground">
        Now tap Share in Safari, then “Add to Home Screen”, and open the app demo from there. It then has the whole
        screen. The link works there for as long as it works here.
      </p>
    </details>
  );
}
