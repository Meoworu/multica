ALTER TABLE demand_workspace DROP CONSTRAINT demand_workspace_pmo_check,
 ADD CONSTRAINT demand_workspace_pmo_check CHECK (
  CASE WHEN workflow_version='general-v1' THEN pmo='' OR pmo ~ '^(FD|PT|TRAIN)-[0-9]{1,32}$'
       ELSE pmo<>'' END);

-- Store trusted identity before the issue trigger freezes the first snapshot.
CREATE FUNCTION capture_general_metric() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 IF current_setting('multica.metrics',true)='on' AND NEW.workflow_version='general-v1'
    AND NEW.phase='self_test' AND NEW.status='awaiting_user' THEN
  INSERT INTO task_metric_event(workspace_id,issue_id,source_kind,source_event_id,kind,data)
   VALUES(NEW.workspace_id, NEW.issue_id,'general',NEW.id::text,'general-v1',
    jsonb_build_object('pmo',NEW.pmo,'branch',CASE WHEN NEW.base_sha<>'' THEN NEW.branch END,
     'timing_incomplete',coalesce((NEW.state#>>'{general,timing_incomplete}')::boolean,false)))
   ON CONFLICT DO NOTHING;
 END IF;
 RETURN NEW;
END $$;
CREATE TRIGGER capture_general_metric AFTER UPDATE OF status ON demand_workspace
 FOR EACH ROW EXECUTE FUNCTION capture_general_metric();
