package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/daemon"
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
	reopened, err := testHandler.Queries.GetIssue(ctx, parseUUID(id))
	if err != nil {
		t.Fatal(err)
	}
	lateUpdate := db.UpdateIssueParams{ProjectID: reopened.ProjectID, Status: pgtype.Text{String: "done", Valid: true}}
	if _, err = testHandler.applyIssueWorkflow(ctx, reopened, &lateUpdate, true, false, false, second); err == nil {
		t.Fatal("old execution closed the reopened issue")
	}
	exec("UPDATE skill_file SET content='// C' WHERE path='scripts/run.js' AND skill_id IN (SELECT id FROM skill WHERE workspace_id=$1)", ws)
	exec("UPDATE agent_task_queue SET status='completed' WHERE id=$1", second.ID)
	third := claim(agent)
	if _, err = testHandler.applyIssueWorkflow(ctx, reopened, &lateUpdate, true, false, false, third); err != nil {
		t.Fatalf("current execution cannot advance reopened issue: %v", err)
	}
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

func TestResourceWorkflowBeforeClaim(t *testing.T) {
	ctx := t.Context()
	ws, rt := resourceInstallWorkspace(t)
	source := resourceInstallSource()
	source["runtime_id"] = rt
	start := resourceInstallPost(t, ws, "prepare", source, 200)
	result := resourceInstallPost(t, ws, "evaluate", resourceInstallCandidate(start["operation_id"], resourcetest.Build(resourcetest.Analysis)), 200)
	sub := result["subscription_id"].(string)
	var flow, agent string
	dbfx.QueryRow(t, `SELECT w.id::text,a.id::text FROM issue_workflow w JOIN agent a ON a.workspace_id=w.workspace_id WHERE w.workspace_id=$1 AND NOT w.is_default AND a.name='分析员'`, ws).Scan(&flow, &agent)
	items := []IssueWorkflowResponse{{ID: flow}}
	testHandler.attachWorkflowResources(ctx, parseUUID(ws), items)
	if source := items[0].Resource; source == nil || source.SubscriptionID != sub || len(source.SquadIDs) != 1 {
		t.Fatalf("source: %+v", source)
	}
	fx := testutil.New(testPool, ws, testUserID)
	project := fx.Project(t, "Test workflow", testutil.Cols{"workflow_id": flow})
	req := newRequest("POST", "/api/issues?workspace_id="+ws, map[string]any{"title": "Analysis", "project_id": project})
	req.Header.Set("X-Workspace-ID", ws)
	w := httptest.NewRecorder()
	testHandler.CreateIssue(w, req)
	var issue struct {
		ID string `json:"id"`
	}
	if w.Code != 201 || json.Unmarshal(w.Body.Bytes(), &issue) != nil {
		t.Fatalf("create: %d %s", w.Code, w.Body)
	}
	if dbfx.Count(t, "SELECT count(*) FROM agent_task_queue WHERE issue_id=$1 AND agent_id=$2", issue.ID, agent) != 1 {
		t.Fatal("first assignment")
	}
	if dbfx.Count(t, "SELECT count(*) FROM resource_cycle WHERE workspace_id=$1 AND issue_id=$2 AND workflow_id=$3", ws, issue.ID, flow) != 1 {
		t.Fatal("not pinned before claim")
	}
	if r := checkResourceFixture(t, ws, sub, 1, true, resourcetest.AddedStep, 200); r["state"] != "applied" {
		t.Fatal(r)
	}
	row, err := testHandler.Queries.GetIssue(ctx, parseUUID(issue.ID))
	if err != nil {
		t.Fatal(err)
	}
	task, err := testHandler.TaskService.ClaimTask(ctx, parseUUID(agent))
	if err != nil || task == nil {
		t.Fatalf("claim: %v", err)
	}
	brief := testHandler.claimProjectWorkflow(ctx, row, task, false, false)
	if brief == nil || strings.Contains(brief.Brief, "确认交付") || !strings.Contains(brief.Brief, "给出数据来源") {
		t.Fatalf("wrong brief: %+v", brief)
	}

	pinned, _, err := service.IssueWorkflowForRun(ctx, testHandler.Queries, row, row.ProjectID)
	if err != nil || pinned == nil || len(pinned.Steps) != 5 {
		t.Fatalf("changed workflow: %+v %v", pinned, err)
	}
	detailReq := withURLParam(newRequest("GET", "/api/issues/"+issue.ID, nil), "id", issue.ID)
	detailReq.Header.Set("X-Workspace-ID", ws)
	detailResp := httptest.NewRecorder()
	testHandler.GetIssue(detailResp, detailReq)
	var detail struct {
		Pinned *PinnedWorkflowResponse `json:"pinned_workflow"`
	}
	if detailResp.Code != 200 || json.Unmarshal(detailResp.Body.Bytes(), &detail) != nil || detail.Pinned == nil ||
		detail.Pinned.ID != flow || len(detail.Pinned.Steps) != len(pinned.Steps) || detail.Pinned.Steps[0].Instructions != "" {
		t.Fatalf("detail did not use pinned columns: %d %+v", detailResp.Code, detail.Pinned)
	}
	projects := []pgtype.UUID{row.ProjectID}
	counts, err := testHandler.Queries.CountProjectIssuesByStatus(ctx, db.CountProjectIssuesByStatusParams{WorkspaceID: row.WorkspaceID, ProjectIds: projects})
	if err != nil || len(counts) != 0 {
		t.Fatalf("mapping plan includes pinned issue: %+v %v", counts, err)
	}
	remapped, err := testHandler.Queries.RemapProjectIssueStatus(ctx, db.RemapProjectIssueStatusParams{WorkspaceID: row.WorkspaceID, ProjectIds: projects, FromStatus: row.Status, ToStatus: "in_review"})
	if err != nil || len(remapped) != 0 {
		t.Fatalf("remapped pinned issue: %+v %v", remapped, err)
	}
	// Simulate an install between the handler's assignee check and insert.
	// The old target must not be committed with the new snapshot.
	_, err = testHandler.IssueService.Create(ctx, service.IssueCreateParams{
		WorkspaceID: row.WorkspaceID, ProjectID: row.ProjectID, Status: row.Status, Title: "Concurrent assignment",
		CreatorID: row.CreatorID, CreatorType: row.CreatorType, AssigneeType: row.AssigneeType, AssigneeID: row.AssigneeID,
	}, service.IssueCreateOpts{AssignmentWorkflow: pinned})
	if !errors.Is(err, service.ErrAssignmentWorkflowChanged) {
		t.Fatalf("stale assignment was not retried: %v", err)
	}
	if dbfx.Count(t, "SELECT count(*) FROM issue WHERE project_id=$1 AND title='Concurrent assignment'", project) != 0 {
		t.Fatal("stale assignment persisted")
	}
	t.Run("permission check does not transfer to a replacement handler", func(t *testing.T) {
		tx, err := testPool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback(ctx)
		next := row
		next.AssigneeID = row.ID
		step, _ := pinned.Step(row.Status)
		checked := &workflowHandoff{def: *pinned, step: step}
		writeCtx := context.WithValue(ctx, checkedHandoffKey{}, checked)
		if err := finishWorkflowWrite(writeCtx, tx, row, next); !errors.Is(err, service.ErrAssignmentWorkflowChanged) {
			t.Fatalf("unverified assignment persisted: %v", err)
		}
		if err := finishWorkflowWrite(ctx, tx, row, next); err != nil {
			t.Fatalf("explicit assignment rejected: %v", err)
		}
	})
	t.Run("retry after package update", func(t *testing.T) {
		tx, err := testPool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback(ctx)
		if _, err := tx.Exec(ctx, "UPDATE agent_task_queue SET status='failed' WHERE id=$1", task.ID); err != nil {
			t.Fatal(err)
		}
		q := db.New(tx)
		retry, err := q.CreateRetryTask(ctx, db.CreateRetryTaskParams{ID: task.ID})
		if err != nil {
			t.Fatal(err)
		}
		if err = service.PinTaskResources(ctx, tx, row.WorkspaceID, retry); err != nil {
			t.Fatal(err)
		}
		before, err := q.ReadTaskResourceCycle(ctx, db.ReadTaskResourceCycleParams{WorkspaceID: row.WorkspaceID, TaskID: task.ID, IssueID: row.ID})
		if err != nil {
			t.Fatal(err)
		}
		after, err := q.ReadTaskResourceCycle(ctx, db.ReadTaskResourceCycleParams{WorkspaceID: row.WorkspaceID, TaskID: retry.ID, IssueID: row.ID})
		if err != nil || before.ID != after.ID || retry.WorkflowStep != task.WorkflowStep {
			t.Fatalf("retry lost workflow: %v", err)
		}
		if resumed := testHandler.claimProjectWorkflow(ctx, row, &retry, false, false); resumed == nil || resumed.Brief != brief.Brief {
			t.Fatal("retry changed the workflow brief")
		}
	})
	t.Run("later project uses current release", func(t *testing.T) {
		other := fx.Project(t, "Another project", testutil.Cols{"workflow_id": flow})
		otherID := fx.Issue(t, "New release", testutil.Cols{"project_id": other})
		fresh, err := testHandler.Queries.GetIssue(ctx, parseUUID(otherID))
		if err != nil {
			t.Fatal(err)
		}
		def, _, err := service.IssueWorkflowForRun(ctx, testHandler.Queries, fresh, fresh.ProjectID)
		if err != nil || def == nil || len(def.Steps) != len(pinned.Steps)+1 {
			t.Fatalf("new project saw old workflow: %v", err)
		}
	})
	// A missing pin must never switch an active task to the updated workflow.
	tx, err := testPool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, "DELETE FROM resource_pin WHERE cycle_id IN (SELECT id FROM resource_cycle WHERE issue_id=$1)", row.ID); err != nil {
		t.Fatal(err)
	}
	if def, _, err := service.IssueWorkflowForRun(ctx, db.New(tx), row, row.ProjectID); err == nil || def != nil {
		t.Fatal("missing pin fell back to live workflow")
	}
	if err := tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	delivery := pinned.Steps[2].StatusKey
	if pinned.Steps[1].NextStatusKey != delivery || pinned.Steps[1].BackStatusKey != "todo" {
		t.Fatal("routes not mapped")
	}
	move := func(status string) {
		t.Helper()
		req := withURLParam(newRequest("PUT", "/api/issues/"+issue.ID, map[string]any{"status": status}), "id", issue.ID)
		req.Header.Set("X-Workspace-ID", ws)
		testutil.Call(t, testHandler.UpdateIssue, req).Want(http.StatusOK)
	}
	count := func() int {
		return int(dbfx.Count(t, "SELECT count(*) FROM agent_task_queue WHERE issue_id=$1", issue.ID))
	}
	for _, status := range []string{"in_review", "todo", "in_review", delivery} {
		move(status)
		step, _ := pinned.Step(status)
		got, kind, id := issueStatusAndAssignee(t, issue.ID)
		if got != status || kind != "agent" || id != step.Handler.ID {
			t.Fatalf("handoff %s: %s %s %s", status, got, kind, id)
		}
		if status == "todo" {
			row, err := testHandler.Queries.GetIssue(ctx, parseUUID(issue.ID))
			if err != nil {
				t.Fatal(err)
			}
			params := db.UpdateIssueParams{ProjectID: row.ProjectID, Status: pgtype.Text{String: "in_review", Valid: true}}
			if _, err := testHandler.applyIssueWorkflow(ctx, row, &params, true, false, false, task); err == nil {
				t.Fatal("previous visit advanced a re-entered step")
			}
		}
		before := count()
		move(status)
		if count() != before {
			t.Fatalf("duplicate dispatch for %s", status)
		}
	}
	// A replacement board still shows the occupied column for this project
	// without offering it as a new workflow step or leaking hidden projects.
	replacement := []IssueWorkflowResponse{{ID: "other", ProjectIDs: []string{project}}, {ID: "hidden"}}
	testHandler.attachWorkflowResources(ctx, parseUUID(ws), replacement)
	retained := replacement[0].RetainedStatuses[project]
	if len(retained) != 1 || retained[0] != delivery || len(replacement[1].RetainedStatuses) != 0 {
		t.Fatalf("retained columns: %+v", replacement)
	}
	before := count()
	move("done")
	if count() != before {
		t.Fatal("terminal dispatch")
	}
}

