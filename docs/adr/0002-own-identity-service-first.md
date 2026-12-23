# ADR 0002 — Keep our own identity service during the first install on the platform

Date: 2026-12-23

## Context

ioGrid moves onto the OpenOva platform as an installed product. The platform's
sign-in service is Keycloak, and a product is expected to use it. ioGrid signs
people in with its own `identity-svc`: e-mail link, Sign in with Apple, Solana
wallet, Google (no client configured). `web` and `admin` send the e-mail link
themselves, with NextAuth, and register the person in `identity-svc`.

`identity-svc` is also more than a sign-in. It holds wallets, workspaces and
identifiers, merges accounts by verified e-mail address, and issues the tokens
that `gateway-bff` checks. Customers' API keys (`billing-svc`) and the keys of
provider machines (`providers-svc`) do not depend on it.

## Decision

The first install runs `identity-svc` as it is. Keycloak becomes the issuer for
`web` and `admin` afterwards, as a change of its own.

Wallets, workspaces, API keys and provider keys stay ours also then.

## Why

- Day one needs the e-mail link and customers' API keys. Both work today.
- We do not know a ready way to sign in with a Solana wallet in Keycloak, and
  whether it carries the e-mail link has not been decided with the platform.
- The first install starts with empty databases. Changing the sign-in at the same
  time would make it hard to say which of the two broke something.
- The step stays small: `gateway-bff` takes issuer, audience and the address of
  the keys from settings (`JWT_ISSUER`, `JWT_AUDIENCE`, `JWKS_URL`).

## Consequences

- One departure from the platform standard, listed in
  [ARCHITECTURE §1.3](../ARCHITECTURE.md#13-where-the-present-installation-departs-from-the-platform-standard).
- We keep patching and watching our own sign-in until then. Its secrets are
  mounted files ([RUNBOOKS §5](../RUNBOOKS.md#secrets-as-files)).
- `identity-svc` does not start without `GOOGLE_CLIENT_ID`, `GOOGLE_CLIENT_SECRET`
  and a way out to `accounts.google.com`, although Google sign-in is not offered.
  The install needs placeholders for the first two until that is changed.

## When this ends

When the platform has decided on e-mail link and wallet in Keycloak. The ADR about
that move replaces this one.

**Status:** Accepted
