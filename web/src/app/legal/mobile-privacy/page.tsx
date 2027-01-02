import type { Metadata } from "next";
import { LegalPage } from "@/components/marketing/legal-page";
import { exitsAre } from "@/content/products";
import { homesArePlaces } from "@/lib/hosts";

export const metadata: Metadata = {
  title: { absolute: "ioGrid VPN for iPhone and Android: what it knows about you" },
  description: "What the ioGrid VPN app keeps on your phone, what our servers and the computer you go out through see, and for how long.",
};

/** The privacy address of both apps (mobile/iphone, mobile/android) at the stores. Every sentence has to hold for what runs. */
export default function MobilePrivacyPage() {
  const homes = homesArePlaces();
  return (
    <LegalPage title="ioGrid VPN for iPhone and Android: what it knows about you" lastUpdated="2027-01-02">
      <h2>In short</h2>
      <p>
        You sign in with your mail address and six digits that we send there. We know your account, its GRID and how much
        went through the VPN, and not what. About a month after a connection has ended, we no longer know whose it was. There
        is no advertising and no tracking in the app.
      </p>

      <h2>What stays on your phone</h2>
      <ul>
        <li>
          <strong>Your sign-in and the key of this phone.</strong> The VPN works with the key and never with your sign-in. On
          an iPhone both are kept in its keychain. On Android they lie in the app’s own folder, which no other app can read,
          locked with a key that stays in the phone. No backup has them. When you sign out, they are taken off the phone, and
          the key ends at our server too.
        </li>
        <li>
          <strong>The keys of the tunnel.</strong> The app makes them itself, new ones at each sign-in, and we never get the
          private ones.
        </li>
        <li>
          <strong>What you have set:</strong> the last places, your favourites and what to block. On an iPhone also the
          Wi-Fi networks that you trust.
        </li>
      </ul>

      <h2>What our servers get</h2>
      <ul>
        <li>
          <strong>When you sign in:</strong> your mail address, and for this sign-in the address of your internet connection
          and the name of the app, so that you can see it and end it.
        </li>
        <li>
          <strong>When you connect:</strong> the key of this phone, the place that you picked and the public keys of the
          tunnel. We choose a computer there and tell the two about each other. We store which computer it was, when it began
          and ended, and how much went through: that is what your GRID pays for. Our books keep one sum for each day, without
          the place. Our server sees the address of your internet connection while it answers, as every website does. The VPN
          does not write it down.
        </li>
        <li>
          <strong>About a month after the end</strong>, and after 34 days at the latest, we take your account, your keys,
          your address in the tunnel and the time of day out of it. What stays is that somebody was connected to that
          computer on that day, and how much it was. Copies of our databases, made to repair them after a failure, are
          kept for up to 37 days, and it is in the older ones until then.
        </li>
        <li>
          <strong>Nobody tells us</strong> which websites you open or what you read and write. Your traffic goes straight
          from your phone to the computer that you go out through, and that one reports only how much it was.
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
          The app also asks Cloudflare through the VPN which address a website sees, to show it to you. On Android it
          does so every quarter of an hour while the VPN is on, and tells you when something is wrong.
        </li>
        <li>
          <strong>GitHub</strong> keeps the newest Android app for us. If you have the app from our own page and not from a
          store, it looks there once a day, when you open it, whether there is a newer one. GitHub sees then the address that
          the question comes from, and that is the address of the VPN while it is on. Nothing of your account is in it.
        </li>
        <li>
          <strong>Your internet provider</strong> sees that you use a VPN and not what you open.
        </li>
      </ul>

      <h2>Your GRID</h2>
      <p>
        The app shows what is left. It belongs to your ioGrid account, and what we keep for that is on our page
        about <a href="/privacy">privacy</a>. Ping takes the payment when you buy GRID in the app for the iPhone.
      </p>

      <h2>What you can do</h2>
      <p>
        You can sign out in the app at any time, and delete your ioGrid account at{" "}
        <a href="/you/leave">iogrid.org/you/leave</a>.
      </p>
      <p>
        Older versions of the app work with a number of 16 digits and without a sign-in. Once you have signed in, that number
        is not used any more. You can have it deleted at <a href="/vpn/delete">iogrid.org/vpn/delete</a>. It takes the 16
        digits and no account, and the page says what goes and what stays.
      </p>

      <h2>Contact</h2>
      <p>
        <a href="mailto:privacy@iogrid.org">privacy@iogrid.org</a>
      </p>
    </LegalPage>
  );
}
