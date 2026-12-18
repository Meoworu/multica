ALTER TABLE task_metric_outbox
 ADD COLUMN queued_at timestamptz,
 ADD COLUMN last_attempt_at timestamptz,
 ADD COLUMN failure_since timestamptz,
 ADD COLUMN failure_count bigint NOT NULL DEFAULT 0,
 ADD COLUMN write_mode text NOT NULL DEFAULT 'full',
 ADD COLUMN write_uncertain boolean NOT NULL DEFAULT false;

UPDATE task_metric_outbox o SET queued_at=coalesce(ended_at,(
 SELECT min(occurred_at) FROM task_metric_event e WHERE e.workspace_id=o.workspace_id AND e.issue_id=o.issue_id
 AND e.kind='state' AND e.data->>'status' IN ('done','closed','cancelled','pending_self_test'))),
 write_uncertain=(intent IS NOT NULL OR status IN ('writing','verify') OR (status='held' AND last_error IS DISTINCT FROM 'fact_conflict'))
 WHERE sent_at IS NULL;

CREATE FUNCTION metric_queue_times() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 IF NEW.status IN ('discarded','sent') THEN RETURN NEW; END IF;
 IF NEW.queued_at IS NULL THEN NEW.queued_at:=NEW.ended_at; END IF;
 IF TG_OP='UPDATE' AND NEW.revision<>OLD.revision AND NOT OLD.write_uncertain AND OLD.intent IS NULL THEN
  NEW.failure_since:=NULL;
  NEW.write_mode:='full';
  NEW.last_error:=NULL;
 END IF;
 RETURN NEW;
END $$;
CREATE TRIGGER metric_queued BEFORE INSERT OR UPDATE ON task_metric_outbox
 FOR EACH ROW EXECUTE FUNCTION metric_queue_times();
