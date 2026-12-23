package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/multica-ai/multica/server/internal/agentquestion"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// Called with the ordinary directory lock held. Control actions never launch a CLI.
func (d *Daemon) runDirect(ctx context.Context, t Task, provider string, slot int, log *slog.Logger) (res TaskResult, err error) {
	c := t.Demand
	if c.PreparedAgent {
		root, e := d.demandSource(t)
		if e != nil {
			return res, e
		}
		w := demandWorkspace{demandIdentity: demandIdentity{Source: root, Tree: root, Branch: c.Branch, PMO: c.PMO, Issue: c.IssueID}, RunID: c.RunID}
		if e = w.openManaged(ctx, d.cfg.LocalStateDir, c); e != nil {
			return res, e
		}
		t.directEnv = map[string]string{
			"QSPEC_MULTICA_WORKSPACE": w.Tree, "QSPEC_AGENT_TASK": t.ID,
			"QSPEC_MULTICA_BRANCH": c.Branch, "QSPEC_MULTICA_ISSUE": c.IssueID,
			"QSPEC_MULTICA_RUN": c.RunID, "QSPEC_TECH_DOC_URL": c.TechDocURL,
		}
		return d.runner.run(ctx, t, provider, slot, log)
	}
	var w *demandWorkspace
	evidence := map[string]any{}
	defer func() {
		if errors.Is(err, errStartClaimRejected) {
			return
		}
		final, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		status, reason := "completed", ""
		if err != nil || res.Status == "failed" || res.Status == "cancelled" {
			status, reason = "failed", "member_failed"
			delete(evidence, "question")
			delete(evidence, "confirmation")
			delete(evidence, "material_attempt")
			if err != nil && demandRemoteName.MatchString(err.Error()) {
				reason = err.Error()
			}
		}
		if reportErr := d.demandReport(final, t, w, status, reason, evidence); reportErr != nil && err == nil {
			err = errors.New("direct_report_failed")
		}
		if err != nil {
			res.Status = "failed"
			res.FailureReason = "local_directory_error"
			res.Comment = err.Error()
		}
	}()
	root, e := d.demandSource(t)
	if e != nil {
		return res, e
	}
	w = &demandWorkspace{demandIdentity: demandIdentity{Source: root, Tree: root, Branch: c.Branch, PMO: c.PMO, Issue: c.IssueID}, RunID: c.RunID, TechDocURL: c.TechDocURL, SourceRevision: c.SourceRevision}
	w.MaterialState = c.Materials
	if c.Interaction {
		if e = w.openManaged(ctx, d.cfg.LocalStateDir, c); e != nil {
			return res, e
		}
		root = w.Tree
		if e = w.ensureConfig(ctx, c); e != nil {
			return res, e
		}
	}
	if w.Config != nil {
		raw, _ := json.Marshal(w.Config)
		digest := demandDigest(raw)
		if c.ConfigDigest != "" && c.ConfigDigest != digest {
			return res, errConfig
		}
		evidence["config_digest"] = digest
		evidence["constitution_source"] = w.Config.Files[1].Owner
	}
	if c.Command == protocol.DemandDeliver {
		if _, e = d.startTaskWithIntent(ctx, t); e != nil {
			return res, e
		}
		return w.commitDirect(ctx, c, evidence)
	}
	if c.Command != protocol.DemandExecute || t.Agent == nil {
		return res, errOwnership
	}
	expected := c.BaseSHA
	if expected == "" {
		expected = c.PreparedHead
	}
	if c.Interaction {
		expected = w.BaseSHA
	}
	head, e := prepareDirect(ctx, root, c.Branch, expected)
	if e != nil {
		return res, e
	}
	w.BaseSHA = head
	env, e := w.directEnv(ctx, c, evidence)
	if errors.Is(e, errMaterialOccupied) && c.Materials != nil {
		if e = w.memberCandidate(ctx, c, evidence); e != nil {
			return res, e
		}
		message := "旧物料目录可能仍被使用，或暂时无法核实目录安全。请关闭相关取料操作并核实目录后复查。"
		q := &protocol.MaterialQuestion{Kind: "materials-conflict", QuestionID: c.TaskID, TaskID: c.IssueID, RunID: c.RunID, SourceRevision: c.Materials.Input.SourceRevision, AvailableActions: []string{"recheck_conflict"}, Display: message}
		evidence["material_question"], evidence["question"] = q, message
		evidence["material_wait"] = &protocol.MaterialWait{Reason: q.Kind, Message: message, Actions: q.AvailableActions, TaskID: c.IssueID, QuestionID: c.TaskID, Revision: q.SourceRevision}
		return TaskResult{Status: "completed", BranchName: w.Branch}, nil
	}
	if e != nil {
		return res, e
	}
	if ctx.Err() != nil {
		return res, ctx.Err()
	}
	if source, err := d.demandSource(t); err != nil || source != w.Source {
		return res, errOwnership
	}
	if _, err := prepareDirect(ctx, w.Tree, c.Branch, w.BaseSHA); err != nil {
		return res, err
	}
	if e = d.demandReport(ctx, t, w, "prepared", "", map[string]any{"actual_directory": w.Tree, "actual_branch": w.Branch}); e != nil {
		return res, e
	}
	if c.Materials != nil && c.RoleKey == "materials" && c.Materials.Approval != nil {
		if _, e = d.startTaskWithIntent(ctx, t); e != nil {
			return res, e
		}
		if e = w.memberCandidate(ctx, c, evidence); e != nil {
			return res, e
		}
		if _, e = w.verifyMaterialBasis(c.Materials, true); e == nil {
			evidence["material_basis"] = c.Materials.Basis
			return TaskResult{Status: "completed", BranchName: w.Branch}, nil
		}
		c.Materials.Approval = nil
	}
	if (c.RoleKey == "ui-test" || c.RoleKey == "manual-test" || c.RoleKey == "review") && !demandHex.MatchString(c.PreviousTree) {
		return res, errCandidate
	}
	writer := c.RoleKey == "developer" || c.RoleKey == "senior"
	var originalCriteria string
	if writer || c.RoleKey == "review" {
		if w.UI.State != "" {
			originalCriteria, e = demandFileHash(filepath.Join(w.Tree, w.FeatureRel, "acceptance-items.json"))
			if e != nil || w.checkCriteria() != nil {
				return res, errCandidate
			}
		}
	}
	var reviewed string
	if c.RoleKey == "review" {
		reviewed, e = w.designDigest()
		if e != nil {
			return res, e
		}
	}
	if c.RoleKey == "ui-test" && !w.uiReviewValid(c) {
		return res, errCandidate
	}
	if c.RoleKey == "manual-test" && (!w.reviewedInputs(c.ReviewedSpec, c.ReviewedBaseline) || !w.designUnchanged(c.ReviewedDesign)) {
		return res, errCandidate
	}
	if c.PreviousTree != "" {
		prior := map[string]any{}
		if w.memberCandidate(ctx, c, prior) != nil || (prior["tree"] != c.PreviousTree && (!c.RecoverWrites || prior["diff"] == "")) {
			return res, errCandidate
		}
		if c.RoleKey == "review" {
			if e = w.prepareReview(ctx, c.PreviousTree, prior["diff"].(string)); e != nil {
				return res, e
			}
		}
	}
	if c.RoleKey == "ui-test" || c.RoleKey == "manual-test" || c.RoleKey == "review" {
		env["QSPEC_ACCEPTANCE_TASK"] = c.TaskID
		env["REVIEWED_HEAD"] = head
		env["REVIEWED_CANDIDATE_TREE"] = c.PreviousTree
	}
	env["QSPEC_INTERACTION"] = ""
	if c.Interaction {
		env["QSPEC_INTERACTION"] = protocol.InteractionCapability
	}
	if c.RoleKey == "ui-test" {
		if c.UI == nil || c.UI.Candidate != c.PreviousTree || c.UI.Source == "" {
			return res, errCandidate
		}
		raw, err := json.Marshal(c.UI)
		if err != nil {
			return res, err
		}
		env["QSPEC_UI_SESSION"] = string(raw)
		env["UI_SESSION_MODE"] = "multica"
		env["RUN_ID"] = c.RunID
	}
	env["QSPEC_AGENT_ROLE"] = c.RoleKey
	env["QSPEC_AGENT_TASK"] = c.TaskID
	env["QSPEC_QUESTION_ID"] = c.QuestionID
	env["QSPEC_USER_ANSWER"] = ""
	env["QSPEC_TECH_DOC_URL"] = ""
	if c.Materials != nil {
		input, e := json.Marshal(c.Materials.Input)
		if e != nil {
			return res, e
		}
		env["QSPEC_MATERIAL_INPUT"] = string(input)
		if c.Interaction && c.Materials.Approval != nil {
			approval, err := json.Marshal(c.Materials.Approval)
			if err != nil {
				return res, err
			}
			env["QSPEC_MATERIAL_APPROVAL"] = string(approval)
		}
		if c.Materials.Basis != nil {
			env["QSPEC_REQUIREMENT_BASIS"] = filepath.Join(w.runDir(), "requirement-basis", c.Materials.Basis.Revision+".json")
		}
	}
	if c.RoleKey == "materials" {
		env["QSPEC_TECH_DOC_URL"] = c.TechDocURL
		user, e := d.materialAccount(ctx, c)
		if e != nil {
			return res, e
		}
		env["QSPEC_FEISHU_USER"] = user
		if c.SourceRevision > 0 {
			env["QSPEC_SOURCE_REVISION"] = fmt.Sprint(c.SourceRevision)
		}
	}
	stageChoice := c.Interaction && (c.RoleKey == "developer" || c.RoleKey == "senior" || c.RoleKey == "review" || c.RoleKey == "manual-test")
	if stageChoice || c.RoleKey == "product" || c.RoleKey == "planning" || c.RoleKey == "materials" {
		if filepath.Base(c.TaskID) != c.TaskID || c.TaskID == "" {
			return res, errRun
		}
		dir := w.runDir()
		if w.RunID == "" {
			dir = filepath.Join(w.Tree, w.FeatureRel)
		}
		path := filepath.Join(dir, "question-"+c.TaskID+".txt")
		if _, e := os.Lstat(path); !os.IsNotExist(e) {
			return res, errRun
		}
		env["QSPEC_QUESTION_FILE"] = path
		if c.Answer != "" && !c.FeishuAccountReply {
			env["QSPEC_USER_ANSWER"] = c.Answer
		}
	}
	if c.Feedback != "" {
		env["QSPEC_REPAIR_FEEDBACK"] = c.Feedback
	}
	env["QSPEC_REVIEW_BLOCKS"] = fmt.Sprint(c.BlockedCount)
	if c.ConfirmVersion == 1 {
		for _, key := range []string{"QSPEC_CONFIRMATION", "QSPEC_DECISIONS", "QSPEC_REANALYZE"} {
			env[key] = ""
		}
		if e = w.confirmationEnv(c, env); e != nil {
			return res, e
		}
	}
	if w.Config != nil {
		raw, _ := json.Marshal(w.Config)
		env["QSPEC_PLATFORM_FILES"] = string(raw)
	}
	t.directEnv = env
	if !validAcceptanceTask(t) {
		return res, errors.New("acceptance_task_mismatch")
	}
	res, err = d.runner.run(ctx, t, provider, slot, log)
	if err != nil || res.Status != "completed" {
		if err == nil {
			err = errors.New("member_failed")
		}
		return res, err
	}
	res.BranchName = w.Branch
	if _, e = prepareDirect(ctx, root, c.Branch, head); e != nil {
		return res, e
	}
	if e = w.reconcileRun(c); e != nil {
		return res, e
	}

	if e = w.memberCandidate(ctx, c, evidence); e != nil {
		return res, e
	}
	if c.Materials != nil && c.RoleKey == "materials" {
		if evidence["diff"] != "" {
			return res, errCandidate
		}
		return res, w.materialReview(c, evidence)
	}
	if path := env["QSPEC_QUESTION_FILE"]; path != "" {
		if _, err := os.Lstat(path); !os.IsNotExist(err) {
			if err != nil || !demandClean(path) {
				return res, errRun
			}
			st, err := os.Stat(path)
			if err != nil || !st.Mode().IsRegular() || st.Size() > 8192 {
				return res, errors.New("question_invalid")
			}
			b, err := os.ReadFile(path)
			if err != nil || len(b) > 8192 || !utf8.Valid(b) || strings.TrimSpace(string(b)) == "" {
				return res, errors.New("question_invalid")
			}
			if c.RoleKey == "materials" {
				if c.Phase != "materials" || (c.PreviousTree == "" && evidence["diff"] != "") || (c.PreviousTree != "" && evidence["tree"] != c.PreviousTree) {
					return res, errCandidate
				}
				digest, account, e := w.waitingMaterial(string(b))
				if e != nil {
					return res, e
				}
				if account {
					if env["QSPEC_FEISHU_USER"] != "" {
						return res, errRun
					}
					evidence["feishu_account"] = true
				}
				evidence["material_attempt"] = digest
				evidence["question"] = string(b)
				return res, nil
			}
			if stageChoice {
				var payload agentquestion.Payload
				if json.Unmarshal(b, &payload) != nil {
					return res, errors.New("question_invalid")
				}
				payload, err = agentquestion.Normalize(payload)
				if err != nil || payload.Text == "" {
					return res, errors.New("question_invalid")
				}
				evidence["question"], evidence["questions"] = payload.Text, payload.Questions
			} else {
				evidence["question"] = string(b)
			}
		}
	}
	if c.ConfirmVersion == 1 {
		question, _ := evidence["question"].(string)
		result, err := readConfirmation(env["QSPEC_RESULT_FILE"], c.RoleKey, question, w)
		if err != nil {
			return res, err
		}
		evidence["confirmation"] = result
	}
	previousManifest := w.MaterialDigest
	if w.materials() != nil || c.RoleKey != "materials" && previousManifest != w.MaterialDigest {
		return res, errRun
	}
	result, _ := evidence["confirmation"].(*protocol.Confirmation)
	if c.RoleKey == "planning" && evidence["question"] == nil && w.checkHandoffCriteria(result) != nil {
		return res, errCandidate
	}
	if originalCriteria != "" {
		current, e := demandFileHash(filepath.Join(w.Tree, w.FeatureRel, "acceptance-items.json"))
		if e != nil || current != originalCriteria {
			return res, errCandidate
		}
	}
	if writer && w.checkWriter(ctx, c, evidence["tree"].(string)) != nil {
		return res, errCandidate
	}
	if c.RoleKey == "ui-test" && !w.uiReviewValid(c) {
		return res, errCandidate
	}
	if c.RoleKey == "review" {
		after, e := w.designDigest()
		if e != nil || after != reviewed {
			return res, errCandidate
		}
	}
	if c.RoleKey == "ui-test" {
		var result struct {
			Session string             `json:"session_id"`
			Task    string             `json:"task_id"`
			Prompt  *protocol.UIPrompt `json:"prompt"`
		}
		if demandRead(filepath.Join(w.runDir(), "ui-card-"+c.TaskID+".json"), &result) != nil || result.Session != c.UI.ID || result.Task != c.TaskID {
			return res, errors.New("ui_receipt_missing")
		}
		evidence["ui_prompt"] = result.Prompt
	}
	if evidence["questions"] != nil {
		return res, nil
	}
	return res, w.manualEvidence(c, evidence)
}
func (w *demandWorkspace) directEnv(ctx context.Context, c *protocol.DemandContext, ev map[string]any) (map[string]string, error) {
	return w.prepareMaterials(ctx, c, ev)
}

func (w *demandWorkspace) checkHandoffCriteria(result *protocol.Confirmation) error {
	if result != nil && result.Next == "product" {
		return nil
	}
	return w.checkCriteria()
}
