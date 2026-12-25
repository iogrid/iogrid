"use client";

import * as React from "react";

import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Message } from "@/components/visitor-message";
import { formatBytes } from "@/lib/format";
import { day, isAndroid, isApple, isIPhone, lookUp, waitFor, type Found } from "@/lib/install/lookup";
import { SIZE, qrPath } from "@/lib/install/qr";
import {
  CAUTION, ENDS, HEADS, KEEP_IT, KEEP_THE_LINK, LONGEST_DATE, NEWS, OTHER_BROWSER, OTHER_PHONE, PASTE_IT, SEND_IT,
  claims, fiveTimes, notOutYet, openThere, tapAgain, type At, type News,
} from "@/lib/install/words";
import { platformOf, type Platform } from "@/lib/platform";
import { cn } from "@/lib/utils";
import { referenceIn } from "@/lib/visitor-call";

import { OnAndroid } from "./android";

/** Where the browser keeps why a link is over, whose app it was and for which phone: beside the address, for a reload. */
const WHY = "iogridLinkIsOver";
const WHOSE = "iogridLinkWas";
const PHONE = "iogridLinkWasFor";

interface Props {
  at: At;
  buildUrl: string;
  /** Where one gets the app that installs. Empty: it is not out yet. */
  appUrl: string;
}

/** `opened` counts the links of this tab. The first one is 0, also before the script has read it. */
interface Link {
  opened: number;
  reference?: string;
  over?: string;
  /** What the app was, if the server had said it before the link was over. A refusal does not say it. */
  was?: Was;
}

interface Was {
  at?: At;
  platform?: Platform;
}

/** The server knows whose app it is. An address that says something else is no reason to believe it. */
const whose = (found: Found): At => (found.kind === "own" ? "b" : "i");
const was = (found: Found): Was => ({ at: whose(found), platform: platformOf(found) });

/**
 * The page behind an install link (ADR 0005, section 6). It looks at the link and never uses
 * it up. The reference stays in the address as long as it is of use: a reload needs it there, and
 * so does "Open in Safari" in the browser of a messenger. Nothing else gets it.
 */
export function InstallLink(props: Props) {
  const [link, setLink] = React.useState<Link>({ opened: 0 });

  const end = React.useCallback((why: string, was: Was = {}) => {
    window.history.replaceState({ ...window.history.state, [WHY]: why, [WHOSE]: was.at, [PHONE]: was.platform }, "", window.location.pathname);
    setLink(({ opened }) => ({ opened, over: why, was }));
  }, []);

  React.useEffect(() => {
    const read = (e?: Event) => {
      const { hash } = window.location;
      const reference = referenceIn(hash);
      const { [WHY]: why, [WHOSE]: at, [PHONE]: phone } = (window.history.state ?? {}) as Record<string, unknown>;
      if (reference) setLink(({ opened }) => ({ opened: opened + (e ? 1 : 0), reference }));
      else if (!hash && typeof why === "string" && ENDS.has(why)) {
        end(why, { at: at === "b" || at === "i" ? at : undefined, platform: phone === "ios" || phone === "android" ? phone : undefined });
      }
      else end("link_unknown");
    };
    read();
    // Another link in the same tab: only the part behind the # is new, so nothing is loaded.
    window.addEventListener("hashchange", read);
    return () => window.removeEventListener("hashchange", read);
  }, [end]);

  // Nothing is over before the script has looked at the address, so there is a navigator then.
  const words = link.over !== undefined && ENDS.get(link.over)?.(link.was?.at ?? props.at, link.was?.platform ?? (isAndroid(navigator) ? "android" : "ios"));
  if (words) return <Message key={words.title} title={words.title} text={words.text} />;
  return <Invitation key={link.opened} {...props} reference={link.reference} onOver={end} />;
}

/**
 * A link does not stay good. A page that stays open asks again, by the clock of the server: that
 * of a device can be wrong.
 */
const GOOD_FOR = 60 * 60 * 1000;

