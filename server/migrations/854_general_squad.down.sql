DO $$ BEGIN
 IF EXISTS(SELECT 1 FROM demand_workspace WHERE workflow_version='general-v1') THEN
  RAISE EXCEPTION 'General development runs must be preserved. Stop rollback.';
 END IF;
END $$;
DROP TRIGGER IF EXISTS capture_general_metric ON demand_workspace;
DROP FUNCTION IF EXISTS capture_general_metric();
ALTER TABLE demand_workspace DROP CONSTRAINT demand_workspace_pmo_check,
 ADD CONSTRAINT demand_workspace_pmo_check CHECK (pmo<>'');
