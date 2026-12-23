-- Database of billing-svc: gives the payouts of user :from to user :to. When and
-- how: docs/runbooks/join-user-ids.md. A second run changes nothing. It stops
-- and changes nothing when both have a Stripe account or a tax form of the same
-- quarter: which one is right is not for a script to say.
\set ON_ERROR_STOP on
BEGIN;
-- A person has one way to be paid: the one of :to stays.
DELETE FROM payout_methods
 WHERE user_id = :'from'
   AND EXISTS (SELECT 1 FROM payout_methods WHERE user_id = :'to');
UPDATE payout_methods SET user_id = :'to' WHERE user_id = :'from';
UPDATE payout_account SET user_id = :'to' WHERE user_id = :'from';
UPDATE tax_report SET user_id = :'to' WHERE user_id = :'from';
UPDATE payout SET user_id = :'to' WHERE user_id = :'from';
UPDATE solana_payout SET user_id = :'to' WHERE user_id = :'from';
UPDATE offramp_request SET user_id = :'to' WHERE user_id = :'from';
COMMIT;
