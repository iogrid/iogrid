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
        The VPN needs no name, no mail address and no sign-in. We count how much goes through and not what. About a
        month after a connection has ended, we no longer know whose it was. There is no advertising and no tracking in the app.
      </p>

      <h2>What stays on your phone</h2>
      <ul>
        <li>
          <strong>Your number.</strong> The app makes up 16 digits, and they are your account for the VPN. On an iPhone
          they are kept in its keychain. On Android they lie in the app’s own folder, which no other app can read, locked
          with a key that stays in the phone, and no backup has them: whoever takes the app off and puts it on again has
          another number. You can copy the number and write it down.
        </li>
        <li>
          <strong>The keys of the VPN.</strong> The app makes them itself, and we never get the private ones.
        </li>
        <li>
          <strong>What you have set:</strong> the last places, your favourites and what to block. On an iPhone also the
          Wi-Fi networks that you trust, and the sign-in of your GRID balance if you use it.
        </li>
      </ul>

      <h2>What our servers get</h2>
      <ul>
        <li>
          <strong>When you connect:</strong> your number, the place that you picked and the public keys of the phone. We
          choose a computer there and tell the two about each other. We store which computer it was, when it began and
          ended, and how much went through. That is how the free share of a month is counted. Our
          server sees the address of your internet connection while it answers, as every website does. The VPN does not
          write it down. It only counts how many new numbers come from one address, so that no program can make them
          without end. We look at an address only when very many come from it, and the count forgets it about a day after
          the last one. When it is far too many we can hold new free shares back there for a time. So long, and an hour
          longer at the most, we keep that address.
        </li>
        <li>
          <strong>About a month after the end</strong>, and after 34 days at the latest, we take your number, your keys,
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
          the question comes from, and that is the address of the VPN while it is on. Your number is not in it.
        </li>
        <li>
          <strong>Your internet provider</strong> sees that you use a VPN and not what you open.
        </li>
      </ul>

      <h2>GRID, on the iPhone</h2>
      <p>
        The app for Android has no sign-in and no balance. On an iPhone you sign in with your mail address and a code when
        you want to see your balance. That is your ioGrid account, and what we keep for it is on our page
        about <a href="/privacy">privacy</a>. Ping takes the payment when you buy GRID. When you pay a
        month of the VPN with GRID, the app makes up a random word for it and hands that in under your number: our books say
        that a month was sold and not to which number.
      </p>

      <h2>What you can do</h2>
      <p>
        For the VPN there is nothing to delete that has your name, and whose a connection was is forgotten by itself. If
        you do not want to wait for that, have your number deleted at{" "}
        <a href="/vpn/delete">iogrid.org/vpn/delete</a>. It takes the 16 digits and no account, and the page says what
        goes and what stays. If you want to know what we have about your number, write to us and name it.
      </p>
      <p>
        You can sign out of your GRID balance in the iPhone app at any time, and delete your ioGrid account at{" "}
        <a href="/you/leave">iogrid.org/you/leave</a>.
      </p>

      <h2>Contact</h2>
      <p>
        <a href="mailto:privacy@iogrid.org">privacy@iogrid.org</a>
      </p>
    </LegalPage>
  );
}
