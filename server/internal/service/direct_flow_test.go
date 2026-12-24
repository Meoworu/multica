package service

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func developmentFixture(t *testing.T, tx pgx.Tx, workspace, project pgtype.UUID, mode string) {
	t.Helper()
	if _, err := tx.Exec(t.Context(), `INSERT INTO project_resource(workspace_id,project_id,resource_type,resource_ref) VALUES($1,$2,'local_directory',jsonb_build_object('daemon_id','local-fixture','local_path','/tmp/fixture','execution_mode',$3::text))`, workspace, project, mode); err != nil {
		t.Fatal(err)
	}
}

func TestDirectFlow(t *testing.T) {
	for _, name := range []string{"single-ui", "single-ui-assigned", "single-batch", "single-batch-change", "single", "squad", "delegated", "material-v2", "confirmation", "single-worktree", "delegated-worktree", "single-in_place", "delegated-in_place"} {
		squadMode := !strings.HasPrefix(name, "single")
		managed := strings.HasSuffix(name, "-worktree") || strings.HasSuffix(name, "-in_place")
		t.Run(name, func(t *testing.T) {

			names := []string{"materials", "developer", "review", "manual-test", "senior", "product"}
			if name == "confirmation" || managed {
				names = []string{"materials", "developer", "review", "manual-test", "senior", "planning", "product"}
			}
			if strings.HasPrefix(name, "single-ui") {
				names = append(names, "ui-test")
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
			developmentFixture(t, tx, ws, project, "in_place")
			exec(`INSERT INTO issue(id,workspace_id,project_id,title,status,priority,creator_id,creator_type,number,position) VALUES($1,$2,$3,'preview','in_progress','none',$4,'member',3,1)`, issueID, ws, project, actor)
			exec(`INSERT INTO agent_runtime(id,workspace_id,daemon_id,name,runtime_mode,provider,status,device_info,metadata,last_seen_at,visibility,owner_id) VALUES($1,$2,'local-fixture','fixture','local','codex','online','test','{}',now(),'private',$3)`, runtime, ws, actor)
			exec(`UPDATE agent_runtime SET metadata='{"capabilities":["materials_confirmation_v2"]}' WHERE id=$1`, runtime)
			objects := []ResourceObject{{ID: squad, Key: "gflight-international-frontend", Kind: "squad", Value: json.RawMessage(`{"key":"gflight-international-frontend","handoff_mode":"direct","material_input_version":2,"required_capabilities":["materials_confirmation_v2"]}`)}, {ID: dbid.NewV7(), Key: "coordinator", Kind: "agent"}}
			for _, name := range names {
				id := dbid.NewV7()
				objects = append(objects, ResourceObject{ID: id, Key: name, Kind: "agent", Name: name})
				exec(`INSERT INTO agent(id,workspace_id,name,description,runtime_mode,runtime_config,runtime_id,visibility,owner_id)VALUES($1,$2,$3,'','local','{}',$4,'private',$5)`, id, ws, name, runtime, actor)
			}
			exec("INSERT INTO squad(id,workspace_id,name,leader_id,creator_id,handoff_mode) VALUES($1,$2,'test',$3,$4,'direct')", squad, ws, objects[2].ID, actor)
			for _, o := range objects {
				if o.Kind == "agent" && o.ID != objects[1].ID {
					exec("INSERT INTO squad_member(squad_id,member_type,member_id,role) VALUES($1,'agent',$2,$3)", squad, o.ID, o.Key)
				}
				exec(`INSERT INTO resource_binding(workspace_id,subscription_id,kind,package_key,object_id,upstream)VALUES($1,$2,$3,$4,$5,'{}')`, ws, sub, o.Kind, o.Key, o.ID)
			}
			files := map[string][]byte{"README.md": []byte("fixture")}
			if name == "confirmation" || managed {
				for _, role := range []string{"planning", "product"} {
					for i, o := range objects {
						if o.Key == role {
							objects[i].Value = json.RawMessage(`{"instructions":"frontend_confirmation_v1"}`)
						}
					}
				}
				for _, suffix := range []string{"clarify", "fe-flash-clarify", "analyze"} {
					files["skills/gflight-speckit-"+suffix+"/SKILL.md"] = []byte(protocol.ConfirmationCapability)
				}
			}
			if managed {
				objects[0].Value = json.RawMessage(`{"key":"gflight-international-frontend","handoff_mode":"direct","material_input_version":2,"required_capabilities":["materials_confirmation_v2","frontend_interaction_v1"]}`)
				exec(`UPDATE agent_runtime SET metadata='{"capabilities":["materials_confirmation_v2","frontend_confirmation_v1","frontend_interaction_v1"]}' WHERE id=$1`, runtime)
				if strings.HasSuffix(name, "-worktree") {
					exec(`UPDATE project_resource SET resource_ref=resource_ref||'{"execution_mode":"worktree"}'::jsonb WHERE project_id=$1`, project)
				}
			}
			raw, _ := json.Marshal(objects)
			upstream, _ := json.Marshal(objects[0])
			exec(`UPDATE resource_binding SET upstream=$3 WHERE workspace_id=$1 AND object_id=$2`, ws, squad, upstream)
			snap, err := SaveResourceSnapshot(ctx, q, ws, sub, dbid.NewV7(), files, raw)
			if err != nil {
				t.Fatal(err)
			}
			exec(`INSERT INTO resource_cycle(id,workspace_id,issue_id,generation)VALUES($1,$2,$3,1)`, cycle, ws, issueID)
			exec(`INSERT INTO resource_pin(workspace_id,cycle_id,subscription_id,snapshot_id,effective_sha256) SELECT $1,$2,$3,id,effective_sha256 FROM resource_snapshot WHERE workspace_id=$1 AND id=$4`, ws, cycle, sub, snap)
			issue, err := q.GetIssue(ctx, issueID)
			if err != nil {
				t.Fatal(err)
			}

			if name == "single-in_place" || name == "single-worktree" {
				rt, e := q.GetAgentRuntime(ctx, runtime)
				if e != nil {
					t.Fatal(e)
				}
				t.Run("lease-and-resource-recovery", func(t *testing.T) {
					child, err := tx.Begin(ctx)
					if err != nil {
						t.Fatal(err)
					}
					defer child.Rollback(ctx)
					svc := NewTaskService(db.New(child), child, nil, events.New())
					if err = saveDevelopment(ctx, child, issue, actor, protocol.Development{PMO: "FD-77"}, "create", ""); err != nil {
						t.Fatal(err)
					}
					claim := func() *protocol.DevelopmentPreparation {
						t.Helper()
						cmd, e := svc.ClaimDevelopment(ctx, rt)
						if e != nil || cmd == nil {
							t.Fatal(cmd, e)
						}
						return cmd
					}
					first := claim()
					if name == "single-in_place" {
						other := dbid.NewV7()
						if _, err = child.Exec(ctx, `INSERT INTO issue(id,workspace_id,project_id,title,status,priority,creator_id,creator_type,number,position) VALUES($1,$2,$3,'other','in_progress','none',$4,'member',4,2)`, other, ws, project, actor); err != nil {
							t.Fatal(err)
						}
						second, err := db.New(child).GetIssue(ctx, other)
						if err != nil {
							t.Fatal(err)
						}
						if err = saveDevelopment(ctx, child, second, actor, protocol.Development{PMO: "FD-78"}, "other", ""); err != nil {
							t.Fatal(err)
						}
						if cmd, err := svc.ClaimDevelopment(ctx, rt); err != nil || cmd != nil {
							t.Fatal("directory already occupied", cmd, err)
						}
						view, err := svc.GetDemand(ctx, ws, other, actor)
						if err != nil || !strings.Contains(string(view), "directory_busy") {
							t.Fatal(string(view), err)
						}
						if err = CancelIssueConfirmation(ctx, child, second, actor); err != nil {
							t.Fatal(err)
						}
					}
					if _, err = child.Exec(ctx, `UPDATE development_request SET binding=binding||jsonb_build_object('until',now()-interval '1 second') WHERE issue_id=$1`, issueID); err != nil {
						t.Fatal(err)
					}
					next := claim()
					if next.Revision <= first.Revision || next.Context.RunID != first.Context.RunID {
						t.Fatal(next)
					}
					report := func(c *protocol.DevelopmentPreparation) {
						t.Helper()
						if e := svc.ReportDevelopment(ctx, rt, protocol.PreparationResult{ID: c.ID, Revision: c.Revision, Head: strings.Repeat("a", 40), Directory: "/tmp/fixture", Branch: c.Context.Branch}); e != nil {
							t.Fatal(e)
						}
					}
					report(first)
					if _, err = child.Exec(ctx, `UPDATE project_resource SET resource_ref=resource_ref||'{"local_path":"/tmp/other"}' WHERE project_id=$1`, project); err != nil {
						t.Fatal(err)
					}
					report(next)
					view, err := svc.GetDemand(ctx, ws, issueID, actor)
					if err != nil || !strings.Contains(string(view), "resource_changed") {
						t.Fatal(string(view), err)
					}
					resume := DemandRequest{RequestID: "continue", DemandID: next.ID, Revision: first.Revision}
					if _, err = svc.RequestDevelopment(ctx, issue, actor, "resume", resume); err != ErrDemandConflict {
						t.Fatal("stale resume", err)
					}
					resume.Revision = next.Revision
					if _, err = svc.RequestDevelopment(ctx, issue, actor, "resume", resume); err != nil {
						t.Fatal(err)
					}
					fresh := claim()
					if fresh.ID == first.ID || !strings.Contains(string(fresh.Resource), "/tmp/other") {
						t.Fatal(fresh)
					}
					if err = CancelIssueConfirmation(ctx, child, issue, actor); err != nil {
						t.Fatal(err)
					}
					report(fresh)
					if svc.DevelopmentWaiting(ctx, issue) {
						t.Fatal("cancelled preparation still active")
					}
				})
				for _, scenario := range []string{"close-ready", "backlog", "agent", "developer", "resume-operator", "document"} {
					t.Run(scenario, func(t *testing.T) {
						child, err := tx.Begin(ctx)
						if err != nil {
							t.Fatal(err)
						}
						defer child.Rollback(ctx)
						q := db.New(child)
						svc := NewTaskService(q, child, nil, events.New())
						must := func(err error) {
							t.Helper()
							if err != nil {
								t.Fatal(err)
							}
						}
						run := func(sql string, args ...any) { t.Helper(); _, err := child.Exec(ctx, sql, args...); must(err) }
						target := objects[3].ID
						if scenario == "agent" {
							run("DELETE FROM resource_binding WHERE object_id=$1", target)
						}
						if scenario == "document" {
							target = objects[2].ID
						}
						if scenario != "close-ready" {
							run("UPDATE issue SET assignee_type='agent',assignee_id=$2 WHERE id=$1", issueID, target)
						}
						if scenario == "backlog" {
							run("UPDATE issue SET status='backlog' WHERE id=$1", issueID)
						}
						i, err := q.GetIssue(ctx, issueID)
						must(err)
						must(saveDevelopment(ctx, child, i, actor, protocol.Development{PMO: "FD-42"}, "create", ""))
						cmd, err := svc.ClaimDevelopment(ctx, rt)
						must(err)
						if cmd == nil {
							t.Fatal("expected preparation")
						}
						if scenario == "resume-operator" {
							run("UPDATE development_request SET actor_id=$2 WHERE issue_id=$1", issueID, dbid.NewV7())
							run("UPDATE development_request SET stage='blocked',reason='dispatch_unavailable',binding=binding||jsonb_build_object('result',$2::jsonb) WHERE issue_id=$1", issueID, protocol.PreparationResult{Directory: "/tmp/fixture", Branch: "FD-42", Head: strings.Repeat("a", 40)})
							_, err = svc.RequestDevelopment(ctx, i, actor, "resume", DemandRequest{RequestID: "other-member", DemandID: cmd.ID, Revision: cmd.Revision})
							must(err)
							_, err = svc.ClaimDevelopment(ctx, rt)
							must(err)
						} else {
							result := protocol.PreparationResult{ID: cmd.ID, Revision: cmd.Revision, Directory: "/tmp/fixture", Branch: "FD-42", Head: strings.Repeat("a", 40)}
							for range 2 {
								must(svc.ReportDevelopment(ctx, rt, result))
							}
						}
						if scenario == "backlog" {
							var n int
							must(child.QueryRow(ctx, "SELECT count(*) FROM agent_task_queue WHERE issue_id=$1", issueID).Scan(&n))
							if n != 0 {
								t.Fatal("parked issue started agent")
							}
							run("UPDATE issue SET status='in_progress' WHERE id=$1", issueID)
							_, err = svc.ClaimDevelopment(ctx, rt)
							must(err)
						}
						if scenario == "close-ready" {
							run("UPDATE issue SET status='done' WHERE id=$1", issueID)
							i.Status = "done"
							_, err = StopClosedIssueWakeups(ctx, q, i)
							must(err)
							if svc.DevelopmentWaiting(ctx, i) {
								t.Fatal("terminal issue owns checkout")
							}
							return
						}
						var first pgtype.UUID
						must(child.QueryRow(ctx, "SELECT id FROM agent_task_queue WHERE issue_id=$1", issueID).Scan(&first))
						pending, err := q.GetAgentTask(ctx, first)
						must(err)
						if pending.AgentID != target || pending.OriginatorUserID != actor {
							t.Fatal("wrong assignee or operator")
						}
						if scenario == "document" {
							d, err := demandRead(ctx, child, ws, issueID, true, true)
							must(err)
							d.Phase = "planning"
							d.State.Materials.HandedOff = true
							d.State.CandidateTree = strings.Repeat("b", 40)
							must(d.save(ctx, child))
							req := DemandRequest{RequestID: "edit-doc", DemandID: d.ID.String(), Revision: d.Revision, Development: &protocol.Development{PMO: d.PMO, Branch: d.Branch, TechDocURL: "https://example.feishu.cn/docx/new"}}
							for range 2 {
								_, err = svc.RequestDevelopment(ctx, i, actor, "edit", req)
								must(err)
							}
							if stale, err := svc.ClaimDemand(ctx, ws, pending, "local-fixture", protocol.MaterialsCapability, protocol.InteractionCapability, protocol.ConfirmationCapability); err == nil || stale != nil {
								t.Fatal("stale task admitted")
							}
							_, err = svc.ClaimDevelopment(ctx, rt)
							must(err)
							next, err := demandRead(ctx, child, ws, issueID, true, true)
							must(err)
							if next.TaskID.Valid || next.RunID != d.RunID || next.State.CandidateTree != "" || next.State.SourceRevision <= d.State.SourceRevision {
								t.Fatal("stale evidence or checkout changed")
							}
							run("UPDATE agent_task_queue SET status='completed',completed_at=now() WHERE id=$1", first)
							for range 2 {
								_, err = svc.ClaimDevelopment(ctx, rt)
								must(err)
							}
							next, err = demandRead(ctx, child, ws, issueID, true, true)
							must(err)
							if !next.TaskID.Valid || next.TaskID == first || next.RunID != d.RunID || next.Phase != "materials" {
								t.Fatal("document refresh did not resume")
							}
							return
						}
						if _, err = svc.ClaimDemand(ctx, ws, pending, "local-fixture"); err == nil {
							t.Fatal("old daemon accepted")
						}
						c, err := svc.ClaimDemand(ctx, ws, pending, "local-fixture", protocol.PreparedAgentCapability)
						must(err)
						if c == nil || !c.ValidExecutionVersion() || !c.PreparedAgent || c.RunID != cmd.Context.RunID || c.Branch != "FD-42" {
							t.Fatal("wrong prepared assignment", c)
						}
						var count int
						must(child.QueryRow(ctx, "SELECT count(*) FROM agent_task_queue WHERE issue_id=$1", issueID).Scan(&count))
						if count != 1 {
							t.Fatal(count)
						}
						if scenario == "agent" {
							run("UPDATE issue SET assignee_id=$2 WHERE id=$1", issueID, objects[2].ID)
							_, err = svc.ClaimDevelopment(ctx, rt)
							must(err)
							must(child.QueryRow(ctx, "SELECT count(*) FROM agent_task_queue WHERE issue_id=$1", issueID).Scan(&count))
							if count != 1 {
								t.Fatal("old writer still running")
							}
							run("UPDATE agent_task_queue SET status='completed',completed_at=now() WHERE id=$1", first)
							_, err = svc.ClaimDevelopment(ctx, rt)
							must(err)
							attached, err := demandRead(ctx, child, ws, issueID, true, true)
							must(err)
							if attached.State.Agent != objects[2].ID || attached.RunID.String() != cmd.Context.RunID {
								t.Fatal("wrong reassignment")
							}
							i.Status = "done"
							run("UPDATE issue SET status='done' WHERE id=$1", issueID)
							_, err = StopClosedIssueWakeups(ctx, q, i)
							must(err)
							released, err := demandRead(ctx, child, ws, issueID, true, true)
							must(err)
							if released.Status != "released" || released.TaskID.Valid {
								t.Fatal("closed run still owns branch")
							}
							run("UPDATE agent_task_queue SET status='completed',completed_at=now() WHERE id=$1", attached.TaskID)
							raw, err := svc.GetDemand(ctx, ws, i.ID, actor)
							must(err)
							if !strings.Contains(string(raw), `"status":"released"`) {
								t.Fatal("late completion reactivated closed issue", string(raw))
							}
						}
					})
				}
				for _, entry := range []string{"manual", "quick"} {
					for _, owner := range []string{"member", "agent", "squad", ""} {
						t.Run(entry+"/"+owner, func(t *testing.T) {
							child, e := tx.Begin(ctx)
							if e != nil {
								t.Fatal(e)
							}
							defer child.Rollback(ctx)
							q := db.New(child)
							svc := NewTaskService(q, child, nil, events.New())
							var assigned pgtype.UUID
							switch owner {
							case "agent":
								assigned = objects[2].ID
							case "squad":
								assigned = squad
							case "member":
								assigned = actor
							}
							issues := NewIssueService(q, child, events.New(), nil, svc)
							created, e := issues.Create(ctx, IssueCreateParams{
								WorkspaceID: ws, ProjectID: project, Title: entry, Status: "in_progress", Priority: "none",
								CreatorType: "member", CreatorID: actor,
								AssigneeType: pgtype.Text{String: owner, Valid: owner != ""}, AssigneeID: assigned,
								Development: &protocol.Development{PMO: "FD-447631"},
							}, IssueCreateOpts{})
							if e != nil || created.AssignedTaskID.Valid {
								t.Fatal("create before readiness", e)
							}
							i := created.Issue
							issueID := i.ID
							if !svc.DevelopmentWaiting(ctx, i) {
								t.Fatal("missing readiness gate")
							}
							cmd, e := svc.ClaimDevelopment(ctx, rt)
							if e != nil || cmd == nil || cmd.Context.Branch != "FD-447631" || !strings.HasSuffix(name, cmd.Context.ExecutionMode) {
								t.Fatal(cmd, e)
							}
							if dup, e := svc.ClaimDevelopment(ctx, rt); e != nil || dup != nil {
								t.Fatal(dup, e)
							}
							var count int
							check := func(want int) {
								t.Helper()
								if e := child.QueryRow(ctx, `SELECT count(*) FROM agent_task_queue WHERE issue_id=$1`, i.ID).Scan(&count); e != nil || count != want {
									t.Fatal(count, want, e)
								}
							}
							check(0)
							result := protocol.PreparationResult{ID: cmd.ID, Revision: cmd.Revision, Directory: "/tmp/fixture", Head: strings.Repeat("a", 40), Branch: cmd.Context.Branch}
							for range 2 {
								if e = svc.ReportDevelopment(ctx, rt, result); e != nil {
									t.Fatal(e)
								}
							}
							if owner == "" && entry == "quick" {
								check(0)
								if _, e = child.Exec(ctx, `UPDATE issue SET assignee_type='agent',assignee_id=$2 WHERE id=$1`, issueID, objects[2].ID); e != nil {
									t.Fatal(e)
								}
								for range 2 {
									if cmd, err := svc.ClaimDevelopment(ctx, rt); err != nil || cmd != nil {
										t.Fatal("reassignment must reuse ready branch", cmd, err)
									}
								}
								check(1)
								return
							}
							if owner == "agent" || owner == "squad" {
								check(1)
								if entry == "quick" {
									d, e := demandRead(ctx, child, ws, i.ID, true, true)
									if e != nil {
										t.Fatal(e)
									}
									d.Status = "released"
									d.State.AcceptanceResult = "passed"
									d.TaskID = pgtype.UUID{}
									if e = d.save(ctx, child); e != nil {
										t.Fatal(e)
									}
									i, e = q.GetIssue(ctx, i.ID)
									if e != nil || i.Status != "done" {
										t.Fatal(i.Status, e)
									}
									for range 2 {
										if _, e = svc.RequestDevelopment(ctx, i, actor, "redevelop", DemandRequest{RequestID: "new-run", Revision: d.Revision, DemandID: d.ID.String()}); e != nil {
											t.Fatal(e)
										}
									}
									fresh, e := svc.ClaimDevelopment(ctx, rt)
									if e != nil || fresh == nil || fresh.Context.RunID == cmd.Context.RunID {
										t.Fatal(fresh, e)
									}
									check(1)
									return
								}
							} else {
								check(0)
							}
							raw, e := svc.GetDemand(ctx, ws, i.ID, actor)
							if e != nil || !strings.Contains(string(raw), "/tmp/fixture") {
								t.Fatal(string(raw), e)
							}
							var before demandRecord
							if e = json.Unmarshal(raw, &before); e != nil {
								t.Fatal(e)
							}
							if !assigned.Valid {
								doc := protocol.Development{PMO: before.PMO, TechDocURL: "https://example.feishu.cn/docx/a"}
								updated, err := svc.RequestDevelopment(ctx, i, actor, "edit", DemandRequest{RequestID: "document", DemandID: before.ID.String(), Revision: before.Revision, Development: &doc})
								if err != nil {
									t.Fatal(err)
								}
								if err = json.Unmarshal(updated, &before); err != nil || before.ID.String() != cmd.ID || before.Status != "ready" || before.State.TechDocURL != doc.TechDocURL {
									t.Fatal(string(updated), err)
								}
							}
							req := DemandRequest{RequestID: "edit-branch", DemandID: before.ID.String(), Revision: before.Revision, Development: &protocol.Development{PMO: "FD-447631", Branch: "feature/edited"}}
							for range 2 {
								if _, e := svc.RequestDevelopment(ctx, i, actor, "edit", req); e != nil {
									t.Fatal(e)
								}
							}
							if e := svc.ReportDevelopment(ctx, rt, result); e != nil {
								t.Fatal(e)
							}
							if before.TaskID.Valid {
								if stale, e := svc.ClaimDevelopment(ctx, rt); e != nil || stale != nil {
									t.Fatal("concurrent write", stale, e)
								}
								if _, e := child.Exec(ctx, `UPDATE agent_task_queue SET status='completed',completed_at=now() WHERE id=$1`, before.TaskID); e != nil {
									t.Fatal(e)
								}
							}
							replacement, e := svc.ClaimDevelopment(ctx, rt)
							if e != nil || replacement == nil || replacement.Context.Branch != "feature/edited" || replacement.Context.RunID == cmd.Context.RunID {
								t.Fatal(replacement, e)
							}
						})
					}
				}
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
			if strings.HasPrefix(name, "delegated") {
				leader := objects[3].ID
				exec("UPDATE issue SET assignee_type='squad',assignee_id=$2,revision=revision+1 WHERE id=$1", issueID, squad)
				exec("UPDATE squad SET leader_id=$2 WHERE id=$1", squad, leader)
				exec("UPDATE agent_task_queue SET is_leader_task=true,squad_id=$2,originator_user_id=$3 WHERE id=$1", ordinary.ID, squad, actor)
				note := `{"development":{"pmo":"FD-123","branch":"feature/booking","tech_doc_url":"https://example.feishu.cn/docx/a"}}`
				c, e := q.CreateComment(ctx, db.CreateCommentParams{ID: dbid.NewV7(), IssueID: issueID, WorkspaceID: ws, AuthorType: "agent", AuthorID: leader, SourceTaskID: ordinary.ID, Type: "comment", Content: note})
				if e != nil {
					t.Fatal(e)
				}
				if _, e := svc.StartDelegatedDemand(ctx, issue, c.Comment(), objects[4].ID); e == nil {
					t.Fatal("unrelated agent started materials")
				}
				for range 2 {
					if handled, e := svc.StartDelegatedDemand(ctx, issue, c.Comment(), objects[2].ID); !handled || e == nil {
						t.Fatal("agent comment alone cannot create user intent")
					}
				}
				dev := protocol.Development{PMO: "FD-123", Branch: branch, TechDocURL: "https://example.feishu.cn/docx/a"}
				req := DemandRequest{RequestID: "user-continue", Entry: "direct", Development: &dev}
				if managed {
					for range 2 {
						if _, e = svc.RequestDevelopment(ctx, issue, actor, "resume", req); e != nil {
							t.Fatal(e)
						}
					}
					rt, e := q.GetAgentRuntime(ctx, runtime)
					if e != nil {
						t.Fatal(e)
					}
					cmd, e := svc.ClaimDevelopment(ctx, rt)
					if e != nil || cmd == nil {
						t.Fatal(cmd, e)
					}
					if e = svc.ReportDevelopment(ctx, rt, protocol.PreparationResult{ID: cmd.ID, Revision: cmd.Revision, Directory: "/tmp/fixture", Head: strings.Repeat("a", 40), Branch: branch}); e != nil {
						t.Fatal(e)
					}
				} else if _, e = svc.ChangeDemand(ctx, issue, actor, "start", req); e != nil {
					t.Fatal(e)
				}
				handled, e := svc.StartDelegatedDemand(ctx, issue, c.Comment(), objects[2].ID)
				if e != nil || !handled {
					t.Fatal("leader delegation failed", e)
				}
				exec("UPDATE squad SET leader_id=$2 WHERE id=$1", squad, objects[2].ID)
			} else {
				_, err = svc.ChangeDemand(ctx, issue, actor, "start", DemandRequest{Entry: "direct", RequestID: "start", Development: &protocol.Development{PMO: "FD-123", Branch: branch, TechDocURL: "https://example.feishu.cn/docx/a"}})
			}
			issue.AssigneeType = pgtype.Text{String: "agent", Valid: true}
			if err != nil {
				t.Fatal(err)
			}
			if initial, e := demandRead(ctx, tx, ws, issueID, true, false); e != nil || !initial.TaskID.Valid || initial.BaseSHA != "" || initial.Branch != branch {
				t.Fatal("binding and enqueue must precede preparation", e)
			}
			if managed {
				d, e := demandRead(ctx, tx, ws, issueID, true, false)
				if e != nil {
					t.Fatal(e)
				}
				pending, e := q.GetAgentTask(ctx, d.TaskID)
				if e != nil {
					t.Fatal(e)
				}
				exec(`INSERT INTO resource_execution(workspace_id,task_id,cycle_id) VALUES($1,$2,$3) ON CONFLICT DO NOTHING`, ws, pending.ID, cycle)
				if _, e = svc.ClaimDemand(ctx, ws, pending, "local-fixture", protocol.MaterialsCapability); e == nil {
					t.Fatal("legacy daemon accepted")
				}
				c, e := svc.ClaimDemand(ctx, ws, pending, "local-fixture", protocol.MaterialsCapability, protocol.ConfirmationCapability, protocol.InteractionCapability)
				if e != nil || c == nil || !c.Interaction || !strings.HasSuffix(name, c.ExecutionMode) || c.WorkspaceKey != c.RunID || c.Branch != branch {
					t.Fatal(c, e)
				}
				raw := json.RawMessage("{}")
				if e = svc.ReportDemand(ctx, ws, "local-fixture", protocol.DemandReport{DemandID: c.DemandID, TaskID: c.TaskID, Revision: c.Revision, Epoch: c.Epoch, Phase: c.Phase, RunID: c.RunID, BaseSHA: strings.Repeat("a", 40), Outcome: "prepared", Evidence: raw, ResultDigest: resourceBlobDigest(raw)}); e != nil {
					t.Fatal(e)
				}
				exec("DELETE FROM demand_workspace WHERE id=$1", d.ID)
				if _, e = svc.ClaimDemand(ctx, ws, pending, "local-fixture"); e == nil {
					t.Fatal("missing binding fell back")
				}
				return
			}
			if name == "material-v2" || name == "confirmation" {
				readNew := func() *demandRecord {
					d, e := demandRead(ctx, tx, ws, issueID, true, false)
					if e != nil {
						t.Fatal(e)
					}
					return d
				}
				claimNew := func() *protocol.DemandContext {
					d := readNew()
					pending, e := q.GetAgentTask(ctx, d.TaskID)
					if e != nil {
						t.Fatal(e)
					}
					exec(`INSERT INTO resource_execution(workspace_id,task_id,cycle_id) VALUES($1,$2,$3) ON CONFLICT DO NOTHING`, ws, pending.ID, cycle)
					c, e := svc.ClaimDemand(ctx, ws, pending, "local-fixture", protocol.MaterialsCapability, protocol.ConfirmationCapability)
					if e != nil {
						t.Fatal(e)
					}
					return c
				}
				c := claimNew()
				m := c.Materials
				if c.Version != 2 || m == nil || m.Approval != nil {
					t.Fatal("new flow not selected")
				}
				b := &protocol.RequirementBasis{Version: 2, TaskID: m.Input.TaskID, RunID: m.Input.RunID, PMO: m.Input.PMO, SourceRevision: 1, Revision: strings.Repeat("a", 64), BasisDigest: strings.Repeat("a", 64), RequirementText: m.Input.RequirementText, HasBasis: true}
				question := &protocol.MaterialQuestion{Kind: "materials-review", QuestionID: c.TaskID, TaskID: b.TaskID, RunID: b.RunID, SourceRevision: 1, BasisDigest: b.BasisDigest, AvailableActions: []string{"confirm_materials", "supplement_materials"}, Display: "Confirm current materials"}
				reportNew := func(c *protocol.DemandContext, ev protocol.DirectEvidence) {
					raw, _ := json.Marshal(ev)
					if e := svc.ReportDemand(ctx, ws, "local-fixture", protocol.DemandReport{DemandID: c.DemandID, TaskID: c.TaskID, Revision: c.Revision, Epoch: c.Epoch, Phase: c.Phase, RunID: c.RunID, BaseSHA: strings.Repeat("b", 40), Outcome: "completed", Evidence: raw, ResultDigest: resourceBlobDigest(raw)}); e != nil {
						t.Fatal(e)
					}
				}
				reportNew(c, protocol.DirectEvidence{Tree: strings.Repeat("c", 40), MaterialBasis: b, MaterialQuestion: question, Question: question.Display})
				d := readNew()
				if d.Status != "awaiting_user" || d.State.Materials.HandedOff {
					t.Fatal("did not wait")
				}
				wait, e := svc.MaterialCompletionWait(ctx, ws, util.MustParseUUID(c.TaskID))
				if e != nil || wait == nil || wait.Reason != "materials-review" {
					t.Fatal(wait, e)
				}
				filter := db.ListIssueQuestionsParams{WorkspaceID: ws, IssueID: issueID}
				page, err := svc.QuestionPage(ctx, filter, actor)
				if err != nil || page.ActionableCount != 1 || len(page.Items) != 1 || !page.Items[0].CanAnswer {
					t.Fatal("missing card", page, err)
				}
				other, err := svc.QuestionPage(ctx, filter, dbid.NewV7())
				if err != nil || other.ActionableCount != 0 || other.Items[0].Snapshot != nil {
					t.Fatal("private card exposed", err)
				}
				r := DemandRequest{Choice: "confirm_materials", QuestionID: question.QuestionID, ReplyID: "material-confirm", ExpectedSourceRevision: 1, BasisDigest: b.BasisDigest, DemandID: c.DemandID, RunID: c.RunID, Revision: d.Revision, RequestID: "confirm"}
				if _, e := svc.ChangeDemand(ctx, issue, actor, "decision", r); e != nil {
					t.Fatal(e)
				}
				page, err = svc.QuestionPage(ctx, filter, actor)
				if err != nil || page.ActionableCount != 0 || page.Items[0].Reply == nil || page.Items[0].Execution == nil || page.Items[0].Execution.Status != "waiting" || readNew().TaskID.Valid {
					t.Fatal("must wait for previous task", err)
				}
				exec(`UPDATE agent_task_queue SET status='completed',completed_at=now() WHERE id=$1`, c.TaskID)
				if err = svc.advanceQuestion(ctx, ws, issueID, r.ReplyID); err != nil {
					t.Fatal(err)
				}
				once := readNew().TaskID
				if !once.Valid {
					t.Fatal("missing queued execution")
				}
				if _, e := svc.ChangeDemand(ctx, issue, actor, "decision", r); e != nil {
					t.Fatal(e)
				}
				if readNew().TaskID != once {
					t.Fatal("confirmation replay queued twice")
				}
				c = claimNew()
				if name == "material-v2" {
					old := c
					failure := protocol.DemandReport{DemandID: c.DemandID, TaskID: c.TaskID, Revision: c.Revision, Epoch: c.Epoch, Phase: c.Phase, RunID: c.RunID, BaseSHA: strings.Repeat("b", 40), Outcome: "failed", Reason: "member_failed", Evidence: json.RawMessage("{}"), ResultDigest: resourceBlobDigest([]byte("{}"))}
					if err = svc.ReportDemand(ctx, ws, "local-fixture", failure); err != nil {
						t.Fatal(err)
					}
					exec("UPDATE agent_task_queue SET status='failed',completed_at=now() WHERE id=$1", c.TaskID)
					input := protocol.QuestionRetry{Step: "execution", RequestID: "retry", Attempt: 1}
					qid := util.MustParseUUID(page.Items[0].ID)
					if err = svc.RetryExecution(ctx, issue, qid, actor, input); err != nil {
						t.Fatal(err)
					}
					if err = svc.RetryExecution(ctx, issue, qid, actor, input); err != ErrDemandConflict {
						t.Fatal("duplicate retry", err)
					}
					c = claimNew()
					if c.TaskID == old.TaskID {
						t.Fatal("reused failed task")
					}
					if err = svc.ReportDemand(ctx, ws, "local-fixture", failure); err != ErrDemandConflict || readNew().TaskID.String() != c.TaskID {
						t.Fatal("old receipt changed the new attempt", err)
					}
				}
				if c.Materials.Approval == nil || c.Materials.HandedOff {
					t.Fatal("approval not reverified")
				}
				reportNew(c, protocol.DirectEvidence{Tree: strings.Repeat("c", 40), MaterialBasis: b})
				d = readNew()
				if !d.State.Materials.HandedOff || !d.TaskID.Valid || d.State.Agent != objects[len(objects)-1].ID {
					t.Fatal("product not queued")
				}
				if name == "confirmation" {
					finish := func() {
						exec("UPDATE agent_task_queue SET status='completed',completed_at=now() WHERE id=$1", c.TaskID)
					}
					finish()
					c = claimNew()
					if c.ConfirmVersion != 1 || c.RoleKey != "product" {
						t.Fatal("confirmation capability missing")
					}
					ev := protocol.DirectEvidence{Tree: strings.Repeat("c", 40), Question: "Which scope?", Confirmation: &protocol.Confirmation{Version: 1, Kind: "ask"}}
					for range 2 {
						if managed, e := svc.ConfirmationManaged(ctx, ws, issueID, "status_denied"); e != nil || !managed {
							t.Fatalf("status guard: %v", e)
						}
						if e := svc.ReportDemand(ctx, ws, "local-fixture", protocol.DemandReport{DemandID: c.DemandID, TaskID: c.TaskID, Revision: c.Revision, Epoch: c.Epoch, Phase: c.Phase, RunID: c.RunID, Outcome: "completed", Evidence: json.RawMessage("[]"), ResultDigest: resourceBlobDigest([]byte("[]"))}); e != ErrDemandInvalid {
							t.Fatalf("invalid receipt: %v", e)
						}
					}
					var entries int
					if e := tx.QueryRow(ctx, `SELECT count(*) FROM confirmation_event WHERE workspace_id=$1 AND detail->>'result' IN ('status_denied','receipt_rejected')`, ws).Scan(&entries); e != nil || entries != 2 {
						t.Fatalf("missing or duplicate diagnostics: %d %v", entries, e)
					}
					// A task completion may precede its terminal receipt.
					finish()
					view, e := svc.GetDemand(ctx, ws, issueID, actor)
					if e != nil || !strings.Contains(string(view), `"receipt_pending":true`) || readNew().Revision != c.Revision {
						t.Fatalf("GET mutated the pending receipt: %v", e)
					}
					reportNew(c, ev)
					reportNew(c, ev)
					if err := svc.ReportDemand(ctx, ws, "local-fixture", protocol.DemandReport{DemandID: c.DemandID, TaskID: c.TaskID, Revision: c.Revision, Epoch: c.Epoch, Phase: c.Phase, RunID: c.RunID, Outcome: "failed", Evidence: json.RawMessage("{}"), ResultDigest: resourceBlobDigest([]byte("{}"))}); err != ErrDemandConflict {
						t.Fatalf("conflicting terminal receipt: %v", err)
					}
					d = readNew()
					if d.Status != "awaiting_user" || d.TaskID.Valid {
						t.Fatal("question did not park")
					}
					// Exercise the ordinary issue write in a savepoint, then continue the live flow.
					sp, err := tx.Begin(ctx)
					if err != nil {
						t.Fatal(err)
					}
					if _, err = sp.Exec(ctx, "UPDATE issue SET status='cancelled' WHERE id=$1", issueID); err != nil {
						t.Fatal(err)
					}
					if err = CancelIssueConfirmation(ctx, sp, issue, dbid.NewV7()); err != ErrDemandForbidden {
						t.Fatal("non-owner", err)
					}
					if err = CancelIssueConfirmation(ctx, sp, issue, actor); err != nil {
						t.Fatal(err)
					}
					if err = svc.sweepConfirmationFor(ctx, sp, ws); err != pgx.ErrNoRows {
						t.Fatal("cancelled reminder", err)
					}
					late := DemandRequest{RunID: c.RunID, QuestionID: c.TaskID, Choice: "answer", Note: "late", DemandID: c.DemandID, Revision: d.Revision, RequestID: "late"}
					if _, err = svc.ChangeDemand(ctx, issue, actor, "decision", late); err != ErrDemandConflict {
						t.Fatal("late answer", err)
					}
					if closed := readNew(); closed.Status != "released" || closed.TaskID.Valid || closed.State.Question != "" {
						t.Fatal("still active")
					}
					if err = sp.Rollback(ctx); err != nil {
						t.Fatal(err)
					}
					viewer := dbid.NewV7()
					eventID := util.UUIDToString(dbid.NewV7())
					for j := 0; j < 21; j++ {
						if j > 0 {
							eventID = util.UUIDToString(dbid.NewV7())
						}
						if _, err = svc.ConfirmationHistory(ctx, ws, issueID, viewer, false, 0, "no_device", eventID); err != nil {
							t.Fatal(err)
						}
					}
					for range 2 {
						if _, err = svc.ConfirmationHistory(ctx, ws, issueID, actor, false, 0, "device_mismatch", eventID); err != nil {
							t.Fatal(err)
						}
					}
					if err = tx.QueryRow(ctx, "SELECT count(*) FROM confirmation_event WHERE demand_id=$1 AND detail->>'event'='access'", d.ID).Scan(&entries); err != nil || entries != 21 {
						t.Fatal(entries, err)
					}
					var broadcasts int
					svc.Bus.Subscribe(protocol.EventCommentCreated, func(events.Event) {
						broadcasts++
						if broadcasts == 1 {
							panic("offline")
						}
					})
					if err = svc.sweepConfirmationFor(ctx, tx, ws); err != nil {
						t.Fatal(err)
					}
					exec("UPDATE confirmation_notice SET due_at=now() WHERE demand_id=$1 AND due_at IS NOT NULL", d.ID)
					if e := svc.sweepConfirmationFor(ctx, tx, ws); e != nil {
						t.Fatal(e)
					}
					if err := svc.sweepConfirmationFor(ctx, tx, ws); err != pgx.ErrNoRows {
						t.Fatalf("duplicate reminder: %v", err)
					}
					if err = tx.QueryRow(ctx, "SELECT count(*) FROM comment WHERE issue_id=$1 AND source_task_id::text=$2", issueID, c.TaskID).Scan(&entries); err != nil {
						t.Fatal(err)
					}
					if entries != 1 || broadcasts != 2 {
						t.Fatal("broadcast recovery", entries, broadcasts)
					}
					var sent bool
					if e := tx.QueryRow(ctx, "SELECT comment_id IS NOT NULL FROM confirmation_notice WHERE workspace_id=$1 AND demand_id=$2", ws, d.ID).Scan(&sent); e != nil || !sent {
						t.Fatal("notice not sent", e)
					}
					exec("DELETE FROM issue_question WHERE workspace_id=$1 AND issue_id=$2 AND source='direct' AND question_id=$3", ws, issueID, c.TaskID)
					page, err := svc.QuestionPage(ctx, db.ListIssueQuestionsParams{WorkspaceID: ws, IssueID: issueID, Question: c.TaskID}, actor)
					if err != nil || len(page.Items) != 1 || !page.Items[0].CanAnswer || page.Items[0].CommentID == "" {
						t.Fatal("legacy notice recovery", err)
					}
					if _, e := svc.ConfirmationHistory(ctx, ws, issueID, dbid.NewV7(), false, 0, "", ""); e != ErrDemandForbidden {
						t.Fatal("unauthorized history")
					}
					history, e := svc.ConfirmationHistory(ctx, ws, issueID, dbid.NewV7(), true, 0, "", "")
					if e != nil || len(history) == 0 || strings.Contains(string(history[0].Detail), ev.Question) {
						t.Fatal("history access", e)
					}

					feedback := DemandRequest{RunID: c.RunID, QuestionID: c.TaskID, Choice: "feedback", Note: "context", DemandID: c.DemandID, Revision: d.Revision, RequestID: "feedback"}
					if _, err = svc.ChangeDemand(ctx, issue, actor, "decision", feedback); err != nil {
						t.Fatal(err)
					}
					d = readNew()
					if d.TaskID.Valid || d.Status != "awaiting_user" {
						t.Fatal("feedback advanced")
					}
					answer := DemandRequest{RunID: c.RunID, QuestionID: c.TaskID, Choice: "answer", Note: "first", DemandID: c.DemandID, Revision: d.Revision, RequestID: "first"}
					if _, err = svc.ChangeDemand(ctx, issue, actor, "decision", answer); err != nil {
						t.Fatal(err)
					}
					c = claimNew()
					if c.Answer != "first" || c.Opinion != "context" {
						t.Fatal("lost answer")
					}
					reportNew(c, protocol.DirectEvidence{Tree: ev.Tree, Confirmation: &protocol.Confirmation{Version: 1, Kind: "complete", Next: "planning"}})
					finish()
					c = claimNew()
					if c.RoleKey != "planning" {
						t.Fatal("no planning handoff")
					}
					planner := readNew().State.Agent
					reportNew(c, ev)
					finish()
					d = readNew()
					answer = DemandRequest{RunID: c.RunID, QuestionID: c.TaskID, Choice: "answer", Note: "include refunds", DemandID: c.DemandID, Revision: d.Revision, RequestID: "scope"}
					if _, err = svc.ChangeDemand(ctx, issue, actor, "decision", answer); err != nil {
						t.Fatal(err)
					}
					c = claimNew()
					reportNew(c, protocol.DirectEvidence{Tree: ev.Tree, Confirmation: &protocol.Confirmation{Version: 1, Kind: "complete", Next: "product"}})
					finish()
					c = claimNew()
					if c.RoleKey != "product" || c.Answer != "include refunds" {
						t.Fatal("scope decision not passed to product")
					}
					reportNew(c, protocol.DirectEvidence{Tree: ev.Tree, Confirmation: &protocol.Confirmation{Version: 1, Kind: "complete", Next: "planning"}})
					finish()
					c = claimNew()
					if c.RoleKey != "planning" || readNew().State.Agent != planner || c.Answer != "" {
						t.Fatal("planner was not restored")
					}
					a := sampleAnalysis()
					ev.Confirmation.Analysis = a
					reportNew(c, ev)
					finish()
					d = readNew()
					answer = DemandRequest{RunID: c.RunID, QuestionID: c.TaskID, Choice: "resolve_analysis", Bulk: "ignore", ArtifactDigest: a.ArtifactDigest, FindingsDigest: a.FindingsDigest, DemandID: c.DemandID, Revision: d.Revision, RequestID: "second"}
					if _, err = svc.ChangeDemand(ctx, issue, actor, "decision", answer); err != nil {
						t.Fatal(err)
					}
					c = claimNew()
					if len(c.Decisions) != 2 {
						t.Fatal("missing decisions")
					}
					reportNew(c, protocol.DirectEvidence{Tree: ev.Tree, Confirmation: &protocol.Confirmation{Version: 1, Kind: "complete", Next: "developer", Analysis: a}})
					if readNew().State.Agent != objects[3].ID {
						t.Fatal("no developer handoff")
					}
				}
				return
			}
			// The remainder is the historical v1 recovery regression, not a new-mode run.
			exec(`UPDATE demand_workspace SET state=state-'materials',run_id=NULL WHERE workspace_id=$1 AND issue_id=$2`, ws, issueID)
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
				c, e := svc.ClaimDemand(ctx, ws, task, "local-fixture", protocol.InteractionCapability, protocol.ConfirmationCapability)
				if e != nil || c == nil || !c.Direct || c.Branch != branch {
					t.Fatalf("claim %+v %v", c, e)
				}
				return c
			}
			head := strings.Repeat("a", 40)
			tree := strings.Repeat("b", 40)
			run := util.UUIDToString(dbid.NewV7())
			report := func(c *protocol.DemandContext, ev protocol.DirectEvidence) {
				if c.Interaction || c.UI != nil {
					ev.ConfigDigest = strings.Repeat("c", 64)
				}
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
				_, e := svc.ChangeDemand(ctx, issue, actor, "resume", DemandRequest{AuthorizationID: d.State.AuthorizationID, RunID: d.RunID.String(), Revision: d.Revision, RequestID: "retry", DemandID: util.UUIDToString(d.ID), Choice: choice})
				if e != nil {
					t.Fatal(e)
				}
				return claim()
			}
			// A runtime downgrade cannot turn new material input into legacy execution.
			before := read()
			newInput, _ := json.Marshal(protocol.MaterialState{Version: protocol.MaterialsInputVersion})
			exec("UPDATE demand_workspace SET state=jsonb_set(state,'{materials}',$2::jsonb) WHERE id=$1", before.ID, newInput)
			pending, err := q.GetAgentTask(ctx, before.TaskID)
			if err != nil {
				t.Fatal(err)
			}
			exec(`INSERT INTO resource_execution(workspace_id,task_id,cycle_id) VALUES($1,$2,$3) ON CONFLICT DO NOTHING`, ws, pending.ID, cycle)
			if _, err := svc.ClaimDemand(ctx, ws, pending, "local-fixture"); err == nil || !strings.Contains(err.Error(), protocol.MaterialsCapability) {
				t.Fatal("capability-blind runtime accepted new input", err)
			}
			if after := read(); after.Epoch != before.Epoch || after.Status != before.Status {
				t.Fatal("rejected claim mutated the run")
			}
			versioned, err := svc.ClaimDemand(ctx, ws, pending, "local-fixture", protocol.MaterialsCapability)
			if err != nil || versioned == nil || versioned.Version != 2 || versioned.Materials == nil {
				t.Fatal(versioned, err)
			}
			exec("UPDATE demand_workspace SET state=state-'materials' WHERE id=$1", before.ID)
			materials := claim()
			if materials.Version != 1 || materials.Materials != nil {
				t.Fatal("legacy run upgraded implicitly")
			}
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
			if materials.TechDocURL != "https://example.feishu.cn/docx/a" || materials.SourceRevision != 1 {
				t.Fatal("missing technical document")
			}
			if squadMode {
				original := task.AgentID
				for step := 1; step <= 2; step++ {
					qid := materials.TaskID
					question := protocol.DirectEvidence{Tree: tree, Question: "Provide material?"}
					malformed, _ := json.Marshal(question)
					if err := svc.ReportDemand(ctx, ws, "local-fixture", protocol.DemandReport{DemandID: materials.DemandID, TaskID: qid, Epoch: materials.Epoch, Phase: materials.Phase, RunID: run, BaseSHA: head, Outcome: "completed", Evidence: malformed, ResultDigest: resourceBlobDigest(malformed)}); err != ErrDemandInvalid {
						t.Fatal("missing attempt accepted", err)
					}
					question.FeishuAccount = step == 1
					question.MaterialAttempt = strings.Repeat("d", 64)
					report(materials, question)
					d := read()
					if d.State.QuestionID != qid || d.Status != "awaiting_user" || d.TaskID.Valid || d.State.Agent != original {
						t.Fatal("lost waiting owner")
					}
					var count int
					if err := tx.QueryRow(ctx, `SELECT count(*) FROM comment WHERE workspace_id=$1 AND issue_id=$2 AND source_task_id=$3 AND content LIKE '%mention://member/%' AND content LIKE '%demand-question%'`, ws, issueID, d.State.LastDirectTask).Scan(&count); err != nil || count != 1 {
						t.Fatal("missing or duplicate notice", err, count)
					}
					i, err := q.GetIssue(ctx, issueID)
					if err != nil || i.Status != "awaiting_confirmation" || !svc.WaitingForDemandAnswer(ctx, i) {
						t.Fatal(i.Status, err)
					}
					r := DemandRequest{Choice: "answer", QuestionID: "stale", Note: "No UI", Revision: d.Revision, RunID: run, RequestID: "answer", ReplyID: qid, DemandID: materials.DemandID}
					if _, err := svc.ChangeDemand(ctx, issue, actor, "decision", r); err == nil {
						t.Fatal("stale question accepted")
					}
					r.QuestionID = qid
					if step == 1 {
						if _, err := svc.ChangeDemand(ctx, issue, actor, "decision", r); err != ErrDemandInvalid {
							t.Fatal("accepted free text as account", err)
						}
						r.Note = "alice.test"
					}
					if _, err := svc.ChangeDemand(ctx, issue, actor, "decision", r); err != nil {
						t.Fatal(err)
					}
					next := read().TaskID
					if _, err := svc.ChangeDemand(ctx, issue, actor, "decision", r); err != nil || read().TaskID != next {
						t.Fatal("reply not idempotent", err)
					}
					materials = claim()
					if materials.FeishuOwner != util.UUIDToString(actor) || materials.FeishuAccountReply != (step == 1) || materials.Answer != r.Note || materials.QuestionID != qid || task.AgentID != original || materials.RunID != run || materials.RoleKey != "materials" {
						t.Fatal(materials)
					}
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
			if squadMode || name == "single-batch-change" {
				diff = "patch"
				commit = strings.Repeat("c", 40)
			}
			{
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
				if !squadMode {
					failure(writer, "member_failed")
					exec("SAVEPOINT legacy_reason")
					exec("UPDATE demand_workspace SET blocked_reason='execution_failed' WHERE id=$1", read().ID)
					exec("UPDATE agent_task_queue SET error='platform_configuration_changed' WHERE id=$1", read().State.LastDirectTask)
					if view, err := svc.GetDemand(ctx, ws, issueID, actor); err != nil || !strings.Contains(string(view), `"blocked_reason":"platform_configuration_changed"`) {
						t.Fatal("legacy diagnostic missing", err)
					}
					exec("ROLLBACK TO SAVEPOINT legacy_reason")
					writer = resume("")
					if !writer.RecoverWrites || writer.PreviousTree != tree || writer.Approval != nil {
						t.Fatal(writer)
					}
				}
				report(writer, protocol.DirectEvidence{Tree: tree, Diff: diff})
				d := read()
				old := DemandRequest{Revision: d.Revision, RequestID: "legacy", ReplyID: "legacy", DemandID: util.UUIDToString(d.ID), RunID: run, Choice: "approve", Head: head, CandidateTree: tree}
				if _, err = svc.ChangeDemand(ctx, issue, actor, "decision", old); err == nil {
					t.Fatal("unreviewed approval")
				}
				handoff := func(target int, leader bool) *protocol.DemandContext {
					t.Helper()
					if !squadMode {
						issue.AssigneeID = objects[target].ID
						exec("UPDATE issue SET assignee_id=$2,revision=revision+1 WHERE id=$1", issueID, issue.AssigneeID)
						issue, err = q.GetIssue(ctx, issueID)
						if err != nil {
							t.Fatal(err)
						}
						task, err = svc.EnqueueTaskForWorkflowHandoff(ctx, issue, "", actor)
					} else {
						exec("UPDATE issue SET assignee_id=$2,assignee_type='squad',revision=revision+1 WHERE id=$1", issueID, squad)
						issue, err = q.GetIssue(ctx, issueID)
						if err != nil {
							t.Fatal(err)
						}
						source := read().State.LastDirectTask
						if leader {
							var signal pgtype.UUID
							if read().Status == "blocked" {
								signal = dbid.NewV7()
								exec("INSERT INTO comment(id,workspace_id,issue_id,author_type,author_id,content,type,source_task_id) VALUES($1,$2,$3,'system',$4,'failure',$5,$6)", signal, ws, issueID, actor, delegatedFailureRecoveryCommentType, source)
							}
							lead, e := svc.enqueueMentionTask(ctx, issue, objects[2].ID, signal, true, squad, true, "", actor, pgtype.UUID{}, OriginDerived)
							if e != nil {
								t.Fatal(e)
							}
							source = lead.ID
							exec("UPDATE agent_task_queue SET status='completed',completed_at=now() WHERE id=$1", source)
						}
						comment := dbid.NewV7()
						exec("INSERT INTO comment(id,workspace_id,issue_id,author_type,author_id,content,source_task_id) SELECT $1,$2,$3,'agent',agent_id,'handoff',id FROM agent_task_queue WHERE id=$4", comment, ws, issueID, source)
						task, err = svc.enqueueMentionTask(ctx, issue, objects[target].ID, comment, false, squad, true, "", actor, pgtype.UUID{}, OriginDerived)
					}
					if err != nil {
						t.Fatal(err)
					}
					if leader && read().Status == "blocked" {
						wrong := task
						wrong.AgentID = objects[3].ID
						if _, e := svc.ClaimDemand(ctx, ws, wrong, "local-fixture"); e != ErrDemandConflict {
							t.Fatal("unexpected recovery agent", e)
						}
					}
					return claim()
				}
				criteria := map[string]bool{}
				for _, id := range []string{"a", "b", "c", "d"} {
					for _, n := range []string{"1", "2", "3"} {
						criteria[id+n] = true
					}
				}
				review := handoff(4, false)
				if squadMode {
					for n := 1; n <= 10; n++ {
						report(review, protocol.DirectEvidence{Tree: tree, Diff: diff, Review: &protocol.ReviewReceipt{TaskID: review.TaskID, Tree: tree, Head: head, Verdict: "BLOCKED", Digest: strings.Repeat("a", 64), SpecDigest: strings.Repeat("b", 64)}})
						if read().State.Manual != nil || read().State.Blocks != n {
							t.Fatal(n)
						}
						target := 3
						if n >= 2 {
							target = 6
						}
						fix := handoff(target, n == 2)
						if n == 3 {
							failure(fix, "member_failed")
							fix = handoff(target, true)
							if fix.BlockedCount != n || fix.RunID != run || fix.PreviousTree != tree {
								t.Fatal("lost recovery context", fix)
							}
						}
						if fix.RoleKey != objects[target].Key {
							t.Fatal(n, fix.RoleKey)
						}
						report(fix, protocol.DirectEvidence{Tree: tree, Diff: diff})
						review = handoff(4, false)
					}
				}
				report(review, protocol.DirectEvidence{Tree: tree, Diff: diff, Review: &protocol.ReviewReceipt{TaskID: review.TaskID, Tree: tree, Head: head, Verdict: "PASS", DesignDigest: strings.Repeat("d", 64), Criteria: criteria, BaselineDigest: strings.Repeat("c", 64), Digest: strings.Repeat("a", 64), SpecDigest: strings.Repeat("b", 64)}})
				act := func(choice, note string) DemandRequest {
					t.Helper()
					d := read()
					m := d.State.Manual
					r := DemandRequest{Interaction: d.State.Interaction, RequestID: choice, ReplyID: util.UUIDToString(dbid.NewV7()), Revision: d.Revision, DemandID: util.UUIDToString(d.ID), RunID: run, Choice: choice, Note: note, Head: head, CandidateTree: tree, ReportDigest: m.ReportDigest, Digest: m.Digest, Round: m.Round}
					if choice == "retest" {
						r.Selected = []string{"d"}
					}
					if len(m.Pending) > 0 {
						r.PathID = m.Pending[0]
					}
					if _, e := svc.ChangeDemand(ctx, issue, dbid.NewV7(), "decision", r); e == nil {
						t.Fatal("nonmember")
					}
					if _, e := svc.ChangeDemand(ctx, issue, actor, "decision", r); e != nil {
						t.Fatal(choice, e)
					}
					if _, e := svc.ChangeDemand(ctx, issue, actor, "decision", r); e != nil {
						t.Fatal("replay", choice, e)
					}
					return r
				}
				if strings.HasPrefix(name, "single-ui") {
					d := read()
					d.State.Interaction = true
					d.State.ExecutionMode = "in_place"
					d.State.Release = strings.Repeat("a", 64)
					exec("UPDATE demand_workspace SET state=$2 WHERE id=$1", d.ID, d.State)
					if name == "single-ui-assigned" {
						issue.AssigneeID = objects[len(objects)-1].ID
						exec("UPDATE issue SET assignee_type='agent',assignee_id=$2,revision=revision+1 WHERE id=$1", issueID, issue.AssigneeID)
						issue, err = q.GetIssue(ctx, issueID)
						if err != nil {
							t.Fatal(err)
						}
						task, err = svc.EnqueueTaskForIssueByActor(ctx, issue, actor)
						if err != nil {
							t.Fatal(err)
						}
					} else {
						act("start_ui_test", "")
					}
					c := claim()
					if c.UI == nil || c.UI.Source != c.TaskID || c.UI.Independent != (name == "single-ui-assigned") {
						t.Fatal("unbound UI session")
					}
					source := c.TaskID
					for _, step := range []string{"login-confirmation", "selection", "report"} {
						p := &protocol.UIPrompt{ID: strings.Repeat("a", 32), Step: step, Scope: strings.Repeat("a", 64), Device: "fixture", Lines: []string{"preview"}}
						var cases []string
						switch step {
						case "login-confirmation":
							p.Actions = []string{"login"}
						case "selection":
							p.Actions = []string{"select"}
							p.Cases = map[string]string{"1": "example"}
							cases = []string{"1"}
						case "report":
							p.Actions = []string{"ack"}
							p.Report = strings.Repeat("b", 64)
						}
						report(c, protocol.DirectEvidence{Tree: tree, Diff: diff, UI: p})
						d = read()
						page, e := svc.QuestionPage(ctx, db.ListIssueQuestionsParams{WorkspaceID: ws, IssueID: issueID}, actor)
						if e != nil || len(page.Items) == 0 || !page.Items[0].CanAnswer || page.Items[0].Kind != "ui" {
							t.Fatal(step, "missing card", e)
						}
						a := &protocol.UIAction{Session: c.UI.ID, Round: 1, Step: step, Revision: d.Revision, ReplyID: step, Action: p.Actions[0], Cases: cases, Report: p.Report}
						r := DemandRequest{Interaction: true, UI: a, QuestionID: page.Items[0].ID, RequestID: step, ReplyID: step, Revision: d.Revision, DemandID: d.ID.String(), RunID: run, Choice: "ui:" + a.Action, Selected: cases, ReportDigest: p.Report, Digest: a.Session, Round: 1, Phase: step}
						for range 2 {
							if _, e = svc.ChangeDemand(ctx, issue, actor, "decision", r); e != nil {
								t.Fatal(step, e)
							}
						}
						c = claim()
						if c.UI == nil || c.UI.Source != source || c.UI.Action == nil || c.UI.Action.Step != step {
							t.Fatal(step, "scope changed")
						}
					}
					report(c, protocol.DirectEvidence{Tree: tree, Diff: diff})
					if after := read(); after.State.Approval != nil || after.State.UI != nil || after.Status != "awaiting_user" {
						t.Fatal("UI report must not authorize delivery")
					}
					return
				}
				if squadMode {
					act("defer_self_test", "")
					if read().TaskID.Valid || read().Status != "deferred" {
						t.Fatal("unexpected work")
					}
				}
				act("start_manual", "")
				if squadMode && read().State.Squad != squad {
					t.Fatal("lost squad after resuming")
				}
				manual := claim()
				if manual.RoleKey != "manual-test" {
					t.Fatal(manual)
				}
				if squadMode {
					if manual.ReviewedSpec == "" || manual.ReviewedBaseline == "" || manual.ReviewedDesign != strings.Repeat("d", 64) {
						t.Fatal("missing reviewed inputs")
					}
					failure(manual, "candidate_changed")
					if read().State.Review != nil || read().Phase != "developer" {
						t.Fatal("stale review")
					}
					writer = resume("")
					if writer.RoleKey != "developer" || task.UsageSquadID != squad {
						t.Fatal("lost squad")
					}
					report(writer, protocol.DirectEvidence{Tree: tree, Diff: diff})
					review = handoff(4, false)
					report(review, protocol.DirectEvidence{Tree: tree, Diff: diff, Review: &protocol.ReviewReceipt{TaskID: review.TaskID, Tree: tree, Head: head, Verdict: "PASS", DesignDigest: strings.Repeat("d", 64), Criteria: criteria, BaselineDigest: strings.Repeat("c", 64), Digest: strings.Repeat("a", 64), SpecDigest: strings.Repeat("b", 64)}})
					manual = claim()
				}
				plan := &protocol.ManualPlan{TaskID: manual.TaskID, RunID: run, Tree: tree, SpecDigest: strings.Repeat("b", 64)}
				for _, id := range []string{"a", "b", "c", "d"} {
					path := protocol.ManualPath{ID: id, Name: id, Steps: []string{id}}
					for _, n := range []string{"1", "2", "3"} {
						path.Assertions = append(path.Assertions, protocol.ManualAssertion{ID: id + n, Expected: n, Sources: []string{id + n}})
					}
					plan.Paths = append(plan.Paths, path)
				}
				report(manual, protocol.DirectEvidence{Tree: tree, Diff: diff, Plan: plan})
				act("environment", "connected")
				var r DemandRequest
				if strings.HasPrefix(name, "single-batch") {
					d := read()
					d.State.Interaction = true
					d.State.ExecutionMode = "in_place"
					d.State.Release = strings.Repeat("a", 64)
					exec("UPDATE demand_workspace SET state=$2 WHERE id=$1", d.ID, d.State)
					m := d.State.Manual
					r = DemandRequest{RequestID: "draft", ReplyID: "draft", Revision: d.Revision, DemandID: util.UUIDToString(d.ID), RunID: run, Choice: "save_manual_draft", Head: head, CandidateTree: tree, Digest: m.Digest, Round: m.Round}
					for _, id := range m.Pending {
						r.Paths = append(r.Paths, manualChoice{PathID: id, Choice: "pass"})
					}
					if _, e := svc.ChangeDemand(ctx, issue, actor, "decision", r); e == nil {
						t.Fatal("old client")
					}
					r.Interaction = true
					forged := r
					forged.Paths = []manualChoice{{PathID: m.Pending[0], Choice: "fail", Exceptions: []manualException{{ID: m.Paths[0].Assertions[0].ID, Result: "failed", Actual: "broken", Attachments: []string{dbid.NewV7().String()}}}}}
					if _, e := svc.ChangeDemand(ctx, issue, actor, "decision", forged); e != ErrDemandForbidden {
						t.Fatal("foreign attachment", e)
					}
					if _, e := svc.ChangeDemand(ctx, issue, actor, "decision", r); e != nil {
						t.Fatal(e)
					}
					if got := read(); got.TaskID.Valid || got.State.Approval != nil || got.State.Manual.ReportDigest != "" {
						t.Fatal("draft authorized delivery")
					}
					r.RequestID = "submit"
					r.ReplyID = "submit"
					r.Choice = "submit_manual_batch"
					r.FinalAction = "confirm_local"
					if _, e := svc.ChangeDemand(ctx, issue, actor, "decision", r); e == nil {
						t.Fatal("stale draft")
					}
					r.DraftRevision = 1
					if _, e := svc.ChangeDemand(ctx, issue, actor, "decision", r); e == nil {
						t.Fatal("batch cannot authorize delivery")
					}
					r.FinalAction = "report_only"
					if _, e := svc.ChangeDemand(ctx, issue, actor, "decision", r); e != nil {
						t.Fatal(e)
					}
					sealed := read()
					if sealed.TaskID.Valid || sealed.State.Approval != nil || sealed.State.Manual.ReportDigest == "" {
						t.Fatal("report must not deliver")
					}
					act("record_only", "")
					if !read().State.Manual.Recorded || read().TaskID.Valid {
						t.Fatal("record only")
					}
					act("resume_report", "")
					if read().State.Manual.ReportDigest != sealed.State.Manual.ReportDigest {
						t.Fatal("changed report")
					}
					r = act("accept_commit", "")
					first := read().TaskID
					if _, e := svc.ChangeDemand(ctx, issue, actor, "decision", r); e != nil || !first.Valid || read().TaskID != first {
						t.Fatal("duplicate delivery", e)
					}
				} else if squadMode {
					act("exceptions", "1 missing label")
					act("pass_all", "")
					act("pass_all", "")
					act("skip_path", "")
					if got := read().State.Manual.Summary.Totals; got != [4]int{8, 1, 3, 0} {
						t.Fatal(got)
					}
					act("repair", "")
					fix := claim()
					if fix.RoleKey != "developer" || !strings.Contains(fix.Feedback, "missing label") || task.UsageSquadID != squad {
						t.Fatal(fix, task.UsageSquadID)
					}
					tree = strings.Repeat("e", 40)
					report(fix, protocol.DirectEvidence{Tree: tree, Diff: diff})
					review = handoff(4, false)
					report(review, protocol.DirectEvidence{Tree: tree, Diff: diff, Review: &protocol.ReviewReceipt{TaskID: review.TaskID, Tree: tree, Head: head, Verdict: "PASS", DesignDigest: strings.Repeat("d", 64), Criteria: criteria, BaselineDigest: strings.Repeat("c", 64), Digest: strings.Repeat("a", 64), SpecDigest: plan.SpecDigest, Impact: []string{"c"}, Basis: "shared component"}})
					manual = claim()
					plan.TaskID = manual.TaskID
					plan.Tree = tree
					report(manual, protocol.DirectEvidence{Tree: tree, Diff: diff, Plan: plan})
					if strings.Join(read().State.Manual.Pending, ",") != "a,c" {
						t.Fatal("unexpected repair scope")
					}
					act("environment", "connected")
					act("pass_all", "")
					act("pass_all", "")
					if got := read().State.Manual.Summary.Totals; got != [4]int{9, 0, 3, 0} {
						t.Fatal(got)
					}
					act("retest", "")
					act("pass_all", "")
				} else {
					for range plan.Paths {
						act("pass_all", "")
					}
				}
				if r.Choice == "" {
					r = act("accept_commit", "")
				}
				c := claim()
				if c.Approval == nil || c.Approval.DesignDigest != strings.Repeat("d", 64) || c.Command != protocol.DemandDeliver {
					t.Fatal("missing approval")
				}
				if squadMode {
					failure(c, "commit_failed")
					act("retry_commit", "")
					c = claim()
				}
				delivery := protocol.DirectEvidence{Commit: commit, ConfigDigest: strings.Repeat("c", 64), ConstitutionSource: "absent"}
				if read().State.Interaction {
					delivery.Delivery = &protocol.DeliveryReceipt{Commit: commit, Parent: head, Tree: tree, Report: c.Approval.ReportDigest}
				}
				report(c, delivery)
				finished, err := q.GetIssue(ctx, issueID)
				if err != nil || finished.Status != "done" {
					t.Fatal("not completed", err)
				}
				if _, err = svc.ChangeDemand(ctx, issue, actor, "decision", r); err != nil || read().State.AcceptanceResult != "passed" || read().State.Commit != commit {
					t.Fatal("replay", err)
				}
			}
		})
	}
}
