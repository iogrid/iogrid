-- Database of identity-svc: gives everything of user :from to user :to and ends
-- :from. When and how: docs/runbooks/join-user-ids.md. A second run changes
-- nothing.
\set ON_ERROR_STOP on
BEGIN;
SELECT set_config('join.from', :'from', true), set_config('join.to', :'to', true);

DO $$
DECLARE
  a      uuid   := current_setting('join.from');
  b      uuid   := current_setting('join.to');
  ranks  text[] := ARRAY['OWNER', 'ADMIN'];  -- any other role is below these
  shared record;
  wallet text;
BEGIN
  IF a = b THEN
    RAISE EXCEPTION 'from and to are the same user';
  END IF;
  PERFORM 1 FROM users WHERE id = b AND deleted_at IS NULL FOR UPDATE;
  IF NOT FOUND THEN
    RAISE EXCEPTION 'there is no user %', b;
  END IF;
  PERFORM 1 FROM users WHERE id = a AND deleted_at IS NULL FOR UPDATE;
  IF NOT FOUND THEN
    RAISE NOTICE 'identity-svc does not know user %: nothing to join here', a;
    RETURN;
  END IF;

  UPDATE workspaces SET owner_user_id = b, updated_at = now() WHERE owner_user_id = a;
  UPDATE workspace_invites SET invited_by = b WHERE invited_by = a;
  -- Both are in one workspace: one membership stays, with the higher role.
  FOR shared IN
    SELECT old.workspace_id, old.role AS old_role, kept.role AS kept_role
      FROM workspace_members old
      JOIN workspace_members kept USING (workspace_id)
     WHERE old.user_id = a AND kept.user_id = b
  LOOP
    DELETE FROM workspace_members WHERE workspace_id = shared.workspace_id AND user_id = a;
    IF COALESCE(array_position(ranks, shared.old_role), 9) < COALESCE(array_position(ranks, shared.kept_role), 9) THEN
      UPDATE workspace_members SET role = shared.old_role
       WHERE workspace_id = shared.workspace_id AND user_id = b;
    END IF;
  END LOOP;
  UPDATE workspace_members SET user_id = b WHERE user_id = a;
  -- A key ends when its maker is in the workspace no more: it goes over with the membership.
  UPDATE key_makers SET user_id = b WHERE user_id = a;
  UPDATE asked_in SET owner_user_id = b WHERE owner_user_id = a;
  UPDATE mails SET user_id = b WHERE user_id = a;
  -- A wish to delete the account was for what it was before.
  IF EXISTS (SELECT 1 FROM leavings WHERE user_id IN (a, b) AND begun_at IS NOT NULL) THEN
    RAISE EXCEPTION 'one of the two accounts is being deleted: nothing is joined';
  END IF;
  DELETE FROM leavings WHERE user_id IN (a, b);

  UPDATE identifiers SET user_id = b WHERE user_id = a;
  UPDATE users SET roles = ARRAY(
           SELECT DISTINCT unnest(u.roles || old.roles) ORDER BY 1), updated_at = now()
    FROM users u, users old
   WHERE users.id = b AND u.id = b AND old.id = a;

  -- A person has one wallet.
  IF EXISTS (SELECT 1 FROM customer_wallet_bindings WHERE user_id = b) THEN
    DELETE FROM customer_wallet_bindings WHERE user_id = a RETURNING wallet_address INTO wallet;
    IF wallet IS NOT NULL THEN
      RAISE NOTICE 'both had a wallet: the one of user % stays, % is free again', b, wallet;
    END IF;
  ELSE
    UPDATE customer_wallet_bindings SET user_id = b WHERE user_id = a;
  END IF;

  UPDATE sessions SET revoked_at = now() WHERE user_id = a AND revoked_at IS NULL;
  DELETE FROM magic_link_tokens WHERE user_id = a;
  INSERT INTO merge_audit (primary_user_id, merged_user_id, reason, matched_email, matched_via)
    SELECT b, a, 'joined_by_operator', primary_email, 'runbook' FROM users WHERE id = b;
  UPDATE users SET deleted_at = now(), updated_at = now() WHERE id = a;
END $$;
COMMIT;
