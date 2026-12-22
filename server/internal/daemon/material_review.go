package daemon

import (
	"fmt"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/multica-ai/multica/server/pkg/protocol"
)

func (w *demandWorkspace) materialReview(c *protocol.DemandContext, evidence map[string]any) error {
	var basis protocol.RequirementBasis
	if demandRead(filepath.Join(w.runDir(), "requirement-basis/current.json"), &basis) != nil {
		return errRun
	}
	state := *c.Materials
	state.Basis = &basis
	if _, err := w.verifyMaterialBasis(&state, false); err != nil {
		return err
	}
	q := protocol.MaterialQuestion{Kind: "materials-input", QuestionID: c.TaskID, TaskID: w.Issue, RunID: w.RunID, SourceRevision: basis.SourceRevision, AvailableActions: []string{"supplement_materials"}}
	if c.Interaction && basis.CanRetryUI() {
		q.AvailableActions = append(q.AvailableActions, "retry_ui")
	}
	var lines []string
	seen := map[string]bool{}
	for _, m := range basis.Materials {
		key := m.Type + " " + m.Source
		if !seen[key] {
			lines = append(lines, key)
			seen[key] = true
		}
	}
	if basis.HasBasis {
		q.Kind = "materials-review"
		q.BasisDigest = basis.BasisDigest
		q.AvailableActions = append([]string{"confirm_materials"}, q.AvailableActions...)
		q.Display = "根据您当前提供的信息，已获取以下物料：\n" + strings.Join(lines, "\n")
	} else {
		q.Display = "未获取到可用物料。请补充技术文档、PRD 链接、朱雀 UI 地址，或直接填写具体需求。"
	}
	if basis.RequirementText != "" {
		q.Display += "\n需求内容：" + materialSummary(basis.RequirementText, 3000)
	}
	for _, m := range basis.Missing {
		q.Display += fmt.Sprintf("\n未获取：%s（%s）", m.Type, m.Reason)
	}
	var attempt struct {
		RunID, PMO, SourceRevision, Revision, ManifestPath, ManifestDigest string
		Blockers                                                           []struct{ Kind, Question string }
	}
	currentAttempt := demandRead(filepath.Join(w.Tree, w.FeatureRel, "materials/latest-attempt.json"), &attempt) == nil &&
		attempt.RunID == w.RunID && attempt.PMO == w.PMO && attempt.SourceRevision == strconv.FormatInt(c.SourceRevision, 10) &&
		attempt.ManifestPath == filepath.ToSlash(filepath.Join(w.FeatureRel, "materials", attempt.Revision, "manifest.json")) && demandUUID.MatchString(attempt.Revision)
	if currentAttempt {
		hash, err := demandFileHash(filepath.Join(w.Tree, attempt.ManifestPath))
		currentAttempt = err == nil && hash == attempt.ManifestDigest
	}
	if currentAttempt && len(attempt.Blockers) > 0 {
		b := attempt.Blockers[0]
		for _, candidate := range attempt.Blockers {
			if candidate.Kind == "feishu-auth" || candidate.Kind == "feishu-permission" {
				b = candidate
				break
			}
		}
		for _, candidate := range attempt.Blockers {
			if candidate.Kind == "feishu-account" {
				b = candidate
				break
			}
		}
		reason, action := b.Kind, ""
		switch b.Kind {
		case "feishu-auth", "feishu-permission":
			action = "recheck_auth"
			if b.Kind == "feishu-auth" {
				q.AvailableActions = append(q.AvailableActions, "resend_auth")
			}
		case "ui-selection", "ui-prompt", "ui-correction", "ui-link":
			reason, action = "ui-save", "recheck_ui"
		case "feishu-account":
			if !basis.HasBasis {
				q.Kind = "feishu-account"
			}
			q.AvailableActions = append(q.AvailableActions, "answer")
			evidence["feishu_account"] = true
		}
		q.Display += "\n" + b.Question
		if action != "" {
			q.AvailableActions = append(q.AvailableActions, action)
		}
		evidence["material_wait"] = &protocol.MaterialWait{Reason: reason, Message: b.Question, Actions: q.AvailableActions, TaskID: w.Issue, QuestionID: q.QuestionID, Revision: q.SourceRevision}
	}
	if basis.HasBasis {
		q.Display += "\n是否进入下一环节？"
	}
	if len(q.Display) > 8192 {
		q.Display = materialSummary(q.Display, 8000)
	}
	evidence["material_basis"] = &basis
	evidence["material_question"] = &q
	evidence["question"] = q.Display
	return nil
}

func materialSummary(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	for limit > 0 && text[limit]&0xc0 == 0x80 {
		limit--
	}
	return text[:limit] + "…"
}
