import type { Route } from "next";
import { redirect } from "next/navigation";
import type { ReactNode } from "react";

import { Button, ButtonLink, TopLine } from "@/design";
import { auth, signIn } from "@/lib/auth";
import { closedMessage, isClosed } from "@/lib/closed";
import { after, door, isWants, MY, wanted, type Wants } from "@/lib/door";
import { androidVpnDownloadUrl, macVpnDownloadUrl, siteUrl, windowsVpnDownloadUrl } from "@/lib/hosts";
import { START } from "@/lib/landing";
import { organizationButton } from "@/lib/organization";
import { asked, signsInByCode } from "@/lib/sign-in-code";
import { signInKeys } from "@/lib/sign-in-keys";
import { afterMail, signInMessage } from "@/lib/sign-in-message";
import { all } from "@/lib/vpn";
import { Globe } from "@/outside/world/world";
import { anotherAddress, askForApp, joinList, sendCode, signInWithCode } from "./actions";
import { AskForApp, Door } from "./door";
import { AppleButton, GoogleButton } from "./provider-buttons";

type Word = string | string[] | undefined;
/**
 * `to`: the page that he wanted. `callbackUrl`: the same, as NextAuth and older links write it.
 * `error`: why a sign-in did not work. `type=email`: NextAuth has been asked for a link by mail.
 */
export interface DoorQuery {
  to?: Word;
  callbackUrl?: Word;
  error?: string;
  type?: string;
  for?: string;
}

/** Where somebody who is signed in finds what others ask for. */
const HAS: Record<Wants, string> = { phone: MY.phones, mac: MY.newMac, vpn: "/vpn" };

const Frame = ({ children }: { children: ReactNode }) => (
  <div className="io dark outside">
    <TopLine bare />
    <main id="m">
      <div className="stage door">
        <Globe />
        <div className="plate">{children}</div>
      </div>
    </main>
  </div>
);

/**
 * `/in` and `/ask`: one door. While ioGrid is closed both lead to the same step (ADR 0010). Who is signed in goes on to what
 * he wanted, and only the app for the iPhone is asked for here by him too.
 */
export async function doorPage(way: "in" | "ask", query: DoorQuery) {
  const next = wanted(query.to ?? query.callbackUrl);
  const person = (await auth())?.user;
  // Who is in already asks for no invitation, but the app for the iPhone has a list of its own.
  if (person?.email && way === "ask" && query.for === "vpn") {
    const others = all([macVpnDownloadUrl() && "a Mac", windowsVpnDownloadUrl() && "a Windows PC", androidVpnDownloadUrl() && "an Android phone", "a computer with Linux"]);
    return (
      <Frame>
        <AskForApp mail={person.email} others={others.replace(/^a/, "A")} askForApp={askForApp} />
      </Frame>
    );
  }
  if (person) redirect((way === "ask" && isWants(query.for) ? HAS[query.for] : next) as Route);
  const closed = isClosed();
  if (way === "ask" && !closed) redirect(door(next === START ? undefined : next) as Route);
  if (way === "in" && query.type === "email" && !query.error) return <LinkSent />;

  async function signInWithGoogle() {
    "use server";
    await signIn("google", { redirectTo: next });
  }
  async function signInWithApple() {
    "use server";
    await signIn("apple", { redirectTo: next });
  }
  async function signInWithOrganization() {
    "use server";
    await signIn("organization", { redirectTo: next });
  }
  async function sendLink(form: FormData) {
    "use server";
    const email = String(form.get("email") ?? "");
    if (!email) return;
    const to = await afterMail(next, () => signIn("nodemailer", { email, redirectTo: next, redirect: false }));
    // To this door, and not over an address that only leads here: that one would stay in the address bar.
    redirect((/\/verify-request\b/.test(to) ? "/in?type=email" : to.replace(/^\/account\?/, "/in?")) as Route);
  }

  const byCode = await signsInByCode();
  const waiting = byCode ? await asked() : undefined;
  const organization = organizationButton();
  const keys = await signInKeys();
  const ways = [
    organization && (
      <form key="organization" className="or" action={signInWithOrganization}>
        <Button type="submit" look="line" wide>
          {organization}
        </Button>
      </form>
    ),
    keys.google && (
      <form key="google" className="or" action={signInWithGoogle}>
        <GoogleButton />
      </form>
    ),
    keys.apple && (
      <form key="apple" className="or" action={signInWithApple}>
        <AppleButton />
      </form>
    ),
  ].filter(Boolean);
  return (
    <Frame>
      <Door
        way={way}
        closed={closed}
        after={after(next)}
        wants={isWants(query.for) ? query.for : undefined}
        sent={waiting && { email: waiting.email, at: waiting.at, ago: Math.round((Date.now() - waiting.at) / 1_000), listed: waiting.listed }}
        message={(closed ? closedMessage(query.error) : undefined) ?? signInMessage(query.error)}
        calm={["SignedOut", "HiddenAddress", "AddressNotAtGoogle"].includes(query.error ?? "")}
        sendCode={byCode ? sendCode : undefined}
        sendLink={!byCode && process.env.EMAIL_SERVER_HOST ? sendLink : undefined}
        joinList={joinList}
        // NextAuth signs nobody in for an address that is none.
        signIn={signInWithCode.bind(null, next === START ? next : new URL(next, siteUrl()).href)}
        anotherAddress={anotherAddress}
      >
        {ways.length ? <div style={{ marginTop: 20 }}>{ways}</div> : undefined}
      </Door>
    </Frame>
  );
}

/**
 * After somebody has asked for a link: the same for every address. A mail may not leave, and
 * nobody may see here for which address that is, so the page promises none.
 */
const LinkSent = () => (
  <Frame>
    <h1>Look in your mail.</h1>
    <p className="soft">If this address can get a sign-in link now, it is on its way.</p>
    <p className="small soft" style={{ margin: "16px 0 22px" }}>
      No mail after a few minutes? Look in the spam folder and check the address. We send only a few links an hour: the
      last one that you got still works.
    </p>
    <ButtonLink href={door()} look="line" wide>
      Back to sign in
    </ButtonLink>
  </Frame>
);
