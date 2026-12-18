CREATE TABLE manual_acceptance_round (
 workspace_id uuid NOT NULL, issue_id uuid NOT NULL, run_id uuid NOT NULL,
 round integer NOT NULL, report jsonb NOT NULL, digest text NOT NULL,
 PRIMARY KEY (workspace_id, issue_id, run_id, round)
);
CREATE TABLE manual_acceptance_event (
 workspace_id uuid NOT NULL, issue_id uuid NOT NULL, run_id uuid NOT NULL,
 reply_id text NOT NULL, actor_id uuid NOT NULL, digest text NOT NULL, payload jsonb NOT NULL,
 created_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY (workspace_id, issue_id, run_id, reply_id)
);
CREATE FUNCTION delete_manual_acceptance() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 DELETE FROM manual_acceptance_event WHERE workspace_id=OLD.workspace_id AND issue_id=OLD.id;
 DELETE FROM manual_acceptance_round WHERE workspace_id=OLD.workspace_id AND issue_id=OLD.id;
 RETURN OLD;
END $$;
CREATE TRIGGER delete_manual_acceptance AFTER DELETE ON issue FOR EACH ROW EXECUTE FUNCTION delete_manual_acceptance();