func TestResourceWorkflowSelectedAfterOrdinaryClaim(t *testing.T) {
	ctx := t.Context()
	ws, rt := resourceInstallWorkspace(t)
	source := resourceInstallSource()
	source["runtime_id"] = rt
	start := resourceInstallPost(t, ws, "prepare", source, 200)
	resourceInstallPost(t, ws, "evaluate", resourceInstallCandidate(start["operation_id"], resourcetest.Build(resourcetest.Analysis)), 200)
	var flow string
	dbfx.QueryRow(t, "SELECT id::text FROM issue_workflow WHERE workspace_id=$1 AND NOT is_default", ws).Scan(&flow)
	fx := testutil.New(testPool, ws, testUserID)
	project := fx.Project(t, "Late selection", testutil.Cols{"workflow_id": flow})
	id := fx.Issue(t, "Move into project")
	// An ordinary claim can already have allocated a cycle before any subscription was involved.
	if _, err := testPool.Exec(ctx, "INSERT INTO resource_cycle(workspace_id,issue_id,generation) VALUES($1,$2,1)", ws, id); err != nil {
		t.Fatal(err)
	}
	req := withURLParam(newRequest("PUT", "/api/issues/"+id, map[string]any{"project_id": project, "enter_workflow_step": true}), "id", id)
	req.Header.Set("X-Workspace-ID", ws)
	testutil.Call(t, testHandler.UpdateIssue, req).Want(http.StatusOK)
	if dbfx.Count(t, `SELECT count(*) FROM resource_cycle c JOIN resource_pin p ON p.cycle_id=c.id
 WHERE c.issue_id=$1 AND c.generation=1 AND c.workflow_id=$2`, id, flow) != 1 {
		t.Fatal("late project assignment did not pin the workflow on the existing cycle")
	}
}

