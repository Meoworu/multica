package daemon

import (
	"path/filepath"
	"strconv"
	"strings"
)

// Only the current, failed, user-actionable attempt may suspend intake.
// Do not trust the question file independently of the archived blockers.
func (w *demandWorkspace) waitingMaterial(question string) (string, bool, error) {
	type attempt struct {
		SourceRevision                                           string
		UI                                                       struct{ State string }
		Materials                                                []struct{ Source, Status, ErrorCode string }
		RunID, PMO, Revision, ManifestDigest, SourceManifestPath string
		Usable                                                   *bool
		Blockers                                                 []struct{ Kind, Question, SourceID string }
	}
	var current, latest, source attempt
	if demandRead(filepath.Join(w.runDir(), "materials-attempt.json"), &current) != nil ||
		current.Usable == nil || *current.Usable || current.RunID != w.RunID || current.PMO != w.PMO ||
		!demandUUID.MatchString(current.Revision) || len(current.Blockers) == 0 {
		return "", false, errRun
	}
	base := filepath.Join(w.Tree, w.FeatureRel, "materials")
	expected := filepath.Join(w.FeatureRel, "materials", current.Revision, "manifest.json")
	if current.SourceManifestPath != expected {
		return "", false, errRun
	}
	path := filepath.Join(w.Tree, expected)
	sum, err := demandFileHash(path)
	if err != nil || sum != current.ManifestDigest || demandRead(path, &source) != nil ||
		w.SourceRevision > 0 && source.SourceRevision != strconv.FormatInt(w.SourceRevision, 10) || source.PMO != w.PMO || source.RunID != w.RunID || source.Revision != current.Revision || len(source.Blockers) == 0 ||
		demandRead(filepath.Join(base, "latest-attempt.json"), &latest) != nil || latest.Usable == nil || *latest.Usable ||
		latest.RunID != w.RunID || latest.PMO != w.PMO || latest.ManifestDigest != sum || latest.Revision != current.Revision {
		return "", false, errRun
	}
	first := source.Blockers[0]
	if current.Blockers[0] != first || strings.TrimSpace(first.Question) != strings.TrimSpace(question) {
		return "", false, errRun
	}
	if first.Kind == "feishu-auth" || first.Kind == "feishu-permission" {
		for _, doc := range source.Materials {
			if doc.Status == "denied" && doc.ErrorCode == first.Kind && doc.Source != "" && demandDigest([]byte(doc.Source)) == first.SourceID {
				return sum, false, nil
			}
		}
		return "", false, errRun
	}
	if first.SourceID != w.PMO {
		return "", false, errRun
	}
	switch source.UI.State {
	case "needs-account":
		if first.Kind == "feishu-account" && len(source.Blockers) == 1 && len(source.Materials) == 0 {
			return sum, true, nil
		}
	case "needs-link":
		if first.Kind == "ui-link" {
			return sum, false, nil
		}
	case "needs-selection":
		if first.Kind == "ui-selection" {
			return sum, false, nil
		}
	case "needs-prompt":
		if first.Kind == "ui-prompt" {
			return sum, false, nil
		}
	case "invalid-link", "unmatched":
		if first.Kind == "ui-correction" {
			return sum, false, nil
		}
	}
	return "", false, errRun
}
