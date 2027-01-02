import type { Metadata } from "next";

import { Row, Rows } from "@/design";
import { apiUrl } from "@/lib/hosts";
import { ForgetNumber } from "@/outside/forget-number";
import { Outside } from "@/outside/frame";

export const metadata: Metadata = {
  title: "Have your VPN number deleted",
  description: "Without a sign-in the VPN of ioGrid knows you by a number and no name. Here you have it deleted, without an account.",
};

/** /vpn/delete: the stores ask for it. The apps name it, and it has to work for whoever has taken the app off already. */
export default function DeleteNumberPage() {
  return (
    <Outside>
      <section className="head">
        <div className="in1">
          <ForgetNumber api={apiUrl()} />
        </div>
      </section>

      <section className="sec">
        <div className="two">
          <h2 className="h1">What goes at once.</h2>
          <Rows>
            <Row title="Your number" more="And with it how much of your free share you have used." />
            <Row title="Whose the connections were" more="Your number, your keys, your address in the tunnel and why it ended come out of every one of them." />
          </Rows>
        </div>
      </section>

      <section className="sec">
        <div className="two">
          <h2 className="h1">What stays, and how long.</h2>
          <Rows>
            <Row
              title="That somebody was connected to a computer"
              more="When it was and how much went through: its owner gets his GRID by that. After 31 days, and 34 at the latest, only the day is left of the time."
            />
            <Row
              title="A month that you have bought and that still runs"
              more="Until 31 days after its end. So nobody who has only read your number somewhere can take your month from you."
            />
            <Row title="A stop" more="If we have stopped the VPN for this number because of misuse: as long as the stop holds, and 31 days longer." />
            <Row
              title="What our people have done"
              more="When somebody of ioGrid has looked at the connections of this number, or stopped its VPN, we write that down and keep it for one year, with a number that is made from yours."
            />
            {/* From 15 February 2027 nothing is left of them, and this row can go. */}
            <Row
              title="Messages between our servers"
              more="They say how much a computer has carried. Until the first days of January 2027 they also had a number that is made from yours. Each of them is gone after 14 days, or after 30 if a server could not read it."
            />
            <Row title="Copies of our databases" more="They are there to repair them after a failure. The older ones have your number for up to 37 days." />
          </Rows>
        </div>
      </section>

      <section className="sec">
        <div className="two">
          <h2 className="h1">If you go on with the VPN.</h2>
          <Rows>
            <Row title="The number in your app stays the same" more="With the next connection it is at our server again, with nothing from before. So switch the VPN off first, or take the app off." />
            <Row title="Your ioGrid account is something else" more="A device that is signed in belongs to it. You delete the account on its own page: iogrid.org/you/leave." />
          </Rows>
        </div>
      </section>
    </Outside>
  );
}
