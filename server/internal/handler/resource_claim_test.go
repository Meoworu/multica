package handler

import (
	"bytes"
	"errors"
	"net/http"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/service/resourcetest"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func TestResourceQuickCreate(t *testing.T) {
	for _, squad := range []bool{false, true} {
		ws, _ := installResourceFixture(t)
		ctx := t.Context()
		var agentID, squadID pgtype.UUID
		if err := testPool.QueryRow(ctx, "SELECT leader_id,id FROM squad WHERE workspace_id=$1", ws).Scan(&agentID, &squadID); err != nil {
			t.Fatal(err)
		}
		if !squad {
			squadID = pgtype.UUID{}
		}
		svc := testHandler.TaskService
		_, err := svc.EnqueueQuickCreateTask(ctx, parseUUID(ws), parseUUID(testUserID), agentID, squadID, "create issue", "", "", pgtype.UUID{}, pgtype.UUID{}, nil)
		if err != nil {
			t.Fatal(err)
		}
		task, err := svc.ClaimTask(ctx, agentID)
		if err != nil || task == nil || task.IssueID.Valid {
			t.Fatalf("quick create claim: %v", err)
		}
		rt, err := testHandler.Queries.GetAgentRuntime(ctx, task.RuntimeID)
		if err != nil {
			t.Fatal(err)
		}
		req := newOwnerDaemonRequest("POST", "/claim", nil)
		if _, err := testHandler.resourcesForDelivery(req, rt, *task); !errors.Is(err, errResourceDaemon) {
			t.Fatalf("quick create skipped runtime checks: %v", err)
		}
		req.Header.Set("X-Client-Capabilities", protocol.DaemonCapabilityResourceSnapshotsV1)
		resp, _, _, _, _, failure := testHandler.buildClaimedTaskResponse(req, task, rt, uuidToString(rt.ID), ws)
		if failure != nil || resp.QuickCreatePrompt != "create issue" || resp.Agent == nil || (resp.SquadID != "") != squad {
			t.Fatalf("quick create (squad=%v): %+v", squad, failure)
		}
		for _, skill := range resp.Agent.Skills {
			if skill.SnapshotID != "" || skill.Name == "sample" {
				t.Fatal("quick create received subscription skills")
			}
		}
		wrongUser := *task
		wrongUser.OriginatorUserID = agentID
		if _, err := svc.TaskResources(ctx, rt.WorkspaceID, wrongUser); !errors.Is(err, service.ErrResourceScope) {
			t.Fatalf("mismatched requester: %v", err)
		}
		task.Context = nil
		if _, err := svc.TaskResources(ctx, rt.WorkspaceID, *task); !errors.Is(err, service.ErrResourceScope) {
			t.Fatalf("unrelated unpinned task: %v", err)
		}
	}
}

