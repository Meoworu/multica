package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/multica-ai/multica/server/pkg/protocol"
)

type generalResult struct {
	Risks      string                 `json:"risks,omitempty"`
	Unverified string                 `json:"unverified,omitempty"`
	Summary    string                 `json:"summary"`
	Question   string                 `json:"question"`
	Items      []protocol.GeneralItem `json:"items"`
	Verdict    string                 `json:"verdict"`
	Head       string                 `json:"head"`
	Tree       string                 `json:"tree"`
	TaskID     string                 `json:"task_id"`
	Report     string                 `json:"report"`
}

var errGeneralEvidence = errors.New("invalid_general_evidence")

func (r generalResult) valid(phase string) error {
	if len(r.Risks) > 8192 || len(r.Unverified) > 8192 {
		return errGeneralEvidence
	}
	if r.Question != "" {
		if phase == "review" || strings.TrimSpace(r.Question) == "" || len(r.Question) > 8192 {
			return errGeneralEvidence
		}
		return nil
	}
	if strings.TrimSpace(r.Summary) == "" || len(r.Summary) > 8192 {
		return errGeneralEvidence
	}
	if phase == "review" {
		return nil
	}
	if len(r.Items) == 0 {
		return errGeneralEvidence
	}
	seen := map[string]bool{}
	for _, item := range r.Items {
		if strings.TrimSpace(item.ID) == "" || seen[item.ID] || phase != "product" && strings.TrimSpace(item.Task) == "" {
			return errGeneralEvidence
		}
		seen[item.ID] = true
		if phase == "develop" && (strings.TrimSpace(item.Evidence) == "" || (item.Result != "pass" && item.Result != "fail")) {
			return errGeneralEvidence
		}
	}
	return nil
}

func generalSkills(t Task) bool {
	c := t.Demand
	role := map[string]string{"product": "general-product", "planning": "general-planning", "develop": "general-developer", "review": "general-review", "recheck": "general-review", "confirm": "general-review"}[c.Phase]
	if role == "" || role != c.RoleKey || t.Agent == nil {
		return false
	}
	suffixes := map[string][]string{"general-product": {"specify", "clarify"}, "general-planning": {"plan", "tasks", "analyze"}, "general-developer": {"implement"}, "general-review": {"review-gate-review"}}[role]
	expected := map[string]bool{}
	for _, s := range suffixes {
		expected["gflight-speckit-general-"+s] = true
	}
	check := func(name, id string) bool {
		ok := expected[name] && id != ""
		delete(expected, name)
		return ok
	}
	if len(t.Agent.SkillRefs) > 0 {
		for _, s := range t.Agent.SkillRefs {
			if !check(s.Name, s.SnapshotID) {
				return false
			}
		}
	} else {
		for _, s := range t.Agent.Skills {
			if !check(s.Name, s.SnapshotID) {
				return false
			}
		}
	}
	return len(expected) == 0
}

