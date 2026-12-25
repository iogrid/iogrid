import * as React from "react";

import { Button } from "@/components/ui/button";
import { FILE_NEWS, NOT_REGISTERED, REFUSALS, STEPS, WARNINGS, asksFor, registration, troubles } from "@/lib/install/android-words";
import { askForFile, isInsideApp, type Found } from "@/lib/install/lookup";
import { ENDS } from "@/lib/install/words";

interface Props {
  found: Found;
  needs: string;
  buildUrl: string;
  reference: string;
  /** The browser has the address of the file. From then on the steps are of use, also when the link is over. */
  onGiven: () => void;
  onOver: (why: string) => void;
}

/**
 * An app for Android, on the phone that it is for: what to know before, the file, and all that the
 * phone asks then (ADR 0007, section 6). No app of ours has a part in it.
 */
export function OnAndroid({ found, needs, buildUrl, reference, onGiven, onOver }: Props) {
  const [news, setNews] = React.useState(FILE_NEWS.before);
  const [insideApp, setInsideApp] = React.useState(false);
  React.useEffect(() => setInsideApp(isInsideApp(navigator)), []);

  const get = async () => {
    if (news === FILE_NEWS.asking) return;
    setNews(FILE_NEWS.asking);
    const answer = await askForFile(buildUrl, reference);
    if (answer.ok) {
      onGiven();
      setNews(FILE_NEWS.given);
      window.location.assign(answer.value.url); // the answer is a file to keep, so this page stays
    } else if (ENDS.has(answer.refused)) {
      onOver(answer.refused);
    } else {
      setNews(answer.refused === "offline" ? FILE_NEWS.offline : (REFUSALS.get(answer.refused) ?? FILE_NEWS.failed));
    }
  };

  const careful = [...(found.warnings ?? []).map((w) => WARNINGS.get(w)), NOT_REGISTERED.get(found.registered ?? "")].filter((t) => t !== undefined);
  const permissions = found.permissions ?? [];
  const asks = asksFor(permissions);

  return (
    <>
      {careful.length > 0 && (
        <div className="mt-4 rounded-lg border-2 border-foreground p-4">
          <h3 className="font-semibold">Read this first</h3>
          <ul className="mt-2 list-disc space-y-2 pl-5">
            {careful.map((t) => (
              <li key={t}>{t}</li>
            ))}
          </ul>
        </div>
      )}
      {asks.length > 0 && <p className="mt-4">The app can ask you for: {asks.join(", ")}. You say yes or no when it does.</p>}
      {insideApp && <p className="mt-4 font-medium">You see this page inside another app, which may not get the file. Copy the link at the end of this page, and open it in your browser.</p>}

      <Button size="lg" className="mt-4 w-full aria-disabled:opacity-60 sm:w-auto" aria-disabled={news === FILE_NEWS.asking} onClick={get}>
        Get the app
      </Button>
      <p role="status" className="mt-2 min-h-12">
        {news}
      </p>

      <h3 className="mt-2 text-lg font-semibold">Step by step</h3>
      <ol className="mt-3 list-decimal space-y-3 pl-6 marker:font-semibold">
        {STEPS.map(({ title, text }) => (
          <li key={title}>
            <strong className="font-semibold">{title}</strong> {text}
          </li>
        ))}
      </ol>
      <p className="mt-3 text-sm text-muted-foreground">On some phones the words are a little different.</p>

      <More title="It does not work">
        <dl className="space-y-3">
          {troubles(needs).map(({ title, text }) => (
            <div key={title}>
              <dt className="font-semibold">{title}</dt>
              <dd>{text}</dd>
            </div>
          ))}
        </dl>
      </More>
      <More title="More about this app">
        <dl className="space-y-3 [overflow-wrap:anywhere]">
          <Detail name="Its name for Android">{found.package_name}</Detail>
          <Detail name="Signature (SHA-256 of the certificate)">{found.certificate_sha256?.replace(/(..)(?=.)/g, "$1 ")}</Detail>
          <Detail name="Does Google know who signed it?">{registration(found.registered)}</Detail>
          <Detail name="All that it may ask for or do">{permissions.length ? permissions.join(", ") : "nothing"}</Detail>
        </dl>
      </More>
    </>
  );
}

function More({ title, children }: { title: string; children: React.ReactNode }) {
  return (
    <details className="mt-4 rounded-lg border border-border">
      <summary className="min-h-11 cursor-pointer rounded-lg px-4 py-2.5 font-medium focus-visible:outline-hidden focus-visible:ring-2 focus-visible:ring-ring">{title}</summary>
      <div className="px-4 pb-4">{children}</div>
    </details>
  );
}

function Detail({ name, children }: { name: string; children?: React.ReactNode }) {
  if (!children) return null;
  return (
    <div>
      <dt className="text-muted-foreground">{name}</dt>
      <dd>{children}</dd>
    </div>
  );
}
