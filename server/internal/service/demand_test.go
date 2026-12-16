package service

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

const demandPreviewJSON = `{"workflow":"pmo-flash","version":"0.8.0-preview.1","input_rules":{"branch_number":{"optional":true,"default_from":"pmo"}},"preparation":["materials","product","planning"],"preview_only":true,"required_capabilities":["demand_workspace_preview_v1"]}`

func TestDemandWorkflowVersions(t *testing.T) {
	for body, valid := range map[string]bool{
		demandPreviewJSON:                                                         true,
		`{"workflow":"other","version":"0.8.0"}`:                                  true,
		strings.Replace(demandPreviewJSON, "_preview_v1", "_v1", 1):               false,
		strings.Replace(demandPreviewJSON, "{", `{"delivery":{},`, 1):             false,
		strings.Replace(demandPreviewJSON, "{", `{"reporting_mode":"future",`, 1): false,
		`{"workflow":"pmo-flash","version":"0.7.0","on_terminal":"reporter"}`:     true,
		`{"workflow":"pmo-flash","version":"0.8.0"}`:                              false,
	} {
		var w ResourceWorkflow
		if err := json.Unmarshal([]byte(body), &w); err != nil {
			t.Fatal(err)
		}
		w.Definition = json.RawMessage(body)
		if validDemandWorkflow(w) != valid {
			t.Fatalf("incorrect contract handling for %s", body)
		}
	}
}

func TestDemandConfirmationScope(t *testing.T) {
	hash := strings.Repeat("a", 64)
	d := demandRecord{Phase: "confirm", Status: "awaiting_user", Round: 2, ActorID: dbid.NewV7(), State: demandState{Acceptance: "manual", AcceptanceResult: "passed", History: []demandHistory{{SHA: hash}}, PublishScope: hash, FinalDigest: hash, Head: hash, CandidateTree: hash, ReportDigest: hash}}
	r := DemandRequest{Phase: d.Phase, Round: d.Round, Choice: "approve", Head: hash, CandidateTree: hash, ReportDigest: hash, FinalDigest: hash, PublishScope: hash}
	if !errors.Is(d.choose(r), ErrDemandConflict) {
		t.Fatal("unapproved history")
	}
	r.IncludeHistory = true
	stale := r
	stale.PublishScope = strings.Repeat("b", 64)
	if !errors.Is(d.choose(stale), ErrDemandConflict) {
		t.Fatal("stale scope")
	}
	if err := d.choose(r); err != nil || d.Phase != "deliver" || d.State.Approval == nil {
		t.Fatalf("approval %v", err)
	}
	no := false
	receipt := &demandReceipt{ReportDigest: hash, FinalDigest: hash, FeatureCommit: hash, MasterCommit: hash, PushedCommit: hash, BusinessChanged: &no}
	if d.verifyReceipt(receipt) {
		t.Fatal("accepted without beta proof")
	}
	receipt.BetaCommit = hash
	receipt.BetaTaskID = "test"
	if !d.verifyReceipt(receipt) {
		t.Fatal("rejected verified receipt")
	}
	receipt.BetaCommit = strings.Repeat("b", 64)
	if d.verifyReceipt(receipt) {
		t.Fatal("accepted beta for a different commit")
	}
}

