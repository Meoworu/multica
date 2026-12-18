CREATE TABLE task_metric_maintenance (
 workspace_id uuid PRIMARY KEY,
 last_attempt timestamptz NOT NULL DEFAULT now(),
 last_completed timestamptz,
 result text NOT NULL,
 bytes bigint NOT NULL DEFAULT 0
);
-- Local connections opt in. Keep lifecycle transitions in the same transaction.
CREATE OR REPLACE FUNCTION capture_metric_issue() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE category_key text; terminal text; is_preview boolean;
BEGIN
 IF TG_OP='DELETE' THEN
  DELETE FROM task_metric_outbox WHERE workspace_id=OLD.workspace_id AND issue_id=OLD.id;
  DELETE FROM task_metric_event WHERE workspace_id=OLD.workspace_id AND issue_id=OLD.id;
  RETURN OLD;
 END IF;
 IF current_setting('multica.metrics',true) IS DISTINCT FROM 'on' THEN RETURN NEW; END IF;
 PERFORM 1 FROM task_metric_outbox WHERE workspace_id=NEW.workspace_id AND issue_id=NEW.id FOR UPDATE;
 IF EXISTS(SELECT FROM task_metric_outbox WHERE workspace_id=NEW.workspace_id AND issue_id=NEW.id
   AND (sent_at IS NOT NULL OR status='discarded' OR write_uncertain)) THEN RETURN NEW; END IF;
 IF TG_OP='UPDATE' AND NEW.status=OLD.status THEN
  UPDATE task_metric_outbox SET title=NEW.title WHERE workspace_id=NEW.workspace_id AND issue_id=NEW.id AND ended_at IS NULL AND sent_at IS NULL;
  RETURN NEW;
 END IF;
 SELECT category INTO category_key FROM issue_status WHERE workspace_id=NEW.workspace_id AND key=NEW.status;
 terminal:=CASE WHEN NEW.status='pending_self_test' THEN '待自测' WHEN NEW.status='done' OR category_key='done' THEN '完成'
 WHEN NEW.status='cancelled' OR category_key='closed' THEN '取消' ELSE '' END;
 SELECT EXISTS(SELECT FROM demand_workspace WHERE workspace_id=NEW.workspace_id AND issue_id=NEW.id AND preview) INTO is_preview;
 IF TG_OP='UPDATE' AND NOT EXISTS(SELECT FROM task_metric_outbox WHERE workspace_id=NEW.workspace_id AND issue_id=NEW.id) THEN
  INSERT INTO task_metric_event(workspace_id,issue_id,source_kind,source_event_id,kind,data)
  VALUES(NEW.workspace_id,NEW.id,'issue','preexisting','partial','{}') ON CONFLICT DO NOTHING;
 END IF;
 INSERT INTO task_metric_outbox AS o(workspace_id,issue_id,title,created_at,ended_at,result,status,preview)
 VALUES(NEW.workspace_id,NEW.id,NEW.title,NEW.created_at,CASE WHEN terminal<>'' THEN clock_timestamp() END,terminal,
 CASE WHEN terminal='' THEN 'active' ELSE 'pending' END,is_preview)
 ON CONFLICT(workspace_id,issue_id) DO UPDATE SET
 revision=o.revision+1,title=excluded.title,ended_at=excluded.ended_at,result=excluded.result,preview=o.preview OR excluded.preview,
 status=CASE WHEN o.intent IS NOT NULL THEN o.status ELSE excluded.status END,
 lease_id=CASE WHEN o.intent IS NOT NULL THEN o.lease_id END,lease_until=CASE WHEN o.intent IS NOT NULL THEN o.lease_until END
 WHERE o.frozen_facts IS NULL AND o.sent_at IS NULL AND (o.ended_at IS NULL OR terminal='' OR (o.intent IS NULL AND o.result<>terminal));
 INSERT INTO task_metric_event(workspace_id,issue_id,source_kind,source_event_id,kind,data)
 VALUES(NEW.workspace_id,NEW.id,'issue',gen_random_uuid()::text,'state',jsonb_build_object('status',CASE WHEN NEW.status='blocked' THEN 'blocked' ELSE coalesce(category_key,NEW.status) END))
 ON CONFLICT DO NOTHING;
 IF terminal='待自测' THEN
  UPDATE task_metric_outbox SET frozen_facts=(
    SELECT coalesce(jsonb_agg(to_jsonb(fact_row.*)), '[]'::jsonb) FROM (
WITH facts AS (
 SELECT kind, data, source_revision FROM task_metric_event WHERE workspace_id=NEW.workspace_id AND issue_id=NEW.id
), waits AS (
 SELECT f.source_revision, f.data->>'exec' AS execution, m.call_id,
   min(m.created_at) FILTER(WHERE m.type='tool_use') AS paused_at,
   min(m.created_at) FILTER(WHERE m.type='tool_result') AS resumed_at
 FROM facts f JOIN task_message m ON m.task_id=(f.data->>'id')::uuid
 WHERE f.kind='run' AND m.call_id IS NOT NULL AND m.call_id<>''
   AND m.type IN ('tool_use','tool_result')
   AND m.created_at BETWEEN (f.data->>'start')::timestamptz AND (f.data->>'end')::timestamptz
 GROUP BY f.source_revision, f.data->>'exec', m.call_id
 HAVING count(*) FILTER(WHERE m.type='tool_use')=1
    AND bool_or(m.type='tool_use' AND lower(m.tool) IN ('askuserquestion','request_user_input','request_permissions','exec_approval_request','apply_patch_approval_request'))
)
SELECT kind, data FROM (
 SELECT kind,data,source_revision FROM facts
 UNION ALL
 SELECT 'interval',jsonb_build_object('id',execution,'start',paused_at,'end',resumed_at),source_revision
 FROM waits WHERE resumed_at>paused_at
) AS combined ORDER BY source_revision
    ) fact_row
  ) WHERE workspace_id=NEW.workspace_id AND issue_id=NEW.id AND frozen_facts IS NULL AND sent_at IS NULL AND intent IS NULL;
 END IF;
 RETURN NEW;
