package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"github.com/multica-ai/multica/server/pkg/protocol"
	"os"
	"path/filepath"
	"strings"
)

// Capture the acceptance IDs and their required flags before the tester runs.
func (w *demandWorkspace) reviewCriteria(specPath string, receipt *protocol.ReviewReceipt) error {
	path := filepath.Join(w.Tree, w.FeatureRel, "acceptance-items.json")
	var baseline struct {
		Items []struct {
			ID, Text, SpecLocator string
			Required              *bool
		}
	}
	if !demandClean(path) {
		return errors.New("missing_acceptance_baseline")
	}
	raw, err := os.ReadFile(path)
	if err != nil || len(raw) > 2<<20 || json.Unmarshal(raw, &baseline) != nil || len(baseline.Items) == 0 {
		return errors.New("invalid_acceptance_baseline")
	}
	spec, err := os.ReadFile(specPath)
	if err != nil || demandDigest(spec) != receipt.SpecDigest {
		return errCandidate
	}
	receipt.Criteria = map[string]bool{}
	receipt.BaselineDigest = demandDigest(raw)
	matches := func(s string) bool { return strings.TrimSpace(s) != "" && bytes.Contains(spec, []byte(s)) }
	for _, item := range baseline.Items {
		if _, exists := receipt.Criteria[item.ID]; exists || strings.TrimSpace(item.ID) == "" || (!matches(item.SpecLocator) && !matches(item.Text)) {
			return errors.New("invalid_acceptance_baseline")
		}
		receipt.Criteria[item.ID] = item.Required == nil || *item.Required
	}
	return nil
}

func (w *demandWorkspace) reviewedInputs(spec, baseline string) bool {
	for file, want := range map[string]string{"spec.md": spec, "acceptance-items.json": baseline} {
		got, err := demandFileHash(filepath.Join(w.Tree, w.FeatureRel, file))
		if err != nil || got != want {
			return false
		}
	}
	return true
}

func (w *demandWorkspace) manualEvidence(c *protocol.DemandContext, ev map[string]any) error {
	if c.RoleKey != "manual-test" && c.RoleKey != "review" {
		return nil
	}
	spec := filepath.Join(w.Tree, w.FeatureRel, "spec.md")
	digest, err := demandFileHash(spec)
	if err != nil {
		return errRun
	}
	if c.RoleKey == "manual-test" {
		if !w.reviewedInputs(c.ReviewedSpec, c.ReviewedBaseline) || !w.designUnchanged(c.ReviewedDesign) {
			return errCandidate
		}
		var plan protocol.ManualPlan
		if demandRead(filepath.Join(w.runDir(), "manual-paths.json"), &plan) != nil || plan.TaskID != c.TaskID || plan.Tree != c.PreviousTree || plan.SpecDigest != digest || plan.RunID != w.RunID || len(plan.Paths) == 0 {
			return errors.New("invalid_manual_paths")
		}
		ev["plan"] = plan
		return nil
	}
	path := filepath.Join(w.runDir(), "review-gate-report.md")
	if !demandClean(path) {
		return errRun
	}
	b, e := os.ReadFile(path)
	if e != nil || len(b) > 2<<20 {
		return errRun
	}
	r := protocol.ReviewReceipt{TaskID: c.TaskID, Tree: c.PreviousTree, Head: c.BaseSHA, Digest: demandDigest(b), SpecDigest: digest}
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	head, tree, gate, task := 0, 0, 0, 0
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "Review Task:") {
			if line != "Review Task: "+c.TaskID {
				return errCandidate
			}
			task++
		}
		if strings.HasPrefix(line, "Reviewed HEAD:") {
			if line != "Reviewed HEAD: "+c.BaseSHA {
				return errCandidate
			}
			head++
		}
		if strings.HasPrefix(line, "Reviewed Candidate Tree:") {
			if line != "Reviewed Candidate Tree: "+c.PreviousTree {
				return errCandidate
			}
			tree++
		}
		if strings.HasPrefix(line, "GATE:") {
			gate++
		}
		if v, ok := strings.CutPrefix(line, "Affected paths: "); ok {
			for _, id := range strings.Split(v, ",") {
				r.Impact = append(r.Impact, strings.TrimSpace(id))
			}
		}
		if v, ok := strings.CutPrefix(line, "Impact basis: "); ok {
			r.Basis = strings.TrimSpace(v)
		}
	}
	if len(r.Impact) == 0 {
		r.Basis = ""
	}
	if task != 1 || gate != 1 || tree != 1 || head != 1 {
		return errCandidate
	}
	switch lines[len(lines)-1] {
	case "GATE: PASS":
		if err := w.reviewCriteria(spec, &r); err != nil {
			return err
		}
		r.DesignDigest, err = w.designEvidence(c, nil)
		if err != nil {
			return err
		}
		r.Verdict = "PASS"
	case "GATE: BLOCKED":
		r.Verdict = "BLOCKED"
	default:
		return errCandidate
	}
	ev["review"] = r
	return nil
}

// Keep an existing lint result only for the identical reviewed snapshot.
func (w *demandWorkspace) prepareReview(ctx context.Context, tree, diff string) error {
	dir := w.runDir()
	if !demandClean(dir) {
		return errRun
	}
	patch := filepath.Join(dir, "review.diff")
	file := filepath.Join(dir, "review-scope.json")
	var scope map[string]any
	if demandRead(file, &scope) != nil || scope["head"] != w.BaseSHA || scope["candidateTree"] != tree {
		scope = map[string]any{"changedLines": map[string]string{"status": "not-run", "reason": "No diagnostics for this snapshot"}}
	}
	stat, err := w.git(ctx, "diff", "--shortstat", w.BaseSHA, tree, "--")
	if err != nil {
		return errCandidate
	}
	paths, err := w.git(ctx, "diff", "--name-only", "-z", w.BaseSHA, tree, "--")
	if err != nil {
		return errCandidate
	}
	scope["base"], scope["merge_base"], scope["head"] = w.BaseSHA, w.BaseSHA, w.BaseSHA
	scope["candidateTree"], scope["diff_stat"], scope["diff_path"] = tree, stat, patch
	scope["changed_files"] = splitGitPaths(paths)
	data, err := json.Marshal(scope)
	if err != nil {
		return err
	}
	if err = copyFileAtomically(patch, strings.NewReader(diff)); err != nil {
		return err
	}
	return copyFileAtomically(file, bytes.NewReader(data))
}

func validAcceptanceTask(t Task) bool {
	c := t.Demand
	if c == nil || !c.Interaction || c.Command == protocol.DemandDeliver {
		return true
	}
	if c.RoleKey != "manual-test" && c.RoleKey != "review" && c.RoleKey != "ui-test" {
		return c.Phase != "manual-test"
	}
	return c.BaseSHA != "" && c.PreviousTree != "" && t.directEnv["REVIEWED_HEAD"] == c.BaseSHA && t.directEnv["REVIEWED_CANDIDATE_TREE"] == c.PreviousTree && t.ID != "" && c.TaskID == t.ID && c.RoleKey == c.Phase && t.directEnv["QSPEC_AGENT_ROLE"] == c.RoleKey && t.directEnv["QSPEC_ACCEPTANCE_TASK"] == t.ID && t.directEnv["QSPEC_AGENT_TASK"] == t.ID
}