func TestResourceWithdrawalDuringExecution(t *testing.T) {
	ctx := t.Context()
	ws, sub := installResourceFixture(t)
	fx := testutil.New(testPool, ws, testUserID)
	var agent, rt string
	dbfx.QueryRow(t, "SELECT id,runtime_id FROM agent WHERE workspace_id=$1", ws).Scan(&agent, &rt)
	issue := fx.Issue(t, "active subscription", testutil.Cols{"status": "in_progress", "assignee_type": "agent", "assignee_id": agent})
	fx.Task(t, agent, testutil.Cols{"issue_id": issue, "runtime_id": rt, "originator_user_id": testUserID, "accountable_user_id": testUserID})
	task, err := testHandler.TaskService.ClaimTask(ctx, parseUUID(agent))
	if err != nil || task == nil {
		t.Fatal(err)
	}
	runtime, err := testHandler.Queries.GetAgentRuntime(ctx, task.RuntimeID)
	if err != nil {
		t.Fatal(err)
	}
	req := newOwnerDaemonRequest("POST", "/claim", nil)
	req.Header.Set("X-Client-Capabilities", protocol.DaemonCapabilityResourceSnapshotsV1)
	read := func() string {
		t.Helper()
		resources, err := testHandler.resourcesForDelivery(req, runtime, *task)
		if err != nil || len(resources.Skills) != 1 {
			t.Fatalf("snapshot delivery: %v", err)
		}
		return resources.Skills[0].SnapshotID
	}
	initial := read()
	removeResourceFixture(t, ws, sub)
	if read() != initial {
		t.Fatal("withdrawal changed snapshot")
	}
	dbfx.Exec(t, "UPDATE agent SET archived_at=now() WHERE id=$1", agent)
	if _, err := testHandler.resourcesForDelivery(req, runtime, *task); !errors.Is(err, service.ErrResourceAccess) {
		t.Fatalf("archived agent: %v", err)
	}
	dbfx.Exec(t, "UPDATE agent SET archived_at=NULL WHERE id=$1", agent)
	if read() != initial {
		t.Fatal("restored agent lost snapshot")
	}
	// Close the issue and stop the task on different connections.
	tx, err := testPool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, "UPDATE issue SET status='done' WHERE id=$1", issue); err != nil {
		t.Fatal(err)
	}
	stopped := make(chan error, 1)
	go func() {
		_, err := testPool.Exec(ctx, "UPDATE agent_task_queue SET status='completed' WHERE id=$1", task.ID)
		stopped <- err
	}()
	if err = tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err = <-stopped; err != nil {
		t.Fatal(err)
	}
	if dbfx.Count(t, `SELECT count(*) FROM resource_cycle c JOIN resource_execution e ON c.id=e.cycle_id JOIN resource_pin p ON c.id=p.cycle_id WHERE c.issue_id=$1 AND e.task_id=$2 AND c.generation=1 AND p.snapshot_id=$3 AND c.released_at IS NOT NULL`, issue, task.ID, initial) != 1 {
		t.Fatal("closed cycle not released")
	}
}

