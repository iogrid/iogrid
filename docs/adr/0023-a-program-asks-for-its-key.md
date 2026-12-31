# 0023 - A program asks for its key, and a person says yes

Date: 2026-12-29. Builds on [ADR 0016](./0016-a-team-and-leaving.md) (keys go with whoever made them). The routes: [`docs/contracts/device-v1.md`](../contracts/device-v1.md).

**`BUILD_GATEWAY_DEVICE` switches it on.** Without it the routes are not there.

## Context

A program on somebody's own computer, like Agenity, wants to use the AI of ioGrid. Until now a person makes a key on our website, copies it, finds the field in the program and pastes it. The key stands on a screen and in a clipboard, it is worth the whole balance, and most people give up on the way. The program has no address to which we could send a browser back: it runs on a server at home, in a container, or in a terminal.

## Decision

1. **The device authorization grant of RFC 8628.** The program asks and shows a code. The person opens our page, signs in there as always, sees the same code and says yes or no. The program asks every five seconds and gets the key. *Other ways: the authorization code grant with PKCE needs an address of the program that a browser reaches; a key to paste is what we want to get rid of.*
2. **The key is made when the program comes for it, and is stored nowhere,** not even for a moment: `billing-svc` keeps a hash, as for each key. In between there is only a yes. *Exactly one key for one yes: the row is locked, its state goes from `allowed` to `making` before anybody is asked for a key, and only whoever has changed it asks.*
3. **A key that was surely not made leaves the yes as it is,** and the program comes again. When `billing-svc` may have made one and only its answer is lost, the yes is used up: the program hears `expired_token` and begins again, because a second try could leave a second key. If build-gateway goes away in the middle, the yes stays at `making` and nobody gets a second key; the program hears that it has to wait until the ten minutes are over, and the person begins again. If only the answer with the key is lost on the way, the key stands in the list of the workspace and nobody has it. *Consistency before availability: at most once.*
4. **One key is for one thing:** `ai` or `programs`. The page says which one in words, who pays, the name that the key has and where to end it.
5. **Only an owner or admin of a workspace says yes for it,** because it pays. `gateway-bff` finds out who asks and which role they have; `build-gateway` believes nobody else. The key ends when that person leaves, and is not made when they have left between the yes and the key.
6. **Anybody can call a program anything.** The page says that it calls itself so. A name has letters, digits and a few signs: no address and nothing that looks like a sentence of ours.

## What can go wrong

| | What stands against it |
|---|---|
| Somebody starts a program and sends its code to somebody else, who says yes (the known trap of this grant, RFC 8628, 5.4) | The page asks for the same code on the own screen, says in bold to say yes only to something that one has just started, and what a yes costs. Nothing is answered by opening the page. The key is good for one thing, stands in the list with its name and can be ended. **It is not impossible, and no page can make it so** |
| Somebody guesses the code of a program that waits | 25,600,000,000 codes, at most 5,000 open at once, ten minutes each. 20 calls in ten minutes for one person, and the page is only for people who are signed in |
| Somebody guesses the program's own code | 256 random bits, and only its hash is in the table |
| Somebody fills the table | 20 questions in ten minutes from one address, 5,000 open ones for all. Then others wait: whoever has hundreds of addresses can keep programs from beginning, for as long as they go on. Nobody who is connected notices |
| A button of ours is pressed in a frame of somebody else | The page cannot be in a frame, and it speaks only to us |
| Somebody else's page leads itself here behind a small window and asks for a double click: the first click closes the window, the second falls on our button | "Yes" works only when our page has been in front for a second, and again so after each return to it |
| A program with a key for `programs` starts more than the person wanted, or reaches the programs of others in the workspace | It does reach them, as every key of a workspace does, and the page says so before the yes. The limits of a workspace hold for it as for everybody: 20 copies at once, 60 orders an hour, 500 GRID a day (`BUILD_GATEWAY_PROGRAMS_*`), and never more than the balance. The page names the limit for a day that is set, and says before the yes that what runs goes on until somebody stops it. What runs stands under "Computers" on the website, with a button to stop it. **Ending the key stops no program:** the programs of a team would stop when the person leaves who has connected something. So `billing-svc` gets a name with each order, not the id of the key. A key that somebody makes by hand, without a scope, opens no door for programs |
| `billing-svc` goes back to an image from before scopes, and takes a key for the AI for one that opens everything | Setting an image back runs no migration back. **So end those keys first:** `UPDATE api_key SET revoked_at = now() WHERE scope <> '' AND revoked_at IS NULL;` in the database of `billing-svc`. The programs ask again |

## What stays of it

A question is deleted within two hours after its ten minutes, also while this way is switched off, and at once when the workspace is closed or the person leaves. A no has no name.