/** Looks at the link until there is an answer, and again when somebody comes back to the page. */
function useLook(buildUrl: string, reference: string | undefined, onOver: (why: string, was?: Was) => void) {
  const [found, setFound] = React.useState<Found>();
  const [news, setNews] = React.useState<News>("before");

  React.useEffect(() => {
    if (!reference) return;
    let gone = false;
    let asking = false;
    let tries = 0;
    let notBefore = 0;
    let last: Was | undefined;
    let next: ReturnType<typeof setTimeout> | undefined;
    setNews("asking");

    const ask = async () => {
      clearTimeout(next);
      if (gone || asking || document.visibilityState === "hidden") return;
      const early = notBefore - Date.now();
      if (early > 0) {
        next = setTimeout(ask, early);
        return;
      }
      asking = true;
      const slow = setTimeout(() => setNews((n) => (n === "asking" ? "slow" : n)), 5000);
      const answer = await lookUp(buildUrl, reference);
      clearTimeout(slow);
      asking = false;
      if (gone) return;
      if (answer.ok && answer.value.usable) {
        tries = 0;
        last = was(answer.value);
        setFound(answer.value);
        setNews("good");
        next = setTimeout(ask, GOOD_FOR);
      } else if (answer.ok || ENDS.has(answer.refused)) {
        onOver(answer.ok ? "link_used" : answer.refused, answer.ok ? was(answer.value) : last);
      } else {
        const wait = waitFor(tries++, answer.pause);
        if (answer.pause) notBefore = Date.now() + wait;
        setNews(answer.refused === "offline" ? "offline" : "busy");
        next = setTimeout(ask, wait);
      }
    };
    void ask();
    document.addEventListener("visibilitychange", ask);
    window.addEventListener("online", ask);
    return () => {
      gone = true;
      clearTimeout(next);
      document.removeEventListener("visibilitychange", ask);
      window.removeEventListener("online", ask);
    };
  }, [buildUrl, reference, onOver]);

  return { found, news };
}

/** A computer has a mouse. The style sheet knows it before the script does, so nothing moves. */
const onComputer = "hidden [@media(pointer:fine)]:block";
const onPhone = "[@media(pointer:fine)]:hidden";
/** What the script has to do stands there only if there is one. */
const withScript = "[@media(scripting:none)]:hidden";

/** Whether the app can go onto the phone in the hand. One that hides what it is gets the file for Android: only Apple's surely cannot use it. */
function useRightPhone(platform?: Platform) {
  const [right, setRight] = React.useState<Record<Platform, boolean>>({ ios: true, android: true });
  React.useEffect(() => setRight({ ios: isIPhone(navigator, screen), android: !isApple(navigator) }), []);
  return !platform || right[platform];
}

function Invitation({ at, buildUrl, appUrl, reference, onOver }: Props & { reference?: string; onOver: (why: string, was?: Was) => void }) {
  // Whoever has the file is in the middle of the steps. A link that is over does not take them away.
  const given = React.useRef(false);
  const onLookedOver = React.useCallback((why: string, was?: Was) => (given.current ? undefined : onOver(why, was)), [onOver]);
  const { found, news } = useLook(buildUrl, reference, onLookedOver);
  const platform = found && platformOf(found);
  const rightPhone = useRightPhone(platform);

  if (found && !platform) return <Message title={OTHER_PHONE.title} text={OTHER_PHONE.text} />;

  const kind = found ? whose(found) : at;
  const until = day(found?.expires_at);
  const link = reference && `${window.location.origin}${window.location.pathname}#${reference}`;
  const code = link && qrPath(link);
  const needs = !found
    ? ""
    : platform === "android"
      ? found.minimum_android ? `Android ${found.minimum_android.replace(/^API /, "with API level ")} or later` : "an Android phone"
      : found.minimum_ios ? `iOS ${found.minimum_ios} or later` : "an iPhone";
  // Before the answer nobody knows what to do with the link, and a phone in the hand needs no code.
  const silent = !found && (news === "before" || news === "asking" || news === "slow");

  return (
    <div className="container-page max-w-3xl py-8 sm:py-16">
      <h1 className="text-3xl font-bold tracking-tight sm:text-4xl">{HEADS[kind].title}</h1>
      <p className="mt-4 text-lg text-muted-foreground">{HEADS[kind].text}</p>

      <div className="mt-6 rounded-lg border border-border p-4">
        <dl className="grid grid-cols-[auto_minmax(0,1fr)] gap-x-6 gap-y-2">
          <Fact name="App">{found && <bdi>{found.name}</bdi>}</Fact>
          <Fact name="Size">{found && formatBytes(found.size)}</Fact>
          <Fact name="Needs">{needs}</Fact>
        </dl>
        <Kept role="status" className="mt-4 text-sm text-muted-foreground" longest={NEWS.offline}>
          {found?.maker ? claims(found.maker) : NEWS[news]}
          <noscript>Without JavaScript this page cannot show the app, get it or copy the link. To open it here does not use it up.</noscript>
        </Kept>
      </div>
      <p className="mt-4">{CAUTION[kind]}</p>

      <h2 className="mt-8 text-xl font-semibold tracking-tight">What to do</h2>
      {/* On a host with a very long name the link does not fit into the code. */}
      {(!link || code) && (
        <div className={onComputer}>
          <div className={withScript}>
            <p className="mt-3">Open this link on your phone: point its camera at this code.</p>
            {/* Black on white in the dark too: not every camera reads it the other way round. */}
            <svg viewBox={`-4 -4 ${SIZE + 8} ${SIZE + 8}`} className="mt-3 size-56 rounded" role="img" aria-label="QR code of this link">
              <path d={`M-4-4h${SIZE + 8}v${SIZE + 8}h-${SIZE + 8}z`} fill="#fff" />
              {code && <path d={code} fill="#000" shapeRendering="crispEdges" />}
            </svg>
          </div>
        </div>
      )}
      {/* The key: what comes with the answer is something else, and not the same moved. */}
      <React.Fragment key={platform}>
        {platform === "ios" && appUrl && (
          <Button asChild size="lg" className={cn("mt-3 w-full sm:w-auto", onPhone)}>
            <a href={appUrl}>Get the app</a>
          </Button>
        )}
        <Kept className="mt-3" longest={notOutYet(LONGEST_DATE)}>
          {!platform && KEEP_THE_LINK}
          {platform === "android" && fiveTimes(until)}
          {platform === "ios" && !appUrl && notOutYet(until)}
          {platform === "ios" && appUrl && (
            <>
              <span className={onPhone}>{tapAgain(until)}</span>
              <span className={onComputer}>{openThere(until)}</span>
            </>
          )}
        </Kept>
        {found && platform === "android" && rightPhone && reference && (
          <div className={onPhone}>
            <OnAndroid
              found={found}
              needs={needs}
              buildUrl={buildUrl}
              reference={reference}
              onGiven={() => void (given.current = true)}
              onOver={(why) => onOver(why, was(found))}
            />
          </div>
        )}
      </React.Fragment>
      <div className={cn(silent && onComputer)}>
        <Copy
          link={link}
          why={!platform ? KEEP_IT : !rightPhone ? SEND_IT[platform] : platform === "android" ? OTHER_BROWSER : appUrl ? PASTE_IT : KEEP_IT}
          longest={appUrl ? PASTE_IT : SEND_IT.ios}
        />
      </div>
    </div>
  );
}