// Each queued issue belongs to a different project. A claim alone does not
// demonstrate that a worker has entered its directory.
func queueResourceProjects(t *testing.T, ws, rt, key string, count int) map[string]string {
	t.Helper()
	var agent string
	dbfx.QueryRow(t, "SELECT object_id::text FROM resource_binding WHERE workspace_id=$1 AND kind='agent' AND package_key=$2", ws, key).Scan(&agent)
	fx := testutil.New(testPool, ws, testUserID)
	paths := map[string]string{}
	for range count {
		dir := t.TempDir()
		project := fx.Project(t, dir)
		id := fx.Issue(t, "work", testutil.Cols{"project_id": project, "status": "in_progress", "assignee_type": "agent", "assignee_id": agent})
		task := fx.Task(t, agent, testutil.Cols{"issue_id": id, "runtime_id": rt, "originator_user_id": testUserID, "accountable_user_id": testUserID})
		paths[task] = dir
	}
	return paths
}

func claimResourceBatch(t *testing.T, rt string, want int) []db.AgentTaskQueue {
	t.Helper()
	id := parseUUID(rt)
	// The official batch API selects at most one task per agent per poll.
	var tasks []db.AgentTaskQueue
	for {
		batch, _, err := testHandler.TaskService.ClaimTasksForRuntimes(t.Context(), []pgtype.UUID{id}, 10, id)
		if err != nil {
			t.Fatal(err)
		}
		if len(batch) == 0 {
			break
		}
		tasks = append(tasks, batch...)
		if len(tasks) > want {
			t.Fatalf("claimed %d, want %d", len(tasks), want)
		}
		for _, task := range batch {
			dbfx.Exec(t, "UPDATE agent_task_queue SET status='running' WHERE id=$1", task.ID)
		}
	}
	if len(tasks) != want {
		t.Fatalf("claimed %d, want %d", len(tasks), want)
	}
	return tasks
}

