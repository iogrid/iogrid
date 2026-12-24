# Changing the signing key of the access tokens

> identity-svc signs the access tokens. gateway-bff checks them with the public
> keys that identity-svc publishes at `/v1/.well-known/jwks.json`, inside the
> cluster only. Follows from #452 and #860.

## The key

| Form | Settings of identity-svc | Algorithm | Key id (`kid`) |
|---|---|---|---|
| One random text | `JWT_SIGNING_SECRET` or `JWT_SIGNING_SECRET_FILE`, at least 32 random characters | EdDSA, an Ed25519 key derived with HKDF-SHA256 | The RFC 7638 thumbprint of the key, by itself |
| Key files | `JWT_PRIVATE_KEY_PATH`, `JWT_PUBLIC_KEY_PATH` | RS256 | `JWT_KEY_ID`, default `primary` |

Set one form. With both, or with none, identity-svc does not start and says why.

Keys that only verify, for the time of a change:

- `JWT_PREVIOUS_SIGNING_SECRET` or `JWT_PREVIOUS_SIGNING_SECRET_FILE`: another random text.
- `JWT_VERIFIER_PUBLIC_KEY_PATHS`: public key files, `<key id>=<path>`, separated by commas.

identity-svc accepts and publishes them together with the signing key. gateway-bff
reads the keys again as soon as it sees an unknown key id, so it needs no restart.

## When

- Every 90 days.
- At once when the key was exposed: see the last section.

## How

Nobody is signed out. An old key is needed for `ACCESS_TOKEN_TTL` (15 minutes) and
no longer: refresh tokens are random texts in the database, no key signs them.

| Step | Random text | Key files |
|---|---|---|
| 1. Every replica knows the new key | New text in `JWT_PREVIOUS_SIGNING_SECRET` | New pair with a **new** key id; `JWT_VERIFIER_PUBLIC_KEY_PATHS=<new id>=<new public key>` |
| 2. Sign with it | New text in `JWT_SIGNING_SECRET`, old one in `JWT_PREVIOUS_SIGNING_SECRET` | The new pair in `JWT_PRIVATE_KEY_PATH`, `JWT_PUBLIC_KEY_PATH` and `JWT_KEY_ID`; `JWT_VERIFIER_PUBLIC_KEY_PATHS=<old id>=<old public key>` |
| 3. After 15 minutes | Remove `JWT_PREVIOUS_SIGNING_SECRET` | Remove `JWT_VERIFIER_PUBLIC_KEY_PATHS` |

Roll identity-svc out after each step and wait until it is done. Step 1 is only for
more than one replica: without it a replica that still has the old settings refuses the
tokens of one that has the new ones.

**From key files to a random text:** step 1 as for a random text. In step 2 set
`JWT_SIGNING_SECRET`, take `JWT_PRIVATE_KEY_PATH` and `JWT_PUBLIC_KEY_PATH` away, and set
`JWT_VERIFIER_PUBLIC_KEY_PATHS=primary=/etc/identity/jwt/public.pem`.

A new pair of key files: `./scripts/identity-svc-jwt-keypair-gen.sh <folder>`, then seal it.
A manifest in `infra/k8s/base/identity-svc/` has to be applied by hand: this repository
is not wired into Flux.

## Check

```bash
# Which key signs, and how many are accepted (2 during a change):
kubectl -n iogrid logs deploy/identity-svc | grep 'access tokens are signed'

# What gateway-bff reads:
kubectl -n iogrid port-forward deploy/identity-svc 8080:8080 &
curl -s http://localhost:8080/v1/.well-known/jwks.json | jq '.keys[] | {kid, kty, alg}'
```

| Symptom | Cause |
|---|---|
| identity-svc ends with "two keys have the id" | The new pair of files has the id of the old one: give it a new `JWT_KEY_ID` |
| 401 from gateway-bff right after step 2 | Step 1 was left out with more than one replica. It ends when all have the new settings |

## The key was exposed

Skip step 1 and give the old key nowhere: only the new one. Then restart gateway-bff too,
which otherwise keeps the old public key for up to `JWKS_REFRESH_INTERVAL` (15 minutes).
Every access token ends at once; a client gets a new one with its refresh token.
