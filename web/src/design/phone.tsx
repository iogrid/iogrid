import * as React from "react";

import { cn } from "@/lib/utils";
import { LogoSign } from "./marks";
import { OsSign } from "./os";

export type PhoneKind = "ios" | "android";
/** How large it is. Without a word it is drawn as every phone was before there was a choice. */
export type PhoneForm = "small" | "normal" | "large" | "tablet";

export interface PhoneProps {
  kind?: PhoneKind;
  form?: PhoneForm;
  /** One em of it in px: a phone is 39 em wide and 80 em high. 3 on Home, 2.8 on a mobile. Left out where the page's own rule says it. */
  size?: number;
  /** `open`: as it is. `paused`: dimmed. `starts`: dark, with our sign. `new`: only its outline and a plus. */
  state?: "open" | "paused" | "starts" | "new";
  /** The names of the apps on it, for its drawn home screen. */
  apps?: string[];
  /** What its screen shows instead of the drawn home screen. */
  children?: React.ReactNode;
  className?: string;
}

const Sign = ({ children }: { children: React.ReactNode }) => (
  <span className="tile">
    <i>
      <svg viewBox="0 0 24 24" fill="none" stroke="#3A3F52" strokeWidth="2.2" strokeLinecap="round" strokeLinejoin="round">
        {children}
      </svg>
    </i>
  </span>
);

/** Its own home screen, drawn, with the sign of its kind: we keep no picture of what somebody did on their phone. */
const HomeScreen = ({ kind, apps, paused }: { kind: PhoneKind; apps: string[]; paused: boolean }) => (
  <div className={cn("hs", kind === "android" && "an")}>
    <div className="hill" />
    <div className="hill b" />
    <i className={cn("isl", kind === "android" && "eye")} />
    <div className="knd">
      <OsSign os={kind} mark={paused ? "paused" : undefined} />
    </div>
    <div className="ics">
      {apps.slice(0, 8).map((app, i) => (
        <span className="tile" key={`${app}${i}`}>
          <i>
            <span className="letter">{Array.from(app.trim())[0]?.toUpperCase()}</span>
          </i>
          <span>{app}</span>
        </span>
      ))}
    </div>
    <div className="ics dock">
      <Sign>
        <circle cx="12" cy="12" r="8.6" />
        <path d="M3.6 12h16.8M12 3.4c5 5 5 12.2 0 17.2M12 3.4c-5 5-5 12.2 0 17.2" />
      </Sign>
      <Sign>
        <path d="M3.5 8h4l1.5-2.5h6L16.5 8h4v11h-17z" />
        <circle cx="12" cy="13" r="3.3" />
      </Sign>
      <Sign>
        <path d="M3.5 6h6l2 2.5h9V19h-17z" />
      </Sign>
      <Sign>
        <path d="M4 8h9M17 8h3M4 16h3M11 16h9" />
        <circle cx="15" cy="8" r="2" />
        <circle cx="9" cy="16" r="2" />
      </Sign>
    </div>
  </div>
);

/** One drawing at every size. Its name and what it does stand beside it in words. */
export function Phone({ kind = "ios", form, size, state = "open", apps = [], children, className }: PhoneProps) {
  const fresh = state === "new";
  return (
    <div className={cn("ph", form && `${kind === "ios" ? "i" : "f"}-${form}`, state === "paused" && "dim", fresh && "ghost", className)} style={size === undefined ? undefined : { fontSize: form ? `calc(${size}px * var(--fit, 1))` : size }} aria-hidden="true">
      <div className="scr">
        {fresh ? (
          <svg viewBox="0 0 24 24" width={(size ?? 3) * 11} fill="none" stroke="currentColor" strokeWidth="2.4" strokeLinecap="round">
            <path d="M12 4v16M4 12h16" />
          </svg>
        ) : state === "starts" ? (
          <div className="wake">
            <LogoSign />
          </div>
        ) : (
          (children ?? <HomeScreen kind={kind} apps={apps} paused={state === "paused"} />)
        )}
      </div>
    </div>
  );
}

export interface PhoneCardProps {
  name: string;
  /** "Open", "Paused", "Mert uses it". */
  says: string;
  /** Where the picture leads, for the finger. Never to something that costs: only the button starts a phone. */
  href?: string;
  picture: React.ReactNode;
  /** One button. */
  children?: React.ReactNode;
}

/** A phone, its name, what it does, one button. */
export function PhoneCard({ name, says, href, picture, children }: PhoneCardProps) {
  return (
    <li className="pcard">
      {href ? (
        <a className="pic" href={href} tabIndex={-1} aria-hidden="true">
          {picture}
        </a>
      ) : (
        <div className="pic">{picture}</div>
      )}
      <b className="n">{name}</b>
      <span className="s">{says}</span>
      {children}
    </li>
  );
}

/** Phones beside each other. On a mobile they are moved with the finger. */
export const Shelf = ({ label, children }: { label: string; children: React.ReactNode }) => (
  <ul className="shelf" aria-label={label}>
    {children}
  </ul>
);