func finishResourceTask(t *testing.T, task db.AgentTaskQueue) {
	t.Helper()
	if _, err := testHandler.TaskService.CompleteTask(t.Context(), task.ID, []byte("{}"), "", "", "", false, "", ""); err != nil {
		t.Fatal(err)
	}
}

func exerciseResourceCapacity(t *testing.T, ws, rt, key string, limit int) {
	t.Helper()
	paths := queueResourceProjects(t, ws, rt, key, limit+1)
	locker := daemon.NewLocalPathLocker()
	start := func(task db.AgentTaskQueue) func() {
		id := task.ID.String()
		dir, ok := paths[id]
		if !ok {
			t.Fatalf("unexpected or duplicate task %s", id)
		}
		delete(paths, id)
		release, err := locker.Acquire(t.Context(), dir, id, nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "started"), []byte(id), 0600); err != nil {
			t.Fatal(err)
		}
		return func() { release(); finishResourceTask(t, task) }
	}
	var running []func()
	for _, task := range claimResourceBatch(t, rt, limit) {
		running = append(running, start(task))
	}
	claimResourceBatch(t, rt, 0)
	running[0]()
	running[0] = start(claimResourceBatch(t, rt, 1)[0])
	for _, finish := range running {
		finish()
	}
	claimResourceBatch(t, rt, 0)
	if len(paths) != 0 {
		t.Fatal("unclaimed work")
	}
}

