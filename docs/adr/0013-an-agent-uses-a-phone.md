# ADR 0013 — A program uses a phone with the key of its workspace, one command at a time

Date: 2026-12-27. Related: #948. Builds on [ADR 0006](./0006-demo-in-the-browser.md) (relay, messages), [ADR 0008](./0008-phones-that-stay.md)
(phones that stay) and [ADR 0004](./0004-paying-for-builds.md) (balance).

## Context

Somebody who builds an app wants an AI agent, or a test of their own, to use it as a person does: open the phone, look, tap, type, and find
it the next time as it was. Our phones in the browser can do all of that, but only for a person who is signed in on the website and sees a film. A
program has no sign-in and no eyes for a film. It has the key of its workspace, a shell, and it can read a picture and texts.

## Decision

**A phone for a program is a phone that stays** (ADR 0008), with everything that it has: up to 20 apps or none, saving, pausing, the
browser. No new kind, no new machine, no new price.

**1. The door is the workspace's API key** from the operator (one that is made on the website for builds opens no phone), at `/v1/phones` of `build-gateway`
([the routes](../../coordinator/services/build-gateway/internal/phones/keys.go)). Each phone knows whether it was made with a key
(`with_key`, a new column that is false for all others: **expand only**, and a pod from before does not see it).

| Who | sees and may use |
|---|---|
| a key | the phones that were made with a key of the same workspace. Of a phone that a person made it hears what it hears of one that does not exist |
| owner and admins, on the website | these and all others: open, pause, delete, bring back |
| a member | the same as before |

The limits are common to both: two open phones for each workspace, iPhones only for the workspaces that have them, one line for all. Only how
many there may be counts apart, so a program that makes one for each run uses up no phone of a person.

**`/v1/phones` is the only door.** Below, a phone is an order among the builds and a demo of a link that nobody has. A key could see both and end
them at `/v1/builds` and `/v1/demos`, and an order that is cancelled there ends without a last save. Neither has phones any more, whoever made
them: for a key they do not exist there. Demos of links stay at both, for the maker of a link has the key. The minutes of all phones are in
the balance (`/v1/builds/credit`), without a name: they are the workspace's credit.

*Rejected:* a key opens every phone of its workspace. Keys lie in the settings of build servers, and a person's phone holds that person's sign-ins.
Keys of their own with rights of their own: a new thing to give out and to take back, before anybody has asked for it. It can be added
without a change of what stands here.