func TestResourceClaimCycle(t *testing.T) {
	t.Run("concurrent squad claim", testResourceClaimConcurrentPin)
	ctx := t.Context()
	ws, sub := installResourceFixture(t)
	wid := parseUUID(ws)
	fx := testutil.New(testPool, ws, testUserID)
	var agent, rt string
	if err := testPool.QueryRow(ctx, "SELECT id,runtime_id FROM agent WHERE workspace_id=$1", ws).Scan(&agent, &rt); err != nil {
		t.Fatal(err)
	}
	id := fx.Issue(t, "cycle", testutil.Cols{"status": "in_progress", "assignee_type": "agent", "assignee_id": agent})
	claim := func(a string) *db.AgentTaskQueue {
		t.Helper()
		fx.Task(t, a, testutil.Cols{"issue_id": id, "runtime_id": rt, "originator_user_id": testUserID, "accountable_user_id": testUserID})
		task, err := testHandler.TaskService.ClaimTask(ctx, parseUUID(a))
		if err != nil || task == nil {
			t.Fatalf("claim: %v", err)
		}
		return task
	}
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := testPool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	load := func(task *db.AgentTaskQueue) service.TaskResources {
		t.Helper()
		resources, err := testHandler.TaskService.TaskResources(ctx, wid, *task)
		if err != nil || len(resources.Skills) != 1 {
			t.Fatalf("resources: %+v %v", resources, err)
		}
		return resources
	}
	first := claim(agent)
	a := load(first).Skills[0]
	if a.SnapshotID == "" || len(a.Files) != 4 {
		t.Fatal("missing snapshot")
	}
	if result := checkResourceFixture(t, ws, sub, 1, true, resourcetest.ScriptUpdate, 200); result["state"] != "applied" {
		t.Fatal(result)
	}
	runtime, err := testHandler.Queries.GetAgentRuntime(ctx, first.RuntimeID)
	if err != nil {
		t.Fatal(err)
	}
	req := newOwnerDaemonRequest("POST", "/claim", nil)
	if _, err = testHandler.resourcesForDelivery(req, runtime, *first); !errors.Is(err, errResourceDaemon) {
		t.Fatalf("old daemon got subscription: %v", err)
	}
	req.Header.Set("X-Client-Capabilities", protocol.DaemonCapabilityResourceSnapshotsV1)
	full, _, _, _, _, failure := testHandler.buildClaimedTaskResponse(req, first, runtime, rt, ws)
	if failure != nil || full.Agent == nil || len(full.Agent.Skills) == 0 || full.Agent.Skills[0].SnapshotID != a.SnapshotID {
		t.Fatalf("full delivery failed: %+v", failure)
	}
	req.Header.Set("X-Client-Capabilities", protocol.DaemonCapabilityResourceSnapshotsV1+","+protocol.DaemonCapabilitySkillBundlesV1)
	slim, _, _, _, _, failure := testHandler.buildClaimedTaskResponse(req, first, runtime, rt, ws)
	if failure != nil || slim.Agent == nil || len(slim.Agent.SkillRefs) == 0 {
		t.Fatalf("slim delivery failed: %+v", failure)
	}
	var ref resolveSkillBundleRef
	for _, candidate := range slim.Agent.SkillRefs {
		if candidate.ID == a.ID {
			ref = resolveSkillBundleRef{ID: a.ID, Source: candidate.Source, SnapshotID: candidate.SnapshotID, Hash: candidate.Hash}
		}
	}
	if ref.Hash != full.Agent.Skills[0].Hash || ref.SnapshotID != a.SnapshotID {
		t.Fatal("full and slim delivery disagree")
	}
	resolve := func(ref resolveSkillBundleRef, status int) {
		t.Helper()
		taskID := uuidToString(first.ID)
		req := newOwnerDaemonRequest("POST", "/api/daemon/runtimes/"+rt+"/tasks/"+taskID+"/skill-bundles/resolve", resolveSkillBundlesRequest{Skills: []resolveSkillBundleRef{ref}})
		req = withURLParams(req, "runtimeId", rt, "taskId", taskID)
		req.Header.Set("X-Client-Capabilities", protocol.DaemonCapabilityResourceSnapshotsV1)
		testutil.Call(t, testHandler.ResolveTaskSkillBundles, req).Want(status)
	}
	resolve(ref, http.StatusOK)
	wrong := ref
	wrong.SnapshotID = ws
	resolve(wrong, http.StatusConflict)
	wrong = ref
	wrong.Hash = "sha256:wrong"
	resolve(wrong, http.StatusConflict)
	revoked := *first
	revoked.OriginatorUserID = wid
	if _, err = testHandler.resourcesForDelivery(req, runtime, revoked); !errors.Is(err, service.ErrResourceAccess) {
		t.Fatal("revoked user retained subscription access")
	}
	collect := func() {
		t.Helper()
		if err := pgx.BeginFunc(ctx, testPool, func(tx pgx.Tx) error { return service.CollectResourceSnapshots(ctx, tx, wid) }); err != nil {
			t.Fatal(err)
		}
	}
	collect()
	if load(first).Skills[0].SnapshotID != a.SnapshotID {
		t.Fatal("running task switched")
	}
	exec("UPDATE agent_task_queue SET status='completed' WHERE id=$1", first.ID)
	second := claim(agent)
	if load(second).Skills[0].SnapshotID != a.SnapshotID {
		t.Fatal("resume switched")
	}
	exec("UPDATE issue SET status='done' WHERE id=$1", id)
	if dbfx.Count(t, "SELECT count(*) FROM resource_cycle WHERE issue_id=$1 AND released_at IS NOT NULL", id) != 0 {
		t.Fatal("released while running")
	}
	_, _, err = testHandler.updateIssueWithStatusGuard(ctx, wid, "in_progress", db.UpdateIssueParams{ID: parseUUID(id), Status: pgtype.Text{String: "in_progress", Valid: true}}, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	exec("UPDATE skill_file SET content='// C' WHERE path='scripts/run.js' AND skill_id IN (SELECT id FROM skill WHERE workspace_id=$1)", ws)
	exec("UPDATE agent_task_queue SET status='completed' WHERE id=$1", second.ID)
	third := claim(agent)
	b := load(third)
	if !b.Changed || b.Skills[0].SnapshotID == a.SnapshotID {
		t.Fatal("reopen did not pin new snapshot")
	}
	var script []byte
	for _, f := range b.Skills[0].Files {
		if f.Path == "scripts/run.js" {
			script = f.Bytes
		}
	}
	if !bytes.Contains(script, []byte("// B")) {
		t.Fatalf("reopened task switched: %s", script)
	}
	if dbfx.Count(t, "SELECT count(*) FROM resource_cycle WHERE issue_id=$1 AND generation=1 AND released_at IS NOT NULL", id) != 1 {
		t.Fatal("old cycle retained after stop")
	}
	exec("UPDATE agent_task_queue SET status='cancelled' WHERE id=$1", third.ID)
	exec("UPDATE issue SET status='cancelled' WHERE id=$1", id)
	if dbfx.Count(t, "SELECT count(*) FROM resource_cycle WHERE issue_id=$1 AND released_at IS NULL", id) != 0 {
		t.Fatal("cancelled cycle retained")
	}
	collect()
	if dbfx.Count(t, "SELECT count(*) FROM resource_snapshot WHERE workspace_id=$1 AND id=$2", ws, a.SnapshotID) != 0 {
		t.Fatal("unreferenced snapshot retained")
	}
	if _, _, err := service.LoadResourceSnapshot(ctx, testHandler.Queries, wid, parseUUID(b.Skills[0].SnapshotID)); err != nil {
		t.Fatalf("shared blob collected: %v", err)
	}
	plain := fx.Agent(t, "Plain", rt)
	id = fx.Issue(t, "empty")
	empty := claim(plain)
	exec("UPDATE agent_task_queue SET status='completed' WHERE id=$1", empty.ID)
	late := claim(agent)
	if _, err := testHandler.TaskService.TaskResources(ctx, wid, *late); err == nil {
		t.Fatal("late package accepted")
	}
}

func testResourceClaimConcurrentPin(t *testing.T) {
	ctx := t.Context()
	ws, sub := installResourceFixture(t)
	wid := parseUUID(ws)
	fx := testutil.New(testPool, ws, testUserID)
	var agent, rt, skill string
	if err := testPool.QueryRow(ctx, `SELECT a.id,a.runtime_id,s.skill_id FROM agent a JOIN agent_skill s ON s.agent_id=a.id WHERE a.workspace_id=$1`, ws).Scan(&agent, &rt, &skill); err != nil {
		t.Fatal(err)
	}
	leader := fx.Agent(t, "Local leader", rt)
	squad := fx.Squad(t, "Local squad", leader)
	fx.SquadMember(t, squad, "agent", agent)
	id := fx.Issue(t, "squad scope", testutil.Cols{"assignee_type": "squad", "assignee_id": squad})
	fx.Task(t, leader, testutil.Cols{"runtime_id": rt, "issue_id": id, "squad_id": squad})
	// Hold the same subscription lock as an update. Neither a half-claim
	// nor a collector may cross this transaction boundary.
	writer, err := testPool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Rollback(ctx)
	if _, err = writer.Exec(ctx, `SELECT id FROM resource_subscription WHERE workspace_id=$1 AND id=$2 FOR UPDATE`, ws, sub); err != nil {
		t.Fatal(err)
	}
	locked := func(err error) {
		t.Helper()
		var pg *pgconn.PgError
		if !errors.As(err, &pg) || pg.Code != "55P03" {
			t.Fatalf("expected a retryable lock conflict, got %v", err)
		}
	}
	_, err = testHandler.TaskService.ClaimTask(ctx, parseUUID(leader))
	locked(err)
	locked(pgx.BeginFunc(ctx, testPool, func(tx pgx.Tx) error { return service.CollectResourceSnapshots(ctx, tx, wid) }))
	if dbfx.Count(t, "SELECT count(*) FROM resource_cycle WHERE issue_id=$1", id) != 0 {
		t.Fatal("failed claim fixed the cycle")
	}
	if err = writer.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	dbfx.Exec(t, `INSERT INTO resource_subscription(workspace_id,repository,branch,directory,current_install_id,observed_commit)
 VALUES($1,'https://example.invalid/unrelated','main','resources',gen_random_uuid(),'fixture')`, ws)
	task, err := testHandler.TaskService.ClaimTask(ctx, parseUUID(leader))
	if err != nil || task == nil {
		t.Fatalf("retry: %v", err)
	}
	if dbfx.Count(t, "SELECT count(*) FROM resource_pin WHERE workspace_id=$1", ws) != 1 {
		t.Fatal("unexpected subscription scope")
	}
	dbfx.Exec(t, "UPDATE agent_task_queue SET status='completed' WHERE id=$1", task.ID)
	if result := checkResourceFixture(t, ws, sub, 1, true, resourcetest.ScriptUpdate, 200); result["state"] != "applied" {
		t.Fatal(result)
	}
	fx.Task(t, agent, testutil.Cols{"runtime_id": rt, "issue_id": id, "squad_id": squad})
	worker, err := testHandler.TaskService.ClaimTask(ctx, parseUUID(agent))
	if err != nil || worker == nil {
		t.Fatalf("worker claim: %v", err)
	}
	resources, err := testHandler.TaskService.TaskResources(ctx, wid, *worker)
	if err != nil || len(resources.Skills) != 1 || resources.Skills[0].ID != skill {
		t.Fatalf("worker skills: %+v %v", resources, err)
	}
	for _, f := range resources.Skills[0].Files {
		if f.Path == "scripts/run.js" && bytes.Contains(f.Bytes, []byte("// B")) {
			t.Fatal("role change lost the original snapshot")
		}
	}
}

func TestResourceEditIsolation(t *testing.T) {
	ctx := t.Context()
	ws, _ := installResourceFixture(t)
	fx := testutil.New(testPool, ws, testUserID)
	var agent, rt string
	if err := testPool.QueryRow(ctx, "SELECT id,runtime_id FROM agent WHERE workspace_id=$1", ws).Scan(&agent, &rt); err != nil {
		t.Fatal(err)
	}
	claim := func(issue string) service.AgentSkillData {
		t.Helper()
		fx.Task(t, agent, testutil.Cols{"issue_id": issue, "runtime_id": rt, "originator_user_id": testUserID, "accountable_user_id": testUserID})
		task, err := testHandler.TaskService.ClaimTask(ctx, parseUUID(agent))
		if err != nil || task == nil {
			t.Fatalf("claim: %v", err)
		}
		r, err := testHandler.TaskService.TaskResources(ctx, parseUUID(ws), *task)
		if err != nil || len(r.Skills) != 1 {
			t.Fatalf("load: %v", err)
		}
		dbfx.Exec(t, "UPDATE agent_task_queue SET status='completed' WHERE id=$1", task.ID)
		return r.Skills[0]
	}
	issue := fx.Issue(t, "before")
	first := claim(issue)
	dbfx.Exec(t, `UPDATE skill_file SET content='edited' WHERE skill_id=$1 AND path='scripts/run.js'`, first.ID)
	edited := claim(fx.Issue(t, "edited"))
	if first.SnapshotID == edited.SnapshotID || claim(issue).SnapshotID != first.SnapshotID {
		t.Fatal("edit crossed lifecycle")
	}
	dbfx.Exec(t, "DELETE FROM skill_file WHERE skill_id=$1 AND path='scripts/run.js'", first.ID)
	deleted := claim(fx.Issue(t, "deleted"))
	if len(deleted.Files) != len(first.Files)-1 {
		t.Fatal("deleted script still present")
	}
	dbfx.Exec(t, "INSERT INTO skill_file(skill_id,path,content) VALUES ($1,'scripts/run.js','edited')", first.ID)
	if claim(fx.Issue(t, "restored")).SnapshotID != edited.SnapshotID {
		t.Fatal("restored bytes did not reuse snapshot")
	}
}

func TestResourceDirectChat(t *testing.T) {
	ws, _ := installResourceFixture(t)
	ctx := t.Context()
	var id pgtype.UUID
	if err := testPool.QueryRow(ctx, "SELECT leader_id FROM squad WHERE workspace_id=$1", ws).Scan(&id); err != nil {
		t.Fatal(err)
	}
	cs, err := testHandler.Queries.CreateChatSession(ctx, db.CreateChatSessionParams{WorkspaceID: parseUUID(ws), AgentID: id, CreatorID: parseUUID(testUserID), Title: "direct"})
	if err != nil {
		t.Fatal(err)
	}
	svc := testHandler.TaskService
	if _, err = svc.EnqueueChatTask(ctx, cs, cs.CreatorID, false); err != nil {
		t.Fatal(err)
	}
	task, err := svc.ClaimTask(ctx, id)
	if err != nil || task == nil {
		t.Fatalf("claim: %v", err)
	}
	if _, err := testHandler.Queries.CreateChatMessage(ctx, db.CreateChatMessageParams{
		ChatSessionID: cs.ID, TaskID: task.ID, Role: "user", Content: "hello",
	}); err != nil {
		t.Fatal(err)
	}
	rt, err := testHandler.Queries.GetAgentRuntime(ctx, task.RuntimeID)
	if err != nil {
		t.Fatal(err)
	}
	req := newOwnerDaemonRequest("POST", "/claim", nil)
	if _, err = testHandler.resourcesForDelivery(req, rt, *task); !errors.Is(err, errResourceDaemon) {
		t.Fatalf("missing capability: %v", err)
	}
	req.Header.Set("X-Client-Capabilities", protocol.DaemonCapabilityResourceSnapshotsV1)
	resp, _, _, _, _, failure := testHandler.buildClaimedTaskResponse(req, task, rt, uuidToString(rt.ID), ws)
	if failure != nil || resp.ChatSessionID != uuidToString(cs.ID) || resp.Agent == nil {
		t.Fatalf("chat: %+v", failure)
	}
	for _, skill := range resp.Agent.Skills {
		if skill.SnapshotID != "" || skill.Name == "sample" {
			t.Fatal("chat received subscription skill")
		}
	}
	for _, field := range []*pgtype.UUID{&task.OriginatorUserID, &task.ChatSessionID} {
		old := *field
		*field = id
		if _, err := svc.TaskResources(ctx, rt.WorkspaceID, *task); !errors.Is(err, service.ErrResourceAccess) {
			t.Fatalf("invalid chat: %v", err)
		}
		*field = old
	}
}

func TestResourceDeliveryFailure(t *testing.T) {
	for err, want := range map[error]string{
		service.ErrResourceAccess: "resource_access_denied",
		service.ErrResourceScope:  "resource_scope_mismatch",
		errResourceDaemon:         "agent_error.missing_config",
		errors.New("unexpected"):  "",
	} {
		if got := string(resourceDeliveryFailure(err)); got != want {
			t.Errorf("%v: got %q, want %q", err, got, want)
		}
	}
}
