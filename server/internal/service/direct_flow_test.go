package service

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func TestDirectFlow(t *testing.T) {
	for _, squadMode := range []bool{false, true} {
		name := "single"
		if squadMode {
			name = "squad"
		}
		t.Run(name, func(t *testing.T) {
			flow := "{}"
			names := []string{"materials", "developer"}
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
			exec(`INSERT INTO project_resource(workspace_id,project_id,resource_type,resource_ref) VALUES($1,$2,'local_directory','{"daemon_id":"local-fixture","local_path":"/tmp/fixture","execution_mode":"in_place"}')`, ws, project)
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

			issue.AssigneeID = objects[2].ID
			issue.AssigneeType = pgtype.Text{String: "agent", Valid: true}
			branch := "FD-123"
			var task db.AgentTaskQueue
			// Free text and a subscribed agent never start a development run.
			issue.Title = "Discuss FD-123"
			ordinary, err := svc.enqueueMentionTask(ctx, issue, objects[3].ID, pgtype.UUID{}, false, squad, true, `{"development":{"pmo":"FD-123"}}`, actor, pgtype.UUID{}, OriginDerived)
			if err != nil {
				t.Fatal(err)
			}
			if c, e := svc.ClaimDemand(ctx, ws, ordinary, "local-fixture"); e != nil || c != nil {
				t.Fatal("discussion acquired a branch", e)
			}
			exec("UPDATE agent_task_queue SET status='completed',completed_at=now() WHERE id=$1", ordinary.ID)
			if squadMode {
				branch = "feature/booking"
				issue.AssigneeID = squad
				issue.AssigneeType = pgtype.Text{String: "squad", Valid: true}
			}
			_, err = svc.ChangeDemand(ctx, issue, actor, "start", DemandRequest{Entry: "direct", RequestID: "start", Development: &protocol.Development{PMO: "FD-123", Branch: branch}})
			issue.AssigneeType = pgtype.Text{String: "agent", Valid: true}
			if err != nil {
				t.Fatal(err)
			}
			read := func() *demandRecord {
				d, e := demandRead(ctx, tx, ws, issueID, true, false)
				if e != nil {
					t.Fatal(e)
				}
				return d
			}
			claim := func() *protocol.DemandContext {
				t.Helper()
				if !task.ID.Valid {
					task, err = q.GetAgentTask(ctx, read().TaskID)
					if err != nil {
						t.Fatal(err)
					}
				}
				c, e := svc.ClaimDemand(ctx, ws, task, "local-fixture")
				if e != nil || c == nil || !c.Direct || c.Branch != branch {
					t.Fatalf("claim %+v %v", c, e)
				}
				return c
			}
			head := strings.Repeat("a", 40)
			tree := strings.Repeat("b", 40)
			run := util.UUIDToString(dbid.NewV7())
			report := func(c *protocol.DemandContext, ev protocol.DirectEvidence) {
				t.Helper()
				raw, _ := json.Marshal(ev)
				e := svc.ReportDemand(ctx, ws, "local-fixture", protocol.DemandReport{DemandID: c.DemandID, TaskID: c.TaskID, Epoch: c.Epoch, Phase: c.Phase, RunID: run, BaseSHA: head, Outcome: "completed", Evidence: raw, ResultDigest: resourceBlobDigest(raw)})
				if e != nil {
					t.Fatal(e)
				}
				exec("UPDATE agent_task_queue SET status='completed',completed_at=now() WHERE id=$1", task.ID)
				task = db.AgentTaskQueue{}
			}
			failure := func(c *protocol.DemandContext, reason string) {
				raw := json.RawMessage("{}")
				if err := svc.ReportDemand(ctx, ws, "local-fixture", protocol.DemandReport{DemandID: c.DemandID, TaskID: c.TaskID, Epoch: c.Epoch, Phase: c.Phase, RunID: run, BaseSHA: head, Outcome: "failed", Reason: reason, Evidence: raw, ResultDigest: resourceBlobDigest(raw)}); err != nil {
					t.Fatal(err)
				}
				exec("UPDATE agent_task_queue SET status='failed',completed_at=now() WHERE id=$1", task.ID)
				task = db.AgentTaskQueue{}
			}
			resume := func(choice string) *protocol.DemandContext {
				d := read()
				_, e := svc.ChangeDemand(ctx, issue, actor, "resume", DemandRequest{Revision: d.Revision, RequestID: "retry", DemandID: util.UUIDToString(d.ID), Choice: choice})
				if e != nil {
					t.Fatal(e)
				}
				return claim()
			}
			materials := claim()
			if c, e := svc.ClaimDemand(ctx, ws, ordinary, "local-fixture"); e != nil || c != nil {
				t.Fatal("discussion inherited active binding", e)
			}
			retry := db.AgentTaskQueue{ID: dbid.NewV7(), IssueID: issueID, RerunOfTaskID: ordinary.ID}
			if c, e := svc.ClaimDemand(ctx, ws, retry, "local-fixture"); e != nil || c != nil {
				t.Fatal("discussion retry acquired a branch", e)
			}
			first := task.ID
			if !squadMode {
				oldRun, oldIssue := dbid.NewV7(), dbid.NewV7()
				d := read()
				exec(`INSERT INTO demand_workspace(id,workspace_id,issue_id,project_id,actor_id,resource_id,daemon_id,subscription_id,workflow_version,pmo,branch,owner,state,run_id,status)
 SELECT $1,workspace_id,$2,project_id,actor_id,resource_id,daemon_id,subscription_id,workflow_version,pmo,branch,owner,state,$3,'released' FROM demand_workspace WHERE id=$4`, dbid.NewV7(), oldIssue, oldRun, d.ID)
				d.State.Choice = "reuse"
				d.State.OldRun = util.UUIDToString(oldRun)
				d.State.OldIssue = util.UUIDToString(oldIssue)
				if err := d.save(ctx, tx); err != nil {
					t.Fatal(err)
				}
				raw := json.RawMessage("{}")
				if err := svc.ReportDemand(ctx, ws, "local-fixture", protocol.DemandReport{DemandID: materials.DemandID, TaskID: materials.TaskID, Epoch: materials.Epoch, Phase: materials.Phase, RunID: run, BaseSHA: head, Outcome: "prepared", Evidence: raw, ResultDigest: resourceBlobDigest(raw)}); err != nil {
					t.Fatal(err)
				}
				failure(materials, "member_failed")
				if read().Status != "materials_conflict" {
					t.Fatal("missing choice")
				}
				materials = resume("reuse")
				exec("UPDATE agent_task_queue SET status='failed',completed_at=now() WHERE id=$1", task.ID)
				task = db.AgentTaskQueue{}
				if _, err := svc.GetDemand(ctx, ws, issueID); err != nil {
					t.Fatal(err)
				}
				if d := read(); d.Status != "materials_conflict" || d.State.Choice != "" || d.BlockedReason != "missing_receipt" {
					t.Fatal(d)
				}
				materials = resume("fresh")
				if materials.RunID != run || materials.OldRun != d.State.OldRun || materials.Choice != "fresh" {
					t.Fatal(materials)
				}
			}
			last := task
			report(materials, protocol.DirectEvidence{Tree: tree})
			exec("SAVEPOINT verified_retry")
			retry = db.AgentTaskQueue{ID: dbid.NewV7(), AgentID: last.AgentID, IssueID: issueID, RerunOfTaskID: last.ID}
			if c, e := svc.ClaimDemand(ctx, ws, retry, "local-fixture"); e != nil || c == nil || c.Branch != branch || c.RunID != run {
				t.Fatalf("bound retry lost its run: %+v %v", c, e)
			}
			exec("ROLLBACK TO SAVEPOINT verified_retry")
			exec("UPDATE demand_workspace SET state=state-'last_direct_task' WHERE id=$1", read().ID)
			if _, e := svc.ClaimDemand(ctx, ws, retry, "local-fixture"); e != ErrDemandConflict {
				t.Fatal("unverified legacy retry accepted", e)
			}
			if read().State.OldRun != "" {
				t.Fatal("stale archive")
			}
			issue.AssigneeID = objects[3].ID
			diff, commit := "", ""
			if squadMode {
				diff = "patch"
				commit = strings.Repeat("c", 40)
			}
			for _, choice := range []string{"reject", "approve"} {
				exec("UPDATE issue SET assignee_id=$2,assignee_type='agent',revision=revision+1 WHERE id=$1", issueID, issue.AssigneeID)
				issue, err = q.GetIssue(ctx, issueID)
				if err != nil {
					t.Fatal(err)
				}
				task, err = svc.EnqueueTaskForWorkflowHandoff(ctx, issue, "", actor)
				if err != nil {
					t.Fatal(err)
				}
				writer := claim()
				stale := task
				stale.ID, stale.RetryOfTaskID = dbid.NewV7(), first
				if _, e := svc.ClaimDemand(ctx, ws, stale, "local-fixture"); e != ErrDemandConflict {
					t.Fatal("stale retry inherited handoff", e)
				}
				retry.RerunOfTaskID = first
				if _, e := svc.ClaimDemand(ctx, ws, retry, "local-fixture"); e != ErrDemandConflict {
					t.Fatal("old step escaped binding", e)
				}
				if writer.RecoverWrites {
					t.Fatal("ordinary task granted recovery")
				}
				if choice == "reject" {
					failure(writer, "member_failed")
					writer = resume("")
					if !writer.RecoverWrites || writer.PreviousTree != tree || writer.Approval != nil {
						t.Fatal(writer)
					}
				}
				report(writer, protocol.DirectEvidence{Tree: tree, Diff: diff})
				d := read()
				r := DemandRequest{RequestID: choice, Revision: d.Revision, DemandID: util.UUIDToString(d.ID), RunID: run, Choice: choice, Head: head, CandidateTree: tree}
				if _, err = svc.ChangeDemand(ctx, issue, dbid.NewV7(), "decision", r); err == nil {
					t.Fatal("nonmember")
				}
				if _, err = svc.ChangeDemand(ctx, issue, actor, "decision", r); err != nil {
					t.Fatal(err)
				}
				if choice == "reject" {
					if read().TaskID.Valid {
						t.Fatal("rejected")
					}
					continue
				}
				c := claim()
				if c.Approval == nil || c.Command != protocol.DemandDeliver {
					t.Fatal("no approval")
				}
				if squadMode {
					failure(c, "candidate_changed")
					d = read()
					if d.State.CandidateTree != tree || d.State.Approval != nil || d.Status != "blocked" {
						t.Fatal("lost prior candidate or retained stale approval")
					}
					retry := resume("")
					if retry.PreviousTree != tree || retry.Command != protocol.DemandExecute || retry.Approval != nil {
						t.Fatal(retry)
					}
					report(retry, protocol.DirectEvidence{Tree: tree, Diff: diff})
					r.Revision = read().Revision
					if _, err = svc.ChangeDemand(ctx, issue, actor, "decision", r); err != nil {
						t.Fatal(err)
					}
					c = claim()
					if c.Command != protocol.DemandDeliver || c.Approval == nil {
						t.Fatal(c)
					}
				}
				report(c, protocol.DirectEvidence{Commit: commit})
				if _, err = svc.ChangeDemand(ctx, issue, actor, "decision", r); err != nil || read().State.AcceptanceResult != "passed" || read().State.Commit != commit {
					t.Fatal("replay", err)
				}
			}
		})
	}
}