END $$;


CREATE OR REPLACE FUNCTION capture_metric_run() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE ws uuid; role_name text; team text; d demand_workspace; execution text;
BEGIN
 IF current_setting('multica.metrics',true) IS DISTINCT FROM 'on' OR NEW.issue_id IS NULL OR NEW.started_at IS NULL OR NEW.chat_session_id IS NOT NULL THEN RETURN NEW; END IF;
 SELECT workspace_id INTO ws FROM issue WHERE id=NEW.issue_id;
 IF ws IS NULL THEN RETURN NEW; END IF;
 PERFORM 1 FROM task_metric_outbox WHERE workspace_id=ws AND issue_id=NEW.issue_id FOR UPDATE;
 IF EXISTS(SELECT FROM task_metric_outbox WHERE workspace_id=ws AND issue_id=NEW.issue_id
   AND (sent_at IS NOT NULL OR status='discarded' OR write_uncertain)) THEN RETURN NEW; END IF;
 execution:=NEW.id::text||':'||extract(epoch from NEW.started_at)::text;
 SELECT * INTO d FROM demand_workspace WHERE workspace_id=ws AND active_task_id=NEW.id;
 IF d.preview OR d.phase IN ('prepare','deliver','archive','release') THEN RETURN NEW; END IF;
 IF d.id IS NOT NULL THEN role_name:=d.state->>'role_key';
 ELSE
  SELECT CASE WHEN count(DISTINCT b.package_key)=1 THEN min(b.package_key) END INTO role_name
  FROM resource_binding b WHERE b.workspace_id=ws AND b.object_id=NEW.agent_id AND b.kind='agent' AND NOT b.withdrawn
  AND EXISTS(SELECT FROM resource_binding f WHERE f.workspace_id=ws AND f.subscription_id=b.subscription_id AND f.kind='squad' AND f.package_key='gflight-international-frontend' AND NOT f.withdrawn);
 END IF;
 SELECT name INTO team FROM squad WHERE workspace_id=ws AND id=coalesce(NEW.usage_squad_id,NEW.squad_id);
 IF TG_OP='INSERT' OR OLD.started_at IS DISTINCT FROM NEW.started_at THEN
  INSERT INTO task_metric_event(workspace_id,issue_id,source_kind,source_event_id,kind,data)
  VALUES(ws,NEW.issue_id,'task',execution,'run',jsonb_build_object('exec',execution,'id',NEW.id,'agent',NEW.agent_id,'squad',coalesce(NEW.usage_squad_id,NEW.squad_id),'run',d.run_id,'role',role_name,'team',team,
  'start',NEW.started_at,'end',NEW.completed_at,'branch',NEW.branch_name,'repo',CASE WHEN NEW.result->>'metrics_repository' ~ '^[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}$' THEN NEW.result->>'metrics_repository' END,
  'parent',NEW.parent_task_id,'retry',NEW.retry_of_task_id,'round',d.round,'demand',d.id,'phase',d.phase))
  ON CONFLICT(workspace_id,issue_id,source_kind,source_event_id) DO UPDATE SET kind='conflict'
  WHERE task_metric_event.data IS DISTINCT FROM excluded.data;
 ELSE
  UPDATE task_metric_event SET data=data||jsonb_build_object('end',NEW.completed_at,'branch',NEW.branch_name,'repo',CASE WHEN NEW.result->>'metrics_repository' ~ '^[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}$' THEN NEW.result->>'metrics_repository' END,'reason',NEW.failure_reason)
  WHERE workspace_id=ws AND issue_id=NEW.issue_id AND source_kind='task' AND source_event_id=execution;
 END IF;
 UPDATE task_metric_outbox SET revision=revision+1,lease_id=NULL,lease_until=NULL,status='pending'
 WHERE workspace_id=ws AND issue_id=NEW.issue_id AND frozen_facts IS NULL AND ended_at IS NOT NULL AND intent IS NULL AND sent_at IS NULL;
 RETURN NEW;