func TestResourceCapacity(t *testing.T) {
	ws, rt := resourceInstallWorkspace(t)
	source := resourceInstallSource()
	source["runtime_id"] = rt
	a := map[string]any{"analyst": 1, "review": 3, "deliver": 5}
	result := applyLimitRelease(t, ws, source, a, "a")
	if result["state"] != "applied" {
		t.Fatal(result)
	}
	for key, limit := range a {
		exerciseResourceCapacity(t, ws, rt, key, limit.(int))
	}
	dbfx.Exec(t, "UPDATE agent_runtime SET max_concurrent_tasks=1 WHERE id=$1", rt)
	exerciseResourceCapacity(t, ws, rt, "deliver", 1)
	dbfx.Exec(t, "UPDATE agent_runtime SET max_concurrent_tasks=NULL WHERE id=$1", rt)
	queueResourceProjects(t, ws, rt, "analyst", 4)
	running := claimResourceBatch(t, rt, 1)
	update := func(rev int, limits map[string]any, commit string) {
		next := applyLimitRelease(t, ws, map[string]any{"subscription_id": result["subscription_id"], "automatic": true, "revision": rev}, limits, commit)
		if next["state"] != "applied" {
			t.Fatal(next)
		}
	}
	update(1, map[string]any{"analyst": 3}, "b")
	running = append(running, claimResourceBatch(t, rt, 2)...)
	update(2, a, "a")
	for _, task := range running {
		claimResourceBatch(t, rt, 0)
		if dbfx.Count(t, "SELECT count(*) FROM agent_task_queue WHERE id=$1 AND status='running'", task.ID) != 1 {
			t.Fatal("task interrupted")
		}
		finishResourceTask(t, task)
	}
	finishResourceTask(t, claimResourceBatch(t, rt, 1)[0])
	claimResourceBatch(t, rt, 0)
}

func TestResourceSharedDirectory(t *testing.T) {
	ws, rt := resourceInstallWorkspace(t)
	source := resourceInstallSource()
	source["runtime_id"] = rt
	applyLimitRelease(t, ws, source, map[string]any{"analyst": 3, "review": 3}, "a")
	for _, key := range []string{"analyst", "review"} {
		queueResourceProjects(t, ws, rt, key, 1)
	}
	tasks := claimResourceBatch(t, rt, 2)
	locker := daemon.NewLocalPathLocker()
	dir := t.TempDir()
	path := filepath.Join(dir, "writer")
	first, second := tasks[0].ID.String(), tasks[1].ID.String()
	unlock, err := locker.Acquire(t.Context(), dir, first, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	if err = os.WriteFile(path, []byte(first), 0600); err != nil {
		t.Fatal(err)
	}
	waiting := make(chan string, 1)
	done := make(chan error, 1)
	go func() {
		release, err := locker.Acquire(t.Context(), dir, second, func(holder string) { waiting <- holder })
		if err == nil {
			err = os.WriteFile(path, []byte(second), 0600)
			release()
		}
		done <- err
	}()
	select {
	case holder := <-waiting:
		if holder != first {
			t.Fatal(holder)
		}
	case err := <-done:
		t.Fatalf("second worker did not wait: %v", err)
	}
	verify := func(want string) {
		got, err := os.ReadFile(path)
		if err != nil || string(got) != want {
			t.Fatal(string(got), err)
		}
	}
	verify(first)
	unlock()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	verify(second)
	for _, task := range tasks {
		finishResourceTask(t, task)
	}
}