/** What we know of the app. Before that there is a bar in its place. */
function Fact({ name, children }: { name: string; children: React.ReactNode }) {
  return (
    <>
      <dt className="text-muted-foreground">{name}</dt>
      {/* Many marks on one letter could else pile up over what stands above. */}
      <dd className="overflow-hidden font-medium [overflow-wrap:anywhere]">
        {children || <span aria-hidden className="inline-block h-4 w-32 max-w-full rounded bg-muted align-middle" />}
      </dd>
    </>
  );
}

/** A paragraph whose text comes later or changes. It has the room of the longest one from the start. */
function Kept({ longest, className, children, ...rest }: { longest: string } & React.HTMLAttributes<HTMLDivElement>) {
  return (
    <div className={cn("grid", className)}>
      <span aria-hidden className="invisible [grid-area:1/1]">
        {longest}
      </span>
      <div className="[grid-area:1/1]" {...rest}>
        {children}
      </div>
    </div>
  );
}

function Copy({ link, why, longest }: { link?: string; why: string; longest: string }) {
  const [copied, setCopied] = React.useState<boolean>();
  const field = React.useRef<HTMLInputElement>(null);
  React.useEffect(() => {
    if (copied === false) field.current?.focus(); // which selects all of it
  }, [copied]);

  const copy = async () => {
    if (!link) return;
    try {
      await navigator.clipboard.writeText(link);
      setCopied(true);
    } catch {
      setCopied(false); // the browser of a messenger may not let us
    }
  };

  return (
    <div className={cn("mt-6", withScript)}>
      <Kept className={onPhone} longest={longest}>
        {why}
      </Kept>
      <p className={onComputer}>Or copy the link, and send it to your phone.</p>
      <Button size="lg" variant="secondary" className="mt-3 w-full sm:w-auto" disabled={!link} onClick={copy}>
        Copy the link
      </Button>
      <p role="status" className="mt-2 min-h-6">
        {copied && "The link is copied."}
        {copied === false && "Your browser does not let this page copy. Take the link from here:"}
      </p>
      {copied === false && (
        <Input ref={field} readOnly value={link} aria-label="The link" className="mt-3 h-11 text-base" onFocus={(e) => e.target.select()} />
      )}
    </div>
  );
}
