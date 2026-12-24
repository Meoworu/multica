package service

import (
	"net/url"
	"regexp"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/pkg/protocol"
	"github.com/multica-ai/multica/server/pkg/redact"
)

var demandCredential = regexp.MustCompile(`(?i)(?:\b(?:bearer\s+|(?:[\w-]*(?:token|password|secret|signature|cookie)|auth|code|api[_-]?key|otp)\s*[=:])|(?:验证码|密码|口令)\s*[：:=]?\s*\d|https?://[^\s/?#]+@)`)

func safeDemandText(text string) bool {
	if len(text) > 8192 || strings.ContainsRune(text, 0) || strings.TrimSpace(text) == "" {
		return false
	}
	decoded, err := url.PathUnescape(text)
	if err != nil {
		decoded = text
	}
	return !demandCredential.MatchString(decoded) && redact.Text(decoded) == decoded
}

func validTechnicalSource(text string) bool {
	if text == "" {
		return true
	}
	u, err := url.Parse(text)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Port() != "" || u.Path == "" || u.Path == "/" || strings.ContainsAny(text, "\n\t ,;、，；") || !safeDemandText(text) {
		return false
	}
	host := strings.ToLower(u.Hostname())
	return host == "feishu.cn" || strings.HasSuffix(host, ".feishu.cn")
}

func (d *demandRecord) changeTechnicalSource(actor pgtype.UUID, r DemandRequest) (bool, error) {
	s := &d.State
	if actor != d.ActorID || !d.RunID.Valid || d.Phase != "materials" || s.RoleKey != "materials" || (d.Status != "awaiting_user" && d.Status != "blocked" && d.Status != "ready") || r.QuestionID != s.QuestionID {
		return false, ErrDemandConflict
	}
	next := ""
	if r.Choice == "replace_tech_doc" {
		if r.Development == nil {
			return false, ErrDemandInvalid
		}
		v, e := normalizeDevelopment(*r.Development)
		if e != nil || v.TechDocURL == "" || v.PMO != d.PMO || v.Branch != d.Branch {
			return false, ErrDemandInvalid
		}
		next = v.TechDocURL
	} else if r.Development != nil {
		return false, ErrDemandInvalid
	}
	if s.TechDocURL == next {
		return false, ErrDemandConflict
	}
	s.FeishuQuestion = false
	s.TechDocURL = next
	s.SourceRevision++
	s.Question, s.Answer, s.QuestionID, s.MaterialAttempt = "", "", "", ""
	d.Status = "preparing"
	return true, nil
}

func (d *demandRecord) replaceDevelopmentDocument(url string) {
	input := d.State.Materials.Input
	sources := make([]protocol.MaterialSource, 0, len(input.Sources)+1)
	for _, src := range input.Sources {
		if src.ID != "initial-tech-doc" {
			sources = append(sources, src)
		}
	}
	if url != "" {
		sources = append(sources, protocol.MaterialSource{ID: "initial-tech-doc", Type: "tech-doc", URL: url})
	}
	input.Sources = sources
	input.SourceRevision = max(input.SourceRevision, d.State.SourceRevision) + 1
	// Keep the checkout, configuration and unrelated input sources. Decisions
	// and delivery candidates are scoped to the previous material basis.
	s := &d.State
	s.Manual, s.Approval, s.Review, s.Confirmation, s.Decisions = nil, nil, nil, nil, nil
	s.ReviewHistory = nil
	s.CandidateTree, s.Head, s.Diff, s.Acceptance, s.AcceptanceResult, s.Commit = "", "", "", "", "", ""
	s.Previous, s.Opinion, s.OldRun, s.OldIssue, s.Choice = "", "", "", "", ""
	s.Blocks, s.RecoverWrites = 0, false
	s.Planner, s.LastDirectTask = pgtype.UUID{}, pgtype.UUID{}
	s.RoleKey, d.Phase, d.BlockedReason = "materials", "materials", ""
	d.State.Materials = &protocol.MaterialState{Version: 2, Input: input}
	d.State.SourceRevision = input.SourceRevision
	d.State.TechDocURL = url
	d.State.Question, d.State.Answer, d.State.QuestionID, d.State.MaterialAttempt = "", "", "", ""
	d.State.FeishuQuestion = false
	d.Status = "preparing"
}

func choicePhase(phase string) bool {
	return phase == "developer" || phase == "senior" || phase == "review" || phase == "manual-test"
}