func TestDemandPreviewHandoff(t *testing.T) { testDemandHandoff(t, "preview") }
func TestDemandDelivery(t *testing.T) {
	for _, mode := range []string{"manual", "automation"} {
		t.Run(mode, func(t *testing.T) { testDemandHandoff(t, mode) })
	}
}
func testDemandHandoff(t *testing.T, mode string) {
	preview := mode == "preview"
	flow := demandPreviewJSON
	caps := []string{protocol.DemandPreviewCapability}
	names := []string{"materials", "product", "planning"}
	phases := []string{"prepare", "materials", "specify", "plan", "tasks"}
	finalPhase := "preview_complete"
	if !preview {
		prefix, _, _ := strings.Cut(flow, `"preview_only"`)
		flow = strings.Replace(prefix, "-preview.1", "", 1) + `"reporting_mode":"platform_async_v1","required_capabilities":["demand_workspace_v1","isolated_commit","merge_master","push_feature","receipt_recovery"],"initial_developer":"developer","reviewer":"review","on_pass":{"manual":"manual-test","automation":"ui-test"},"on_blocked":{"after":2,"assign":"senior","before_threshold":"developer"},"max_review_rounds":10,"delivery":{"requires":["isolated_commit","merge_master","push_feature","receipt_recovery"],"manual":["commit","merge_master","push_feature","beta_task_id","complete"],"merge_from":"master","push_to":"current_feature_branch","force_push":false},"ui_round":{"on_accept":["commit","merge_master","push_feature","complete"],"on_repair":["handoff","review","retest"]}}`
		caps = []string{protocol.DemandCapability, "isolated_commit", "merge_master", "push_feature", "receipt_recovery"}
		names = append(names, "developer", "review", "manual-test", "ui-test", "senior")
		phases = append(phases, "implement", "sync_docs", "changed_lines", "review", mode, "deliver", "archive", "release")
		finalPhase = "released"
	}

	ctx := t.Context()
	tx, err := sharedTestPool(t).Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(context.WithoutCancel(ctx))
	q := db.New(tx)
	svc := NewTaskService(q, tx, nil, events.New())
	ws, actor, issueID, project, sub, cycle, squad, runtime := dbid.NewV7(), dbid.NewV7(), dbid.NewV7(), dbid.NewV7(), dbid.NewV7(), dbid.NewV7(), dbid.NewV7(), dbid.NewV7()
	t.Setenv("MULTICA_LOCAL_MODE", "1")
	t.Setenv("MULTICA_DEMAND_SUBSCRIPTION_ID", util.UUIDToString(sub))
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := tx.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO "user"(id,name,email)VALUES($1,'operator',$2)`, actor, util.UUIDToString(actor)+"@example.invalid")
	exec(`INSERT INTO workspace(id,name,slug,issue_prefix)VALUES($1,'preview',$2,'DMD')`, ws, util.UUIDToString(ws))
	exec(`INSERT INTO member(workspace_id,user_id,role) VALUES($1,$2,'owner')`, ws, actor)
	exec(`INSERT INTO project(id,workspace_id,title,status,priority) VALUES($1,$2,'preview','planned','none')`, project, ws)
	exec(`INSERT INTO project_resource(workspace_id,project_id,resource_type,resource_ref) VALUES($1,$2,'local_directory','{"daemon_id":"local-fixture","local_path":"/tmp/fixture","execution_mode":"worktree"}')`, ws, project)
	exec(`INSERT INTO issue(id,workspace_id,project_id,title,status,priority,creator_id,creator_type,number,position) VALUES($1,$2,$3,'preview','in_progress','none',$4,'member',3,1)`, issueID, ws, project, actor)
	exec(`INSERT INTO agent_runtime(id,workspace_id,daemon_id,name,runtime_mode,provider,status,device_info,metadata,last_seen_at,visibility,owner_id) VALUES($1,$2,'local-fixture','fixture','local','codex','online','test','{}',now(),'private',$3)`, runtime, ws, actor)
	objects := []ResourceObject{{ID: squad, Key: "gflight-international-frontend", Kind: "squad", Value: json.RawMessage(`{"workflow":"pmo-flash"}`)}, {ID: dbid.NewV7(), Key: "pmo-flash", Kind: "workflow", Value: json.RawMessage(flow)}}
	for _, name := range names {
		id := dbid.NewV7()
		objects = append(objects, ResourceObject{ID: id, Key: name, Kind: "agent", Name: name})
		exec(`INSERT INTO agent(id,workspace_id,name,description,runtime_mode,runtime_config,runtime_id,visibility,owner_id)VALUES($1,$2,$3,'','local','{}',$4,'private',$5)`, id, ws, name, runtime, actor)
	}
	for _, o := range objects {
		exec(`INSERT INTO resource_binding(workspace_id,subscription_id,kind,package_key,object_id,upstream)VALUES($1,$2,$3,$4,$5,'{}')`, ws, sub, o.Kind, o.Key, o.ID)
	}
	raw, _ := json.Marshal(objects)
	snap, err := SaveResourceSnapshot(ctx, q, ws, sub, dbid.NewV7(), map[string][]byte{"README.md": []byte("fixture")}, raw)
	if err != nil {
		t.Fatal(err)
	}
	exec(`INSERT INTO resource_cycle(id,workspace_id,issue_id,generation)VALUES($1,$2,$3,1)`, cycle, ws, issueID)
	exec(`INSERT INTO resource_pin(workspace_id,cycle_id,subscription_id,snapshot_id,effective_sha256) SELECT $1,$2,$3,id,effective_sha256 FROM resource_snapshot WHERE workspace_id=$1 AND id=$4`, ws, cycle, sub, snap)
	issue, err := q.GetIssue(ctx, issueID)
	if err != nil {
		t.Fatal(err)
	}
	req := DemandRequest{RequestID: "r1", Entry: "flash", PMO: "FD-123"}
	start := func(r DemandRequest, preview bool) (json.RawMessage, error) {
		return svc.ChangeDemand(ctx, issue, actor, "start", r, preview)
	}
	if _, err = start(req, false); preview && !errors.Is(err, ErrDemandForbidden) {
		t.Fatalf("preview guard: %v", err)
	}
	if _, err = start(req, preview); !errors.Is(err, ErrDemandConflict) || !strings.Contains(err.Error(), "capability_missing") {
		t.Fatalf("missing capability: %v", err)
	}
	if _, err = svc.ChangeDemand(ctx, issue, dbid.NewV7(), "start", req, preview); !errors.Is(err, ErrDemandForbidden) {
		t.Fatal("nonmember start")
	}
	exec(`UPDATE agent_runtime SET metadata=jsonb_build_object('capabilities',$1::text[]) WHERE id=$2`, caps, runtime)
	if _, err = start(req, preview); err != nil {
		t.Fatal(err)
	}
	if _, err = start(req, preview); err != nil {
		t.Fatal(err)
	}
	req.PMO = "FD-456"
	if _, err = start(req, preview); !errors.Is(err, ErrDemandConflict) {
		t.Fatal("duplicate id changed input")
	}
	run := util.UUIDToString(dbid.NewV7())
	for _, phase := range phases {
		d, err := demandRead(ctx, tx, ws, issueID, true, false)
		if err != nil {
			t.Fatal(err)
		}
		change := func(op, choice string) {
			t.Helper()
			r := DemandRequest{RequestID: util.UUIDToString(dbid.NewV7()), Revision: d.Revision, DemandID: util.UUIDToString(d.ID), RunID: util.UUIDToString(d.RunID), Phase: d.Phase, Round: d.Round, Choice: choice, CandidateTree: d.State.CandidateTree, Head: d.State.Head, ReportDigest: d.State.ReportDigest, FinalDigest: d.State.FinalDigest, PublishScope: d.State.PublishScope}
			if _, err := svc.ChangeDemand(ctx, issue, actor, op, r, preview); err != nil {
				t.Fatalf("%s %s: %v", op, d.Phase, err)
			}
			d, err = demandRead(ctx, tx, ws, issueID, true, false)
			if err != nil {
				t.Fatal(err)
			}
		}
		if preview && phase == "specify" {
			old := d.TaskID
			change("cancel", "")
			prior, err := q.GetAgentTask(ctx, old)
			if err != nil || prior.Status != "cancelled" || d.Status != "cancelled_retained" {
				t.Fatalf("cancel: %v %s %s", err, prior.Status, d.Status)
			}
			change("resume", "")
			if d.TaskID == old || d.RunID != util.MustParseUUID(run) || d.Attempt != 2 {
				t.Fatal("failed to resume retained workspace")
			}
		}
		if d.Status == "awaiting_user" {
			choice := "approve"
			if d.Phase == "acceptance" {
				choice = mode
			}
			change("decision", choice)
		}
		if d.Phase != phase || d.Branch != "FD-123" || d.Status == "blocked" || !d.TaskID.Valid {
			t.Fatalf("phase %s: %+v", phase, d)
		}
		task, err := q.GetAgentTask(ctx, d.TaskID)
		if err != nil {
			t.Fatal(err)
		}
		if err = PinTaskResources(ctx, tx, ws, task); err != nil {
			t.Fatal(err)
		}
		c, err := svc.ClaimDemand(ctx, ws, task, "local-fixture", caps, preview)
		if err != nil {
			t.Fatal(err)
		}
		report := protocol.DemandReport{TaskID: c.TaskID, DemandID: c.DemandID, Phase: phase, Round: c.Round, Attempt: c.Attempt, Revision: c.Revision, Epoch: c.Epoch, Outcome: "completed", Evidence: json.RawMessage(`{"worktree":"/tmp/fixture-123"}`), BaseSHA: strings.Repeat("a", 40)}
		if phase != "prepare" {
			report.RunID = run
			report.FeatureRel = "specs/FD-123"
		}
		started := report
		started.Outcome = "started"
		started.Evidence = json.RawMessage(`{"started_at":"2026-01-02T03:04:05Z"}`)
		started.ResultDigest = resourceBlobDigest(started.Evidence)
		for range 2 {
			if err := svc.ReportDemand(ctx, ws, "local-fixture", started); err != nil {
				t.Fatal(err)
			}
		}
		heartbeat := report
		heartbeat.ResultDigest = resourceBlobDigest(heartbeat.Evidence)
		heartbeat.Outcome = "heartbeat"
		if err := svc.ReportDemand(ctx, ws, "local-fixture", heartbeat); err != nil {
			t.Fatal(err)
		}
		sha, digest := strings.Repeat("b", 40), strings.Repeat("c", 64)
		e := demandEvidence{Head: sha, CandidateTree: sha, ReportDigest: digest, Worktree: "/tmp/fixture-123"}
		switch phase {
		case "review":
			e.ReviewResult = "pass"
		case mode:
			e.AcceptanceResult = "passed"
			e.FinalDigest = digest
			e.PublishScope = digest
			e.History = []demandHistory{}
		case "deliver":
			no := false
			e.Receipt = &demandReceipt{Issue: util.UUIDToString(issueID), RunID: run, Branch: d.Branch, Remote: d.Remote, ReportDigest: digest, FinalDigest: digest, FeatureCommit: sha, MasterCommit: sha, PushedCommit: sha, BusinessChanged: &no}
			if mode == "manual" {
				e.Receipt.BetaTaskID = "beta"
				e.Receipt.BetaCommit = sha
			}
		case "archive":
			e.FileCount = 1
			attachment := dbid.NewV7()
			name := d.FeatureRel + "/runs/" + run + "/state.json"
			files, _ := json.Marshal([]demandArchiveFile{{name, digest, 2}})
			e.ManifestDigest = resourceBlobDigest(files)
			exec(`INSERT INTO attachment(id,workspace_id,issue_id,uploader_type,uploader_id,filename,url,content_type,size_bytes)
            VALUES($1,$2,$3,'agent',$4,'state.json','/uploads/test','application/octet-stream',2)`, attachment, ws, d.IssueID, task.AgentID)
			exec(`INSERT INTO demand_archive(workspace_id,demand_id,run_id,manifest_digest,relative_path,size_bytes,sha256,attachment_id,verified_at)VALUES($1,$2,$3,$4,$5,2,$6,$7,now())`, ws, d.ID, d.RunID, e.ManifestDigest, name, digest, attachment)
			exec(`UPDATE demand_archive SET sha256=repeat('a',64) WHERE workspace_id=$1 AND demand_id=$2`, ws, d.ID)
			if d.archiveVerified(ctx, tx, e) {
				t.Fatal("accepted changed archive")
			}
			exec(`UPDATE demand_archive SET sha256=$3 WHERE workspace_id=$1 AND demand_id=$2`, ws, d.ID, digest)
		}
		report.Evidence, err = json.Marshal(e)
		if err != nil {
			t.Fatal(err)
		}
		report.ResultDigest = resourceBlobDigest(report.Evidence)
		stale := report
		stale.Epoch++
		if !errors.Is(svc.ReportDemand(ctx, ws, "local-fixture", stale), ErrDemandConflict) {
			t.Fatal("accepted stale epoch")
		}
		for range 2 {
			if err = svc.ReportDemand(ctx, ws, "local-fixture", report); err != nil {
				t.Fatal(err)
			}
		}
		if err := svc.ReportDemand(ctx, ws, "local-fixture", started); err != nil {
			t.Fatal(err)
		}
		exec(`UPDATE agent_task_queue SET status='completed' WHERE id=$1`, task.ID)
	}
	d, err := demandRead(ctx, tx, ws, issueID, true, false)
	if err != nil {
		t.Fatal(err)
	}
	if d.Phase != finalPhase || d.TaskID.Valid || d.RunID != util.MustParseUUID(run) {
		t.Fatalf("invalid result: %+v", d)
	}
	var count int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM demand_step WHERE workspace_id=$1 AND demand_id=$2`, ws, d.ID).Scan(&count); err != nil || count != len(phases) {
		t.Fatalf("step count %d %v", count, err)
	}
	if _, err := svc.GetDemand(ctx, pgtype.UUID{Bytes: dbid.NewV7().Bytes, Valid: true}, issueID); err == nil {
		t.Fatal("cross-workspace read")
	}
}

