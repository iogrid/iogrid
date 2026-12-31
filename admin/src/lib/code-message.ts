import type { CodeProblem } from "@/lib/sign-in-code";

const SAID: Record<CodeProblem | "fault", string> = {
  address: "This is not one mail address. Look at it once more.",
  digits: "The code has six digits, as they stand in the mail.",
  many: "Too many codes were asked for, so we have not sent another one. Try it again in an hour. If you have a code that is less than 10 minutes old, it still works.",
  away: "This does not work just now. Try it again in a minute.",
  wrong: "This is not the code. With several mails, the newest one counts.",
  old: "This code was already used or is too old. Ask for a new one.",
  tries: "Too many wrong tries: this code is no longer good. Ask for a new one.",
  stranger: "Only the people who look after ioGrid come in here, and this address is not one of theirs.",
  fault: "The sign-in did not work. Ask for a new code.",
};

/** What the sign-in page says when a step with a code did not work. `problem` comes from the address of the page. */
export const codeMessage = (problem: string | undefined): string | undefined =>
  problem === undefined ? undefined : (Object.entries(SAID).find(([name]) => name === problem)?.[1] ?? SAID.fault);
