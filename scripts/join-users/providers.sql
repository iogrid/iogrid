-- Database of providers-svc: gives the machines of user :from to user :to.
-- When and how: docs/runbooks/join-user-ids.md. A second run changes nothing.
\set ON_ERROR_STOP on
BEGIN;
-- An owner has one primary machine: the one of :to stays it.
UPDATE providers SET is_primary = false
 WHERE owner_user_id = :'from' AND is_primary
   AND EXISTS (SELECT 1 FROM providers WHERE owner_user_id = :'to' AND is_primary);
UPDATE providers SET owner_user_id = :'to' WHERE owner_user_id = :'from';
UPDATE pairing_tokens SET owner_user_id = :'to' WHERE owner_user_id = :'from';
UPDATE scheduling_configs SET updated_by_user_id = :'to' WHERE updated_by_user_id = :'from';
COMMIT;