func TestDemandReconfirmation(t *testing.T) {
	oldSHA, oldDigest := strings.Repeat("a", 40), strings.Repeat("b", 64)
	merged, scope := strings.Repeat("c", 40), strings.Repeat("d", 64)
	original := protocol.DemandApproval{Head: oldSHA, CandidateTree: oldSHA, ReportDigest: oldDigest, FinalDigest: oldDigest, PublishScope: oldDigest, Acceptance: "manual"}
	d := demandRecord{Phase: "confirm", Status: "awaiting_user", Round: 2, State: demandState{ReconfirmedCommit: merged, OriginalApproval: &original, Head: merged, CandidateTree: merged, ReportDigest: scope, FinalDigest: scope, PublishScope: scope, AcceptanceResult: "passed", History: []demandHistory{}}}
	req := DemandRequest{Phase: d.Phase, Round: d.Round, Choice: "approve", Head: oldSHA, CandidateTree: merged, ReportDigest: scope, FinalDigest: scope, PublishScope: scope}
	if !errors.Is(d.choose(req), ErrDemandConflict) {
		t.Fatal("old head approved")
	}
	req.Head = merged
	if err := d.choose(req); err != nil {
		t.Fatal(err)
	}
	if d.State.Approval.ReconfirmedCommit != merged || d.State.Approval.PublishScope != oldDigest || d.State.Approval.Head != oldSHA {
		t.Fatal("original approval lost")
	}
	changed := false
	receipt := demandReceipt{FeatureCommit: oldSHA, MasterCommit: oldSHA, PushedCommit: merged, BetaTaskID: "test", BetaCommit: merged, BusinessChanged: &changed, ReportDigest: oldDigest, FinalDigest: oldDigest}
	if d.verifyReceipt(&receipt) {
		t.Fatal("missing local review")
	}
	changed = true
	receipt.LocalReview = "passed"
	receipt.LocalAcceptance = "passed"
	receipt.ReconfirmedCommit = merged
	if !d.verifyReceipt(&receipt) {
		t.Fatal("valid reconfirmation rejected")
	}
}
