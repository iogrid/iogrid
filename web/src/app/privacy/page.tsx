import type { Metadata } from "next";
import { exitsAre } from "@/content/products";
import { Outside } from "@/outside/frame";
import { Head } from "@/design";
import { homesArePlaces } from "@/lib/hosts";

export const metadata: Metadata = {
  title: "Privacy notice",
  description:
    "What data iogrid collects, why, where it goes, how long we keep it, and how to exercise your GDPR / CCPA rights.",
};

// /privacy (Closes #462). Plain-language privacy notice describing
// each data flow + the GDPR / CCPA / Turkish KVKK obligations attached.

const LAST_UPDATED = "2027-01-02";

/** What holds of a home beside the sentence that exitsAre() has for all. */
const HIDDEN =
  " The iPhone app keeps your address from a home: what you send goes there by way of our server, which has no key to open it.";

const sections = (homes: boolean) => [
  {
    h: "1. Who we are",
    body: "ioGrid is a product of Manassa Technologies LLC, Muscat, Oman. Contact for any privacy question: privacy@iogrid.org.",
  },
  {
    h: "2. What we collect — providers",
    body: "If you install the iogrid daemon: what kind of machine it is (OS, arch, CPU/GPU model, memory, and which model of computer: of a Mac the one that Apple gives it, such as Mac16,10, of any other only whether it is a laptop, a desktop or a server; never its serial number), a fingerprint of it, its IP address, the bytes that pass through it, country and region, whether it is in a home or in a data center, and whether its public IP address changes (we look that address up in a copy of the databases of db-ip.com on our own servers, and count the ones that it had in the last month), the address of a Solana wallet if you connect one. A Mac that builds apps also tells us when it takes no build, and why: because you have paused it, because it is short of room, or because it is a MacBook on its battery with the lid closed. NOT collected: file contents, browsing history, account credentials for other services, microphone, camera, keystrokes. If your Mac runs demos of apps, a visitor's browser can connect straight to it, because that is faster. The visitor can then see the public IP address of your home, and look up from it your region and your internet provider.",
  },
  {
    h: "3. What we collect — customers",
    body: `Your mail address and your workspaces. If others use a balance with you, they see your address and you see theirs, and we keep who asked whom into the team, and which keys you made. For each sign-in the IP address and the browser, so that you can see it and end it. After a sign-in with a code a cookie remembers for 180 days that this browser was in, so that somebody who asks for codes for your address does not keep you out of it. API keys that you make on the website, as hashes. The source, the settings and the results of your builds, and the apps that you send for your phones. If you send an app to TestFlight: the key of your own Apple account that you give us for it, which we save encrypted, show to nobody and give to no Mac, and which app went to Apple when, with what Apple said. Of a program that you start: its image, its settings, which we save encrypted, and what it writes. Whoever owns the computer that it runs on could look at it while it is there. How long they ran, and how much traffic your VPN carried, when and over which computer. For the VPN we know your account. Where the VPN asks for no account, as in its older versions, it is a number and no name to us. We count how much goes through, not what. The computer that you go out through is ${exitsAre(homes)} That computer sees which servers you reach and from which address you come, as your internet provider does without a VPN.${homes ? HIDDEN : ""} What you read and write on websites with a lock stays closed to it. If a device of yours goes into the internet through your own computer at home: the name you gave it, when it was last used and how much went through it that day. Our server sees which websites it connects to while it passes them on, and writes none of them down. What you do in a phone of yours, where its card says that it is saved: what its apps and the phone itself keep, and with it what you typed into them. We save it encrypted, with a key of its own for each phone. Whoever owns the machine that your phone runs on could look at it while the phone is open. Your balance and your payments, and the address of a Solana wallet if you connect one.`,
  },
  {
    h: "4. What we collect — visitors",
    body: "On this website we count visits, without cookies and with a program that runs on our own servers. If you buy a month of the VPN here, its code is made in your browser and kept there until you take it out. We never get it. If you type your mail address at iogrid.org/in or iogrid.org/ask while only invited people can sign in, or ask us to tell you when something opens, we keep the address, what you asked for and when. We use it to decide whom to invite, and to write to you. If you tell us that somebody has misused ioGrid, we keep your address, what you wrote and when, so that we can look into it and answer you. Whoever opens a link to a demo needs no account. We keep that the demo was started, when, how long it ran and why it ended. The pictures, your touches and what you type pass through our service and are not stored there. The app itself can send what you type to its maker, like any app. Your browser tells the phone your time zone, so that it shows your time, and the app sees it too. We do not store it. Where your network allows it, your browser connects straight to the machine that runs the app. That machine, and with it the app and its maker, can then see your IP address. Our own programs use the address for this connection only and do not store it. If you do not want that, choose \"Send everything through iogrid instead\" before you press Start.",
  },
  {
    h: "5. What we do NOT do",
    body: "We do NOT sell or rent your data to third parties. We do NOT use your data to train AI models. We do NOT serve advertising. We do NOT correlate provider data with customer data (the matching layer routes traffic but the audit log never joins both sides for marketing purposes).",
  },
  {
    h: "6. Third-party processors",
    body: "Ping (the payment when you buy $GRID), Solana ($GRID is sent there, and that ledger is public by design), Google and Cloudflare (public STUN servers: they see your IP address when you use a demo of an app, unless you send everything through iogrid; when your Mac runs such a demo; and when you run the command iogrid vpn doctor, which asks them whether UDP gets through. They can see it while you run the provider daemon, which needs the address of your home so that customers cannot reach it: it asks our own servers first, and these two only when ours cannot see the address, or do not answer while your own devices may go through your computer). While your VPN is on, Cloudflare, or AdGuard or Quad9 when you have something blocked, looks up the names of the websites that you open: it sees them with the address of the computer that you go out through, and not with yours. GitHub, where the versions of our programs are: the VPN for a Mac asks there every few hours for a new one, also while it is off, the VPN in a container once a day, and ioGrid on Linux and Windows fetches its versions there. They install them by themselves. GitHub sees the address of your own connection then, except from a Mac whose VPN is on. Apple, when you send an app to TestFlight: it goes from our servers straight to Apple, into your own Apple account. The VPN on a computer also asks Apple, outside the tunnel, whether the network wants a sign-in first, as in a hotel: each time it looks for a connection Apple sees the address of your own. Mails go out through a mail server of our own, and the files of builds and phones lie in a store of our own.",
  },
  {
    h: "7. Retention",
    body: "Your account: until you delete it, on the page about you or by asking us. You have seven days to change your mind. Then this goes from all of our services, within hours: every key, your address, your name, your phones, your builds with their files, your programs with their settings and what they wrote, the links that you made, and the names and fingerprints of your computers. What stays has a number and no name: what was charged, earned and paid with the wallets that it went to, how long something ran, and that this number is used up. For 30 days we also keep a fingerprint of the address you gave up, made by a one-way formula, so that every part of ioGrid forgets it. If you got GRID to try the VPN, such a fingerprint stays with the payments, because each mailbox gets them once. A mail that we wrote to you: 90 days, without the address once it has left. The address with which you asked for an invitation, or to hear when something opens: until you ask us to delete it. That somebody asked for a sign-in code for an address: one day. A device that goes through your own computer: until you end it, and how much it used until that day is over. The files of a build: 3 days after its end, and an app to which you have made a link as long as the link is good. The key of your Apple account: until you delete it or give another one. That you have sent an app to TestFlight: 90 days after Apple has answered. The app of a phone, and what is saved of what you do in it: as long as the phone, and 7 days after you delete it. Whose a connection of the VPN was: about a month after its end, and 34 days at the most, or until you have the number of your device deleted, at iogrid.org/vpn/delete. How much of your balance a signed-in device has used on a day is kept like every payment. At what time of the day it was: the same month. The day, the computer and how much it was stay. The address of a network where we hold new free shares of the VPN back: as long as we do, and an hour longer at the most. The public address of a computer in ioGrid: as long as it has it, and 31 days longer, so that we can find out which computer it was when somebody reports a misuse. Such a report, with the address of whoever told us: until 90 days after we have decided on it, or until they ask us to forget them. That there was one, and what we did, stays, and for a year also the number of the customer whom we stopped because of it. What the people who look after ioGrid do there, and whose account or connections they look at: one year, with numbers and no names. A program: 30 days after its end. The values of its settings go when it ends, and what it wrote 7 days later. A sound or a text for one of our AI models, which are not open to everybody yet, and the answer: only while it takes, on a computer that ioGrid has checked. What stays is when it was and for whom, which model and which computer answered, how much it was and what it cost. Records of checked and refused connections: 90 days. Copies of our databases, made to repair them after a failure: up to 37 days, and what you delete is in the older ones until then. Records of payments stay as long as the law asks for.",
  },
  {
    h: "8. Your rights (GDPR / CCPA / KVKK)",
    body: "You can delete your account yourself at iogrid.org/you/leave. You can request a copy of your data, deletion, correction, or processing-restriction at any time by emailing privacy@iogrid.org. Default response window: 30 days. What your computers report stands at iogrid.org/macs/reports. You can end an API key at iogrid.org/builds and a sign-in at iogrid.org/you without contacting us.",
  },
  {
    h: "9. Security",
    body: "What we do to protect your data stands at iogrid.org/help. You have found a hole? Write to security@iogrid.org.",
  },
  {
    h: "10. Changes",
    body: `This notice was last updated on ${LAST_UPDATED}. All earlier versions are in the public history of our source code.`,
  },
];

export default function PrivacyPage() {
  const homes = homesArePlaces();
  return (
    <Outside>
      <Head
        title="Privacy notice"
        lead={`What data iogrid collects, why, where it goes, how long we keep it, and how to exercise your GDPR / CCPA / KVKK rights. Last updated ${LAST_UPDATED}.`}
      />
      <section className="border-b border-border">
        <div className="mx-auto max-w-3xl px-6 py-16">
          <dl className="space-y-10">
            {sections(homes).map((s) => (
              <div key={s.h}>
                <dt className="text-base font-semibold text-foreground">
                  {s.h}
                </dt>
                <dd className="mt-3 text-sm leading-relaxed text-muted-foreground">
                  {s.body}
                </dd>
              </div>
            ))}
          </dl>
        </div>
      </section>
    </Outside>
  );
}
