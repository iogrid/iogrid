import { Phone } from "@/design";
import { SmallPhone } from "./watch";

const Cut = ({ children }: { children: React.ReactNode }) => <div className="cp">{children}</div>;

const Use = ({ title, more, children }: { title: string; more: string; children: React.ReactNode }) => (
  <li>
    <div className="upic field night" aria-hidden="true">
      {children}
    </div>
    <b>{title}</b>
    <span>{more}</span>
  </li>
);

/** What a phone in the browser is good for: three pictures, for a stranger who reads nothing else. */
export const Uses = () => (
  <>
    <h2 className="h1">What it is good for</h2>
    <ul className="uses">
      <Use title="Try your app on a phone you do not own." more="An Android today, an iPhone later. You bring the app as a file.">
        <Cut>
          <SmallPhone size={4.4} />
        </Cut>
      </Use>
      <Use title="Show it to a friend with a link." more="Your app is in front of them. No account, nothing to install.">
        <span className="linkb">iogrid.org/demo#…</span>
        <Cut>
          <SmallPhone size={3.3} />
        </Cut>
      </Use>
      <Use title="Keep a second phone." more="Pause it, and it opens again with what you left on it.">
        <Cut>
          <Phone kind="ios" size={3.3} apps={["Shopping list", "Notes"]} />
        </Cut>
        <Cut>
          <Phone kind="android" size={3.3} apps={["Notes"]} />
        </Cut>
      </Use>
    </ul>
  </>
);