func (d *Daemon) runGeneral(ctx context.Context, t Task, provider string, slot int, log *slog.Logger) (res TaskResult, err error) {
	c := t.Demand
	var w *demandWorkspace
	var ev protocol.GeneralEvidence
	defer func() {
		if errors.Is(err, errStartClaimRejected) {
			return
		}
		final, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		status, reason := "completed", ""
		if err != nil {
			status, reason = "failed", "general_failed"
			if demandRemoteName.MatchString(err.Error()) {
				reason = err.Error()
			}
			docs := ev.Docs
			ev = protocol.GeneralEvidence{}
			if errors.Is(err, errCandidate) {
				ev.Docs = docs
			}
		}
		if e := d.demandReport(final, t, w, status, reason, ev); e != nil && err == nil {
			err = errors.New("general_report_failed")
		}
		if err != nil {
			res.Status = "failed"
			res.FailureReason = "local_directory_error"
			res.Comment = err.Error()
			if errors.Is(err, errCandidate) {
				res.Comment = "Candidate changed. Preserve unrelated edits outside the project, restore the recorded files and branch, then resume on this issue for verification and review."
			}
		}
	}()
	root, e := d.demandSource(t)
	if e != nil {
		return res, e
	}
	if c.Command != protocol.DemandExecute || !generalSkills(t) {
		return res, errors.New("general_binding_invalid")
	}
	w = &demandWorkspace{demandIdentity: demandIdentity{Source: root, Tree: root, Branch: c.Branch, Issue: c.IssueID}, RunID: c.RunID, FeatureRel: c.FeatureRel, BaseSHA: c.BaseSHA}
	first := w.BaseSHA == ""
	if first && c.Phase != "product" {
		return res, errOwnership
	}
	prior, marker, e := w.prepareGeneralRun(ctx, d.cfg.LocalStateDir, c)
	if e != nil {
		return res, e
	}
	if first {
		if e = d.demandReport(ctx, t, w, "prepared", "", prior); e != nil {
			return res, e
		}
		_ = os.Remove(marker)
	} else if prior.Tree != c.PreviousTree || prior.Inputs != c.PreviousInputs {
		ev = prior
		return res, errCandidate
	}
	if c.Phase == "confirm" || c.Phase == "recheck" {
		if c.Phase == "confirm" && c.DecisionID == "" {
			return res, errOwnership
		}
		if _, e = d.startTaskWithIntent(ctx, t); e != nil {
			return res, e
		}
		ev, e = w.generalSnapshot(ctx)
		if e != nil || ev.Tree != prior.Tree || ev.Inputs != prior.Inputs {
			return res, errCandidate
		}
		ev.DecisionID = c.DecisionID
		return TaskResult{Status: "completed", BranchName: c.Branch}, nil
	}
	dir, e := os.MkdirTemp("", "general-result-")
	if e != nil {
		return res, e
	}
	defer os.RemoveAll(dir)
	dir, e = filepath.EvalSymlinks(dir)
	if e != nil {
		return res, e
	}
	output := filepath.Join(dir, "result.json")
	env := map[string]string{"QSPEC_AGENT_ROLE": c.RoleKey, "QSPEC_AGENT_TASK": t.ID, "QSPEC_RESULT_FILE": output, "QSPEC_MULTICA_BRANCH": c.Branch, "QSPEC_MULTICA_ISSUE": c.IssueID, "QSPEC_MULTICA_RUN": c.RunID, "RUN_ID": c.RunID, "QSPEC_USER_ANSWER": c.Answer, "QSPEC_REPAIR_FEEDBACK": c.Feedback}
	env["QSPEC_REQUIREMENT_TEXT"] = c.RequirementText
	agent := *t.Agent
	agent.Instructions += "\nRead prior RUN_DIR/handoff-<phase>-<taskID>.json files for validation history. Do not modify handoff files. Include remaining risks in risks and unverified items in unverified (both strings) in QSPEC_RESULT_FILE."
	t.Agent = &agent
	t.directEnv = env
	t.PriorSessionID = ""
	if c.Phase == "review" {
		if e = w.isolateGeneralReview(ctx, &t, dir, prior); e != nil {
			return res, e
		}
		root = t.generalReviewDir
	}
	feature := filepath.Join(root, c.FeatureRel)
	env["QSPEC_MULTICA_WORKSPACE"] = root
	env["QSPEC_MULTICA_FEATURE"] = feature
	env["SPECIFY_FEATURE_DIRECTORY"] = feature
	env["RUN_DIR"] = filepath.Join(feature, "runs", c.RunID)
	res, e = d.runner.run(ctx, t, provider, slot, log)
	if e != nil {
		return res, e
	}
	if res.Status != "completed" {
		return res, errors.New("member_failed")
	}
	res.BranchName = w.Branch
	var r generalResult
	if demandRead(output, &r) != nil || r.valid(c.Phase) != nil {
		return res, errGeneralEvidence
	}
	ev, e = w.generalSnapshot(ctx)
	if e != nil {
		return res, e
	}
	if c.Phase != "develop" && ev.Tree != prior.Tree {
		return res, errCandidate
	}
	ev.Summary, ev.Items, ev.Question = r.Summary, r.Items, r.Question
	ev.Risks, ev.Unverified = r.Risks, r.Unverified
	if r.Question != "" {
		return res, nil
	}
	if c.Phase == "review" {
		if ev.Inputs != prior.Inputs {
			return res, errCandidate
		}
		return res, r.review(c, &ev)
	}
	files := []string{"spec.md"}
	if c.Phase != "product" {
		files = append(files, "plan.md", "tasks.md", "analysis.md")
	}
	for _, file := range files {
		p := filepath.Join(feature, file)
		st, e := os.Lstat(p)
		if e != nil || !st.Mode().IsRegular() || st.Size() == 0 {
			return res, errGeneralEvidence
		}
	}
	if c.Phase == "develop" && ev.Diff == "" {
		return res, errCandidate
	}
	if !demandRemoteName.MatchString(c.TaskID) || !demandClean(w.runDir()) {
		return res, errOwnership
	}
	path := filepath.Join(w.runDir(), "handoff-"+c.Phase+"-"+c.TaskID+".json")
	file, e := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if e != nil {
		return res, errGeneralEvidence
	}
	e = json.NewEncoder(file).Encode(r)
	if file.Close() != nil || e != nil {
		return res, errGeneralEvidence
	}
	ev.Inputs, e = w.generalInputHashes(&ev.Docs)
	return res, e
}
