package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"

	"github.com/multica-ai/multica/server/pkg/protocol"
)

type designCriteria struct {
	ManifestDigest   string
	PendingQuestions []json.RawMessage
	ExcludedModules  []struct{ ModuleID, Reason, DecisionRef string }
	Items            []struct {
		ID                 string
		ModuleIDs, Targets []string
	}
}

func (w *demandWorkspace) criteria() (*designCriteria, error) {
	var baseline designCriteria
	if demandRead(filepath.Join(w.Tree, w.FeatureRel, "acceptance-items.json"), &baseline) != nil ||
		baseline.ManifestDigest != w.MaterialDigest || len(baseline.PendingQuestions) > 0 || len(baseline.Items) == 0 {
		return nil, errCandidate
	}
	required := map[string]bool{}
	for _, m := range w.UI.Modules {
		required[m.ModuleID] = true
	}
	for _, excluded := range baseline.ExcludedModules {
		if !required[excluded.ModuleID] || strings.TrimSpace(excluded.Reason) == "" || strings.TrimSpace(excluded.DecisionRef) == "" {
			return nil, errCandidate
		}
		delete(required, excluded.ModuleID)
	}
	ids := map[string]bool{}
	for _, item := range baseline.Items {
		if strings.TrimSpace(item.ID) == "" || ids[item.ID] {
			return nil, errCandidate
		}
		ids[item.ID] = true
		for _, id := range item.ModuleIDs {
			if _, ok := required[id]; !ok || len(item.Targets) == 0 {
				return nil, errCandidate
			}
			required[id] = false
			for _, name := range item.Targets {
				if !filepath.IsLocal(name) || name == "." || filepath.Clean(name) != name {
					return nil, errCandidate
				}
			}
		}
	}
	for _, unmapped := range required {
		if unmapped {
			return nil, errCandidate
		}
	}
	return &baseline, nil
}

func (w *demandWorkspace) checkCriteria() error {
	// Offline fixtures do not publish an online intake decision.
	if w.UI.State == "" {
		return nil
	}
	_, e := w.criteria()
	return e
}

type designEntry struct {
	Role, TaskID, ModuleID, DesignDigest, Implementation, SelfTest string
	AcceptanceIDs, Targets, Constraints                            []string
}

func (e designEntry) covers(task, module, criterion, target, digest string) bool {
	return e.TaskID == task && e.DesignDigest == digest && e.ModuleID == module &&
		slices.Contains(e.AcceptanceIDs, criterion) && slices.Contains(e.Targets, target) &&
		strings.TrimSpace(e.Implementation) != "" && strings.TrimSpace(e.SelfTest) != "" &&
		slices.ContainsFunc(e.Constraints, func(s string) bool { return strings.TrimSpace(s) != "" })
}

// A takeover only needs new evidence for its own edits. At review the latest
// writer of every target must still match the write guard's durable ledger.
func (w *demandWorkspace) designEvidence(c *protocol.DemandContext, changed []string) (string, error) {
	if w.UI.State != "ready" {
		return "", w.checkCriteria()
	}
	baseline, err := w.criteria()
	if err != nil {
		return "", err
	}
	if len(baseline.ExcludedModules) == len(w.UI.Modules) {
		return "", nil
	}
	var usage struct {
		RunID   string
		Entries []designEntry
	}
	var ledger struct {
		Targets map[string]struct {
			DesignTaskID, DesignDigest string
			DesignProofs               map[string]string
		}
	}
	if demandRead(filepath.Join(w.runDir(), "flash-baseline.json"), &ledger) != nil ||
		demandRead(filepath.Join(w.runDir(), "design-usage.json"), &usage) != nil || usage.RunID != w.RunID {
		return "", errCandidate
	}
	proofs := map[string][][]any{}
	for _, item := range baseline.Items {
		for _, module := range item.ModuleIDs {
			for _, name := range item.Targets {
				guard := ledger.Targets[name]
				own := slices.Contains(changed, name)
				if c.RoleKey != "review" && !own {
					continue
				}
				if guard.DesignTaskID == "" || guard.DesignDigest != w.UI.SHA256 || own && guard.DesignTaskID != c.TaskID {
					return "", errCandidate
				}
				matches := 0
				for _, e := range usage.Entries {
					if (e.Role == "developer" || e.Role == "senior") && (!own || e.Role == c.RoleKey) && e.covers(guard.DesignTaskID, module, item.ID, name, w.UI.SHA256) {
						matches++
						proofs[name] = append(proofs[name], []any{e.Role, e.TaskID, module, e.DesignDigest, item.ID, name, e.AcceptanceIDs, e.Targets, e.Constraints})
					}
				}
				if matches != 1 {
					return "", errCandidate
				}
			}
		}
	}
	// Use the same ordered JSON arrays as flash-candidate.py, without the
	// encoder's trailing newline or HTML escaping. Exclude post-write fields.
	for name, records := range proofs {
		var buf bytes.Buffer
		enc := json.NewEncoder(&buf)
		enc.SetEscapeHTML(false)
		guard := ledger.Targets[name]
		if enc.Encode(records) != nil || demandDigest(bytes.TrimSuffix(buf.Bytes(), []byte("\n"))) != guard.DesignProofs[guard.DesignTaskID] {
			return "", errCandidate
		}
	}
	return w.designDigest()
}

func (w *demandWorkspace) designDigest() (string, error) {
	if w.UI.State != "ready" {
		return "", nil
	}
	baseline, e := w.criteria()
	if e != nil {
		return "", e
	}
	if len(baseline.ExcludedModules) == len(w.UI.Modules) {
		return "", nil
	}
	usage, e := demandFileHash(filepath.Join(w.runDir(), "design-usage.json"))
	if e != nil {
		return "", errCandidate
	}
	ledger, e := demandFileHash(filepath.Join(w.runDir(), "flash-baseline.json"))
	if e != nil {
		return "", errCandidate
	}
	return demandDigest([]byte(w.MaterialDigest + ":" + usage + ":" + ledger)), nil
}
func (w *demandWorkspace) designUnchanged(want string) bool {
	got, e := w.designDigest()
	return e == nil && got == want && w.checkCriteria() == nil
}

// Pre-review UI runs have no receipt. A reviewed run must keep both
// document digests even when no design modules apply.
func (w *demandWorkspace) uiReviewValid(c *protocol.DemandContext) bool {
	if c.ReviewedSpec == "" && c.ReviewedBaseline == "" && c.ReviewedDesign == "" {
		return true
	}
	return w.reviewedInputs(c.ReviewedSpec, c.ReviewedBaseline) && w.designUnchanged(c.ReviewedDesign)
}

func (w *demandWorkspace) checkWriter(ctx context.Context, c *protocol.DemandContext, tree string) error {
	if w.UI.State != "ready" {
		return w.checkCriteria()
	}
	from := c.PreviousTree
	if from == "" {
		from = w.BaseSHA
	}
	paths, err := w.git(ctx, "diff", "--name-only", "--no-renames", "-z", from, tree, "--")
	if err != nil {
		return errCandidate
	}
	_, err = w.designEvidence(c, splitGitPaths(paths))
	return err
}
