package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/pkg/protocol"
)

func TestMaterialDirectConfirmationRoundTrip(t *testing.T) {
	for _, kind := range []string{"unknown", "none", "prd", "text", "tech-doc", "ui", "complete", "drift", "occupied", "failure"} {
		t.Run(kind, func(t *testing.T) { materialDirectRoundTrip(t, kind) })
	}
}

func materialDirectRoundTrip(t *testing.T, kind string) {
	root := directRepo(t)
	var reports []protocol.DemandReport
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/demand") {
			var report protocol.DemandReport
			if err := json.NewDecoder(r.Body).Decode(&report); err != nil {
				t.Error(err)
			}
			reports = append(reports, report)
		}
		_, _ = io.WriteString(w, "{}")
	}))
	defer server.Close()
	d := &Daemon{cfg: Config{LocalControl: true, LocalWorkspace: "ws", DaemonID: "fixture", LocalStateDir: t.TempDir()}, client: NewClient(server.URL)}
	d.client.SetToken("fixture")
	c := &protocol.DemandContext{Version: 2, Direct: true, Command: protocol.DemandExecute, TaskID: "first", IssueID: fixtureIssue, WorkspaceID: "ws", ProjectID: "project", DaemonID: "fixture", ResourceID: "resource", RunID: fixtureRun, PMO: "FD-7", Branch: "FD-7", Phase: "materials", RoleKey: "materials", Epoch: 1, Revision: 1, FeishuOwner: fixtureIssue,
		Materials: &protocol.MaterialState{Version: 2, Input: protocol.MaterialInput{TaskID: fixtureIssue, RunID: fixtureRun, PMO: "FD-7", SquadKind: "frontend", Sources: []protocol.MaterialSource{}, SourceRevision: 1}, Recovery: &protocol.MaterialRecovery{SafetyCheck: "clear"}}}
	if kind == "unknown" || kind == "none" {
		c.Interaction = true
		c.WorkspaceKey = c.RunID
		c.ExecutionMode = "in_place"
		c.Materials.Input.Interaction = true
	}
	if kind == "text" {
		c.Materials.Input.RequirementText = "Add a date filter"
	}
	if kind == "occupied" {
		c.Materials.Recovery.SafetyCheck = "occupied"
	}
	ref, _ := json.Marshal(localDirectoryRef{LocalPath: root, DaemonID: "fixture", ExecutionMode: "in_place"})
	task := Task{ID: c.TaskID, IssueID: c.IssueID, WorkspaceID: c.WorkspaceID, ProjectID: c.ProjectID, RuntimeID: "rt", DispatchedAt: "fixture", Demand: c, Agent: &AgentData{Name: "fixture"}, ProjectResources: []ProjectResourceData{{ID: "resource", ResourceType: "local_directory", ResourceRef: ref}}}
	ran := 0
	d.runner = taskRunnerFunc(func(ctx context.Context, task Task, _ string, _ int, _ *slog.Logger) (TaskResult, error) {
		ran++
		if kind == "failure" {
			return TaskResult{Status: "failed"}, errors.New("fixture_executor_crashed")
		}
		if task.directEnv["QSPEC_MATERIAL_INPUT"] == "" {
			t.Fatal("missing versioned input")
		}
		if c.RoleKey == "product" {
			var a protocol.MaterialApproval
			var b protocol.RequirementBasis
			if json.Unmarshal([]byte(task.directEnv["QSPEC_MATERIAL_APPROVAL"]), &a) != nil || a.UIDisposition != kind ||
				demandRead(task.directEnv["QSPEC_REQUIREMENT_BASIS"], &b) != nil || b.BasisDigest != a.BasisDigest || len(b.Missing) != 1 || b.Missing[0].AcquisitionState != "lookup-error" {
				t.Fatal("incorrect product handoff", a, b)
			}
			return TaskResult{Status: "completed"}, nil
		}
		file := "specs/FD-7/materials/current/prd.md"
		fakeDirectMember(t, root, file, "fixture requirement")
		b := protocol.RequirementBasis{Version: 2, TaskID: fixtureIssue, RunID: fixtureRun, PMO: "FD-7", SourceRevision: 1, Materials: []protocol.MaterialItem{{SourceID: "prd", Type: "prd", Source: "https://example.feishu.cn/docx/fixture", Status: "ready", Path: file, SHA256: demandDigest([]byte("fixture requirement"))}}, Missing: []protocol.MaterialItem{{SourceID: "ui", Type: "ui", Source: "FD-7", Status: "missing", Reason: "No UI"}}, HasBasis: true}
		if kind == "text" {
			b.Materials = []protocol.MaterialItem{}
			b.RequirementText = c.Materials.Input.RequirementText
		}
		if kind == "tech-doc" {
			b.Materials[0].Type = "tech-doc"
		}
		if kind == "ui" || kind == "complete" {
			item := b.Materials[0]
			if kind == "ui" {
				b.Materials = []protocol.MaterialItem{}
			}
			for _, role := range []string{"promptRef", "nodesRef", "designRef", "frameRef"} {
				item.Type, item.SourceID = "ui", "ui:module:"+role
				b.Materials = append(b.Materials, item)
			}
			b.Missing = []protocol.MaterialItem{}
		}
		if c.Interaction {
			b.Materials[0].AcquisitionState = "ready"
			b.Materials[0].SourceID = b.Materials[0].Source
			b.Missing[0].AcquisitionState = "lookup-error"
		}
		b.BasisDigest, _ = materialBasisDigest(b)
		b.Revision = b.BasisDigest
		for _, name := range []string{"current", b.Revision} {
			fakeDirectMember(t, root, filepath.Join("specs/FD-7/runs", fixtureRun, "requirement-basis", name+".json"), string(mustMaterialJSON(t, b)))
		}
		return TaskResult{Status: "completed"}, nil
	})
	result, err := d.runDirect(t.Context(), task, "fixture", 0, slog.Default())
	if kind == "failure" {
		if err == nil || result.Status != "failed" {
			t.Fatal("real failure was hidden", result, err)
		}
		return
	}
	if kind == "occupied" {
		if err != nil || result.Status != "completed" || ran != 0 {
			t.Fatal("preparation wait launched an agent", result, err, ran)
		}
		var wait protocol.DirectEvidence
		if err := json.Unmarshal(reports[len(reports)-1].Evidence, &wait); err != nil || wait.MaterialQuestion == nil || wait.MaterialQuestion.Kind != "materials-conflict" {
			t.Fatal(wait, err)
		}
		return
	}
	if err != nil || result.Status != "completed" || ran != 1 {
		t.Fatal(result, err, ran)
	}
	var evidence protocol.DirectEvidence
	if err := json.Unmarshal(reports[len(reports)-1].Evidence, &evidence); err != nil {
		t.Fatal(err)
	}
	if evidence.MaterialQuestion == nil || evidence.MaterialQuestion.Kind != "materials-review" || !evidence.MaterialBasis.HasBasis {
		t.Fatal(evidence)
	}
	c.Materials.Basis = evidence.MaterialBasis
	c.Materials.Approval = &protocol.MaterialApproval{DecisionID: "decision", QuestionID: c.TaskID, ActorID: "actor", ConfirmedAt: "2026-01-01T00:00:00Z", TaskID: c.IssueID, RunID: c.RunID, SourceRevision: 1, BasisDigest: evidence.MaterialBasis.BasisDigest, Decision: "confirmed"}
	if c.Interaction {
		c.Materials.Approval.UIDisposition = kind
	}
	c.TaskID = "confirmed"
	task.ID = c.TaskID
	c.PreviousTree = evidence.Tree
	if kind == "drift" {
		fakeDirectMember(t, root, "specs/FD-7/materials/current/prd.md", "changed after review")
	}
	result, err = d.runDirect(t.Context(), task, "fixture", 0, slog.Default())
	if kind == "drift" {
		if err != nil || result.Status != "completed" || ran != 2 {
			t.Fatal("changed material did not return to collection", result, err, ran)
		}
		var next protocol.DirectEvidence
		if err := json.Unmarshal(reports[len(reports)-1].Evidence, &next); err != nil || next.MaterialQuestion == nil || c.Materials.Approval != nil {
			t.Fatal("changed material reused approval", next, err)
		}
		return
	}
	if err != nil || result.Status != "completed" || ran != 1 {
		t.Fatal("confirmation reran the agent", result, err, ran)
	}
	evidence = protocol.DirectEvidence{}
	if err := json.Unmarshal(reports[len(reports)-1].Evidence, &evidence); err != nil {
		t.Fatal(err)
	}
	if evidence.MaterialQuestion != nil || evidence.MaterialBasis == nil {
		t.Fatal("confirmation did not produce verified handoff")
	}
	if c.Interaction {
		c.Materials.HandedOff = true
		c.TaskID = "product"
		task.ID = c.TaskID
		c.Phase, c.RoleKey = "product", "product"
		result, err = d.runDirect(t.Context(), task, "fixture", 0, slog.Default())
		if err != nil || result.Status != "completed" || ran != 2 {
			t.Fatal("product failed", result, err, ran)
		}
	}
}
