import { ButtonLink } from "@/design";
import { ask, door, MY } from "@/lib/door";

/** The end of a public page: the way in. While ioGrid is closed it asks for an invitation, for every other button would end at a shut door. */
export const ComeIn = ({ closed, wants }: { closed: boolean; wants?: "phone" | "mac" }) => (
  <section className="sec">
    <h2 className="h1">{closed ? "Come in." : "Begin."}</h2>
    <p className="lead" style={{ margin: "12px 0 24px" }}>
      {closed ? "We let people in a few at a time. A person reads what you leave, and we write to you." : "No password. A code comes by mail."}
    </p>
    <div className="row">
      {closed ? (
        <>
          <ButtonLink href={ask(wants)}>Ask for an invitation</ButtonLink>
          <ButtonLink href={door()} look="line">
            Sign in
          </ButtonLink>
        </>
      ) : (
        <>
          <ButtonLink href={door(MY.phones)}>Open a phone</ButtonLink>
          <ButtonLink href={MY.newMac} look="line">
            Share a computer
          </ButtonLink>
        </>
      )}
    </div>
  </section>
);
