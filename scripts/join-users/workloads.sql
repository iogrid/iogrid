-- Database of workloads-svc: names user :to on the jobs of user :from. When and
-- how: docs/runbooks/join-user-ids.md. A second run changes nothing.
\set ON_ERROR_STOP on
UPDATE workloads SET submitted_by_user_id = :'to' WHERE submitted_by_user_id = :'from';
