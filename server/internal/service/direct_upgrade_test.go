package service

import (
	"context"
	"os"
	"testing"
)

// Simulate 855 -> 856 -> 855 against a temporary comment table only.
// All fixture rows and DDL are rolled back even on failure.
func TestDirectUpgradePreservesWorkspace(t *testing.T) {
	ctx := t.Context()
	tx, e := sharedTestPool(t).Begin(ctx)
	if e != nil {
		t.Fatal(e)
	}
	defer tx.Rollback(context.WithoutCancel(ctx))
	exec := func(sql string) {
		t.Helper()
		if _, e := tx.Exec(ctx, sql); e != nil {
			t.Fatal(e)
		}
	}
	exec(`CREATE TEMP TABLE comment(id uuid PRIMARY KEY DEFAULT gen_random_uuid(), content text) ON COMMIT DROP;
 INSERT INTO comment(content) VALUES('legacy reply');
 CREATE TEMP TABLE resource_cycle(LIKE public.resource_cycle INCLUDING DEFAULTS);
 CREATE TEMP TABLE demand_workspace(LIKE public.demand_workspace INCLUDING DEFAULTS);
 INSERT INTO resource_cycle(workspace_id,issue_id,generation,closed_at,skill_links)
 VALUES(gen_random_uuid(),gen_random_uuid(),1,now(),'{"bound":"legacy"}');
 INSERT INTO demand_workspace(workspace_id,project_id,issue_id,actor_id,resource_id,daemon_id,subscription_id,workflow_version,pmo,branch,owner,state,run_id,status)
 SELECT gen_random_uuid(),gen_random_uuid(),gen_random_uuid(),gen_random_uuid(),gen_random_uuid(),'device',gen_random_uuid(),'direct',pmo,pmo,'squad',state::jsonb,gen_random_uuid(),status FROM (VALUES
 ('FD-123','{"question_id":"pending","question":"legacy"}','awaiting_user'),
 ('FD-124','{"commit":"fixture"}','released')) AS old(pmo,state,status)`)
	snapshot := func() string {
		var raw string
		if e := tx.QueryRow(ctx, `SELECT jsonb_build_array((SELECT jsonb_agg(d ORDER BY pmo) FROM demand_workspace d),(SELECT jsonb_agg(r) FROM resource_cycle r),(SELECT content FROM comment))::text`).Scan(&raw); e != nil {
			t.Fatal(e)
		}
		return raw
	}
	before := snapshot()
	for _, stage := range []string{"up", "down"} {
		body, e := os.ReadFile("../../migrations/856_comment_agent_question." + stage + ".sql")
		if e != nil {
			t.Fatal(e)
		}
		exec(string(body))
		if snapshot() != before {
			t.Fatal(stage, "legacy data changed")
		}
	}
}