END $$;


CREATE OR REPLACE FUNCTION capture_metric_demand() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 IF current_setting('multica.metrics',true) IS DISTINCT FROM 'on' THEN RETURN NEW; END IF;
 PERFORM 1 FROM task_metric_outbox WHERE workspace_id=NEW.workspace_id AND issue_id=NEW.issue_id FOR UPDATE;
 IF NEW.preview THEN
  UPDATE task_metric_outbox SET preview=true WHERE workspace_id=NEW.workspace_id AND issue_id=NEW.issue_id AND NOT preview;
  RETURN NEW;
 END IF;
 IF EXISTS(SELECT FROM task_metric_outbox WHERE workspace_id=NEW.workspace_id AND issue_id=NEW.issue_id
   AND (sent_at IS NOT NULL OR status='discarded' OR write_uncertain)) THEN RETURN NEW; END IF;
 IF TG_OP='INSERT' OR OLD.status IS DISTINCT FROM NEW.status OR OLD.run_id IS DISTINCT FROM NEW.run_id OR OLD.base_sha IS DISTINCT FROM NEW.base_sha OR OLD.blocked_reason IS DISTINCT FROM NEW.blocked_reason THEN
  INSERT INTO task_metric_event(workspace_id,issue_id,source_kind,source_event_id,kind,data)
  VALUES(NEW.workspace_id,NEW.issue_id,'demand',NEW.id::text||':'||NEW.revision::text,'demand',
  jsonb_build_object('status',NEW.status,'reason',NEW.blocked_reason,'pmo',NEW.pmo,'branch',CASE WHEN NEW.base_sha<>'' THEN NEW.branch END,'run',NEW.run_id))
  ON CONFLICT(workspace_id,issue_id,source_kind,source_event_id) DO UPDATE SET kind='conflict'
  WHERE task_metric_event.data IS DISTINCT FROM excluded.data;
  UPDATE task_metric_outbox SET revision=revision+1,lease_id=NULL,lease_until=NULL,status='pending'
   WHERE workspace_id=NEW.workspace_id AND issue_id=NEW.issue_id AND frozen_facts IS NULL AND ended_at IS NOT NULL AND intent IS NULL AND sent_at IS NULL;
 END IF;
 RETURN NEW;
END $$;
