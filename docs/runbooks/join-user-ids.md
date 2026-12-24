# One person with two user ids

A person signs in and does not see the workspaces, keys or machines they had before.

## Why this can happen

Until the website asked identity-svc who somebody is, it used the id of its own table `"user"`. So a person who has used the website and the API, or who was added to identity-svc by hand, may have two ids. Since then the id of identity-svc is the one in every session:

| The person is known | What the next sign-in does | To do |
|---|---|---|
| only to the website | identity-svc makes the user with the website's id | nothing |
| to identity-svc under the website's id, with nothing to sign in with | the address is added to that user | nothing |
| to identity-svc under the website's id, with a wallet and without an address | nobody can tell whether this person gave the address up and somebody else has it now, so identity-svc makes a second user with a new id | ask the person, then join the two ids |
| to identity-svc under **another** id, with the address | that id is used. What is registered under the website's id stays there, and the person does not see it | join the two ids |
| to identity-svc under **another** id, only with `primary_email` | a person can write any address there, so it proves nothing: identity-svc makes a second user with the website's id | join the two ids |

Nothing is deleted in any of these cases.

## Find them

Compare the two lists by address. Only addresses with two different ids matter.

```sql
-- database of web
SELECT lower(email) AS address, id FROM "user" ORDER BY 1;

-- database of identity-svc
SELECT lower(coalesce(i.email, u.primary_email)::text) AS address, u.id, i.kind, i.verified
  FROM users u LEFT JOIN identifiers i ON i.user_id = u.id AND i.email IS NOT NULL
 WHERE u.deleted_at IS NULL
 ORDER BY 1;
```

Users with a wallet and no address have one id in both lists, and get a second one at the next sign-in:

```sql
-- database of identity-svc
SELECT u.id, u.primary_email FROM users u
 WHERE u.deleted_at IS NULL
   AND EXISTS (SELECT FROM identifiers i WHERE i.user_id = u.id)
   AND NOT EXISTS (SELECT FROM identifiers i WHERE i.user_id = u.id AND i.email IS NOT NULL);
```

An address that has two users in the second list is one person with two users too, when both were made by the same person: join them the same way.

After the change, identity-svc also logs each case at the sign-in: `the website has another id for this user`, with `user_id` (keep this one) and `web_id`.

## Join them

`to` is the id that stays: the one in identity-svc that has a verified address. `from` is the other one. Take a backup first. Each script is one transaction and can be run again.

```bash
psql "$IDENTITY_DB"  -v from=<uuid> -v to=<uuid> -f scripts/join-users/identity.sql
psql "$PROVIDERS_DB" -v from=<uuid> -v to=<uuid> -f scripts/join-users/providers.sql
psql "$BILLING_DB"   -v from=<uuid> -v to=<uuid> -f scripts/join-users/billing.sql
psql "$WORKLOADS_DB" -v from=<uuid> -v to=<uuid> -f scripts/join-users/workloads.sql
```

- Workspaces, memberships, invites, sign-in addresses, roles, machines, payouts and jobs go to `to`. API keys and VPN sessions belong to a workspace and go with it.
- When both have a wallet, a way to be paid, or a primary machine, the one of `to` stays.
- When both have a Stripe account, or a tax form of the same quarter, `billing.sql` stops and changes nothing. Decide by hand which one is right.
- `from` is marked as deleted in identity-svc and its API sessions end. `merge_audit` keeps both ids.

In a browser that is signed in as `to`, the person sees the machines after the next page load. The workspaces of `from` are next to their own: with more than one, the customer pages have a choice at the top. In a browser that is signed in as `from`, they sign out and in again.

`web/tests/journey` runs these four scripts against the real tables.