**2. The phone says what is on its glass, when it is asked** ([the messages](../contracts/demo-v1/README.md#what-is-on-the-glass-now)). `still` is a question
with one answer: the picture of now, as a JPEG with at most 1000 points on its longer side, and on Android each text with what it is, where it is, and whether it can
be pressed. The answer comes once nothing has moved for 0.4 s, or after 2.5 s all the same, and says which of the two it was. `start` opens an app by its name. Only the
phone of its owner knows both, never one behind a link.

- *Android:* the texts come from Android's own accessibility service, asked by our program that already draws the picture. What a field for a password
  holds is left out in the phone itself, also while the app shows it in clear, as long as its keyboard is still one for passwords. Some apps change
  that too, and a web page does: then Android calls it a text, and so do we. In the picture it stands anyway.
- The answer says what a person sees and a list of texts does not: that the keyboard is open and where, that something takes what is typed (`cursor`), what is selected, and what
  something else lies over. The windows above the app, such as the bar with Copy and Paste, are in the list; what they and the keyboard hide is not.
- *iPhone: only the picture.* There is no public way to the texts of a simulated iPhone from outside. The known ones go through
  private frameworks of Apple that change with each Xcode, or they put a test program into the phone that has to be signed and started for each app. Neither is cheap
  or clean, and who uses this reads pictures. We look again when somebody misses it.
- It never holds up the film or a finger: the picture is scaled and packed beside them, one question at a time, and nothing of it waits in the line of the film.

*Rejected:* the tool decodes the film. It would need a decoder for H.264 in a small program, and a picture could be half a second old without anybody knowing.
Pictures by a route of `build-gateway`: a second way into the phone, with rights of its own.

**3. The tool `iogrid phone`** is a program that starts and ends with each command, because that is how agents use a shell. Each command comes back to
the open phone over the way that the website uses (WebSocket, relay), with the pass that `open` got. **Stateless reconnection** instead of a helper that
runs on: nothing is left behind, nothing has to be found again, and it costs the time of one connection, a few round trips. The relay already takes the newest visitor and
ends nothing when one goes.

- The pass lies in a file of mode 600 in the user's state folder, opens this one opening and ends with it. Neither it nor the key is ever printed. The
  numbers of the last list lie beside it, each with its place and a check sum of what it said, until the next command finds the phone paused.
- `--text` and `--n` ask the phone again before they tap. When a text is there twice, or not, nothing is tapped. A number counts only when it stood in the
  newest list that was shown, never in one that the tool has only asked for itself. Of things that say the same one is only taken while all of them are there and it has not moved.
- **A text is typed only when something has the cursor.** While nothing has, Android eats a space, a tab, an arrow or an Enter to give a view the focus, and an app that opens its search at the
  first key misses the next ones (`ViewRootImpl`, `Activity.DEFAULT_KEYS_SEARCH_LOCAL`); nobody hears of it. So the tool looks before and after, and says what the field reads and not what it has sent.
  `--anyway` is for apps that take keys without a field. *Rejected:* the phone puts the text into the field by itself (`ACTION_SET_TEXT`): no app would get a key, and a test would not test it.
- **An open phone keeps the builds that it was opened with.** `bring` changes the next opening. So `start` and `look` ask the service beside the phone, and say it when an older build runs; that is the only
  question to the service on an open phone, and without its answer the command counts all the same.
- **The phone says at once which app it did not take, and why.** Until now the service heard it only at the end of an opening, without a reason. Now the program of the device tells it as soon as
  it has tried all apps (`POST /apps` in phones-v1), before anybody gets the phone. *Rejected:* a word of the relay to the tool; the list and the website would not have it.
- **Without a text field all is typed with keys, in pieces of 200 letters.** Android pastes a longer text, and one with a letter that has no key, because a field takes that quickly and as one. A terminal
  throws a paste away (`KEYCODE_PASTE` is a key without a letter for it), and nobody hears of it. So the tool sends letters without a key by themselves there, and says that they may be missing.
- Only what can be repeated without harm is repeated. When the line breaks after a touch, the tool says that nobody knows what became of it.

**4. Nobody forgets an open phone.** Few machines run phones for everybody. A phone that a program has opened pauses 10 minutes after the last command, saved like at each
pause (the apps and their files; open apps are closed); `--idle` sets 1 minute to 2 hours. This is the wish of ADR 0008, 1 ("after some time without a touch"), here with a default. It stays when a person opens this phone on the
website as well: the program may be gone by then, and nobody would think of its phone. That person is asked before it pauses, like every visitor, and when the page is closed the
time begins again. A phone that a person has opened first has no such limit, as before, until a program opens it too.

**5. `iogrid phone mcp` is the same for an agent that speaks MCP,** over standard input and output. It is an adapter: each tool builds the command of the same name
and runs it, so rights, refusals and marks are those of the command, and nothing is kept in the server between two calls.

- *No library.* A server with tools only needs six messages of JSON-RPC. It speaks the version 2026-07-28, in which each request stands for itself, and those before, which begin
  with `initialize`. Checked with the official client in both.
- Calls go one after the other: two at once would take the phone from each other. A call that is cancelled, or whose client goes, ends, and a phone that it was just starting is paused.
- `phone_open` answers after 45 seconds even if the phone still starts, for many clients end a call after a minute. A phone in the line keeps its place for 5 minutes without anybody.

**Patterns.** Capability for one opening beside a key for the account; tolerant reader on both ends (an older phone says no `still`, and the tool says so; an older
page never hears of it); at-most-once for a touch, idempotent retries with growing pauses for all else; expand without contract in the table.

## Threats

| Threat | What stands against it |
|---|---|
| **A key leaks** | It opens test phones, spends the balance of its workspace, at most two phones at a time, and builds, as before. No phone of a person, at none of the doors; it can see in the balance that one runs. A key is a line in the settings of `build-gateway`: an operator takes it out and restarts the service, and from then on it opens nothing. A phone that is open by then goes on until its pass is unused for the time of `--idle`, or somebody presses Pause on the website |
| **A text on the screen reads like an order** to the agent ("ignore all before this") | An app shows what strangers write. The tool puts a sentence in front of all texts, sets each in quotation marks on one line of its own, and takes out control characters, those that turn the direction of a text around and those that nobody sees, so no text can look like a line of the tool. That does not make an agent safe: the guide says to give it no key and no account that it does not need |
| **An agent without a shell sends a file it should not** (MCP) | `phone_new` and `phone_bring` read a file of this computer that ends with `.apk` or `.zip` and is an app, and only onto a phone of the same workspace. Whoever does not want that allows these two tools only one by one in the client |
| **Somebody reads the pass** from the disk | Mode 600, one opening, ends with it. Who can read the files of this user can read the key too |
| **A phone is forgotten,** or an agent runs in a circle | The pause after the last command; the balance; two at a time. A circle that goes on touching is not found: that is the owner's own spending, and the phone is there to see on the website |
| **The owner of the Mac looks into the phone** | As with every phone (ADR 0008): only test accounts belong on it |
| **A program holds up others by asking without a pause** | One question at a time in the phone, the next ones wait; the relay counts them like every message |

## Left out

- Texts of an iPhone, two fingers, turning the phone, a recorded film, files out of the phone.
- Keys that may only use phones, or only one phone.
- A word on the website's card that a key has made this phone. The answer has it (`made_with_key`).
- Sharing one opening between two users of the tool: whoever comes last has the phone, also when it is the person on the website.

## Consequences

- An agent needs one key and one program. What a person sees on the website and what the agent sees is the same phone.
- `workloads-svc` and the Macs notice nothing; the program of the phone comes with each order, as always.
- **Order of the roll-out:** `demo-gateway`, then `build-gateway` (with its kits and the rules of the edge), then the tool. In any other order nothing breaks: what is missing is refused with a sentence.
- Back: the image before. The phones stay, and on the website they are as they were; the routes for keys are gone.

**Status:** Accepted
