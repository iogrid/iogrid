import type { Metadata } from "next";
import { LegalPage } from "@/components/marketing/legal-page";
import { exitsAre } from "@/content/products";
import { homesArePlaces } from "@/lib/hosts";

export const metadata: Metadata = {
  title: { absolute: "ioGrid VPN for iPhone: what it knows about you" },
  description: "What the ioGrid VPN app keeps on your iPhone, what our servers and the computer you go out through see, and for how long.",
};

/** The privacy address of the iPhone app (mobile/iphone) at Apple. Every sentence has to hold for what runs. */
export default function MobilePrivacyPage() {
  const homes = homesArePlaces();
  return (
    <LegalPage title="ioGrid VPN for iPhone: what it knows about you" lastUpdated="2027-01-02">
      <h2>In short</h2>
      <p>
        The VPN needs no name, no mail address and no sign-in. We count how much goes through and not what. About a
        month after a connection has ended, we no longer know whose it was. There is no advertising and no tracking in the app.
      </p>

      <h2>What stays on your iPhone</h2>
      <ul>
        <li>
          <strong>Your number.</strong> The app makes up 16 digits, and they are your account for the VPN. They are kept
          in the keychain of the iPhone. You can copy them and write them down.
        </li>
        <li>
          <strong>The keys of the VPN.</strong> The app makes them itself, and we never get the private ones.
        </li>
        <li>
          <strong>What you have set:</strong> the last places, your favourites, what to block, and the Wi-Fi networks that
          you trust. Also the sign-in of your GRID balance, if you use it.
        </li>
      </ul>

      <h2>What our servers get</h2>
      <ul>
        <li>
          <strong>When you connect:</strong> your number, the place that you picked and the public keys of the iPhone. We
          choose a computer there and tell the two about each other. We store which computer it was, when it began and
          ended, and how much went through. That is how the free share of a month is counted. Our
          server sees the address of your internet connection while it answers, as every website does. The VPN does not
          write it down.
        </li>
        <li>
          <strong>About a month after the end</strong>, and after 34 days at the latest, we take your number, your keys,
          your address in the tunnel and the time of day out of it. What stays is that somebody was connected to that
          computer on that day, and how much it was. Copies of our databases, made to repair them after a failure, are
          kept for up to 37 days, and it is in the older ones until then.
        </li>
        <li>
          <strong>Nobody tells us</strong> which websites you open or what you read and write. Your traffic goes straight
          from your iPhone to the computer that you go out through, and that one reports only how much it was.
        </li>
      </ul>

      <h2>What others see</h2>
      <ul>
        <li>
          <strong>The computer that you go out through</strong> is {exitsAre(homes)} It sees the address of your internet
          connection and which servers you reach, as your internet provider does without a VPN.
          What you read and write on websites with a lock stays closed to it.
        </li>
        {homes ? (
          <li>
            <strong>If you choose a home,</strong> what you send goes through our server first, which has no key to
            open it. So that home sees which servers you reach, but not the address of your internet connection. The
            names that your iPhone looks up go past it encrypted, but the name of a website can still be seen when your
            browser does not hide it.
          </li>
        ) : null}
        <li>
          <strong>The name servers</strong> that the app asks through the VPN see which names are looked up, with the
          address of the computer and not with yours: Cloudflare, or AdGuard or Quad9 when you have something blocked.
          The app also asks Cloudflare through the VPN which address a website sees, to show it to you.
        </li>
        <li>
          <strong>Your internet provider</strong> sees that you use a VPN and not what you open.
        </li>
      </ul>

      <h2>GRID</h2>
      <p>
        For your balance you sign in with your mail address and a code. That is your ioGrid account, and what we keep for
        it is on our page about <a href="/privacy">privacy</a>. Ping takes the payment when you buy GRID. When you pay a
        month of the VPN with GRID, the app makes up a random word for it and hands that in under your number: our books say
        that a month was sold and not to which number.
      </p>

      <h2>What you can do</h2>
      <p>
        You can sign out of your GRID balance in the app at any time, and delete your ioGrid account at{" "}
        <a href="/you/leave">iogrid.org/you/leave</a>. For the VPN there is nothing to delete that has your name, and
        whose a connection was is forgotten by itself. If you want to know what we have about your number, or want it
        deleted, write to us and name the number.
      </p>

      <h2>Contact</h2>
      <p>
        <a href="mailto:privacy@iogrid.org">privacy@iogrid.org</a>
      </p>
    </LegalPage>
  );
}
