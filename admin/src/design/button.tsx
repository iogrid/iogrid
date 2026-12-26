"use client";

/* A copy of web/src/design/button.tsx: whoever changes one changes the other. */

import * as React from "react";
import Link from "next/link";
import type { Route } from "next";

import { cn } from "@/lib/utils";

/** `full`: the one thing to do in this field. `line`: everything else. `word`: an underlined word. */
export type Look = "full" | "line" | "word";

interface Shape {
  look?: Look;
  small?: boolean;
  wide?: boolean;
  /** What it is about, for whoever does not see what stands beside it: "Pause" and then "My iPhone". */
  about?: string;
}

const shape = ({ look = "full", small, wide }: Shape, className?: string) =>
  look === "word" ? cn("txt", className) : cn("btn", look === "line" && "line", small && "lo", wide && "wide", className);

const About = ({ about }: { about?: string }) => about ? (
    <>
      {" "}
      <span className="vh">{about}</span>
    </>
  ) : null;

export interface ButtonProps extends Omit<React.ButtonHTMLAttributes<HTMLButtonElement>, "disabled">, Shape {
  /** It works: a ring stands in it, its width stays, and it cannot be pressed twice. */
  busy?: boolean;
  disabled?: boolean;
}

export const Button = React.forwardRef<HTMLButtonElement, ButtonProps>(function Button(
  { look, small, wide, about, busy, disabled, className, children, type = "button", onClick, ...rest },
  ref,
) {
  return (
    <button
      ref={ref}
      type={type}
      className={shape({ look, small, wide }, className)}
      aria-busy={busy || undefined}
      aria-disabled={busy || undefined}
      disabled={disabled}
      onClick={(e) => (busy ? e.preventDefault() : onClick?.(e))}
      {...rest}
    >
      <span className="lbl">
        {children}
        <About about={about} />
      </span>
    </button>
  );
});

export interface ButtonLinkProps extends Omit<React.AnchorHTMLAttributes<HTMLAnchorElement>, "href">, Shape {
  href: string;
  /** A real change of page and no change inside the app: for an address outside, or one that decides at the server. */
  plain?: boolean;
}

/** Looks like a button and leads to another page. */
export function ButtonLink({ href, look, small, wide, about, plain, className, children, ...rest }: ButtonLinkProps) {
  const all = { className: shape({ look, small, wide }, className), ...rest };
  const text = (
    <>
      {children}
      <About about={about} />
    </>
  );
  return plain ? (
    <a href={href} {...all}>
      {text}
    </a>
  ) : (
    <Link href={href as Route} {...all}>
      {text}
    </Link>
  );
}
