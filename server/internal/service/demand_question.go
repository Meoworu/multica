package service

import (
	"context"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/agentquestion"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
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
	s.UI, s.Manual, s.Approval, s.Review, s.Confirmation, s.Decisions = nil, nil, nil, nil, nil, nil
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
func questionPhase(phase string) bool {
	return phase == "materials" || phase == "product" || phase == "planning"
}

// Store the question and the single human mention in the same transaction.
// Only the question card carries the full text and authorizes a response.
func (d *demandRecord) ask(ctx context.Context, tx pgx.Tx, task pgtype.UUID, ev protocol.DirectEvidence) (*events.Event, error) {
	if choicePhase(d.Phase) {
		if !d.State.Interaction || ev.FeishuAccount || ev.Confirmation != nil || ev.Plan != nil || ev.Review != nil || ev.Commit != "" || ev.MaterialQuestion != nil || ev.MaterialBasis != nil || ev.MaterialWait != nil {
			return nil, ErrDemandInvalid
		}
		p, err := agentquestion.Normalize(agentquestion.Payload{Questions: ev.Questions})
		if err != nil || !safeDemandText(agentquestion.RenderQuestion(p)) {
			return nil, ErrDemandInvalid
		}
		conf := &protocol.Confirmation{Version: 1, Kind: "ask", Questions: p.Questions}
		conf.QuestionDigest = conf.QuestionsDigest(ev.Question)
		d.State.Confirmation = conf
	} else if len(ev.Questions) > 0 {
		return nil, ErrDemandInvalid
	}
	if !questionPhase(d.Phase) && !choicePhase(d.Phase) || (d.Phase != d.State.RoleKey && !(d.WorkflowVersion == generalVersion && d.Phase == "product" && d.State.RoleKey == "general-product")) || !safeDemandText(ev.Question) || !d.ActorID.Valid || !d.State.Agent.Valid {
		return nil, ErrDemandInvalid
	}
	if d.Phase == "materials" {
		if d.State.Materials != nil {
			if err := d.acceptMaterialQuestion(ev); err != nil {
				return nil, err
			}
		} else if len(ev.MaterialAttempt) != 64 || !demandSHA.MatchString(ev.MaterialAttempt) || ev.Review != nil || ev.Plan != nil || ev.Commit != "" {
			return nil, ErrDemandInvalid
		}
	} else if ev.MaterialAttempt != "" {
		return nil, ErrDemandInvalid
	}
	d.Status = "awaiting_user"
	d.State.FeishuQuestion = ev.FeishuAccount
	d.State.Question = ev.Question
	if ev.FeishuAccount && d.State.Materials == nil {
		d.State.Question = "未获取到飞书账号。请仅填写飞书用户名，提交即确认在本机保存并复用。请勿填写密码或验证码。"
	}
	if d.confirmationStage() {
		d.State.WaitSince = time.Now().Unix()
		if ev.Confirmation.QuestionID != "" {
			return nil, nil
		}
		d.State.QuestionID = util.UUIDToString(task)
		if _, err := d.ensureCard(ctx, tx, task); err != nil {
			return nil, err
		}
		_, err := tx.Exec(ctx, `INSERT INTO confirmation_notice(workspace_id,issue_id,demand_id,run_id,question_id) VALUES($1,$2,$3,$4,$5) ON CONFLICT DO NOTHING`, d.WorkspaceID, d.IssueID, d.ID, d.RunID, task)
		return nil, err
	}
	d.State.QuestionID = util.UUIDToString(task)
	d.State.MaterialAttempt = ev.MaterialAttempt
	if d.WorkflowVersion != "direct" || !d.State.Interaction {
		return d.postQuestion(ctx, tx, task, dbid.NewV7())
	}
	// Persist the question even if inserting its notification fails. A retry
	// uses the same source task and card, never a second agent execution.
	card, err := d.ensureCard(ctx, tx, task)
	if err != nil {
		return nil, err
	}
	if card.CommentID.Valid {
		return nil, ErrDemandConflict
	}
	var event *events.Event
	err = pgx.BeginFunc(ctx, tx, func(sp pgx.Tx) error {
		var postErr error
		event, postErr = d.postNotice(ctx, sp, task, dbid.NewV7(), card.ID)
		return postErr
	})
	if err == nil {
		return event, nil
	}
	_, err = tx.Exec(ctx, `INSERT INTO confirmation_notice(workspace_id,issue_id,demand_id,run_id,question_id,attempts) VALUES($1,$2,$3,$4,$5,1) ON CONFLICT DO NOTHING`, d.WorkspaceID, d.IssueID, d.ID, d.RunID, task)
	return nil, err
}
func (d *demandRecord) postQuestion(ctx context.Context, tx pgx.Tx, task, id pgtype.UUID) (*events.Event, error) {
	q := db.New(tx)
	issue, err := q.GetIssue(ctx, d.IssueID)
	if err != nil {
		return nil, err
	}
	if issue.WorkspaceID != d.WorkspaceID {
		return nil, ErrDemandForbidden
	}
	var card db.IssueQuestion
	if d.WorkflowVersion == "direct" {
		card, err = d.ensureCard(ctx, tx, task)
		if err != nil {
			return nil, err
		}
		if card.CommentID.Valid {
			return nil, ErrDemandConflict
		}
	}
	return d.postNotice(ctx, tx, task, id, card.ID)
}
func (d *demandRecord) postNotice(ctx context.Context, tx pgx.Tx, task, id, ref pgtype.UUID) (*events.Event, error) {
	q := db.New(tx)
	issue, err := q.GetIssue(ctx, d.IssueID)
	if err != nil {
		return nil, err
	}
	notice, err := q.CreateComment(ctx, db.CreateCommentParams{
		ID: id, IssueID: d.IssueID, WorkspaceID: d.WorkspaceID, AuthorType: "agent", AuthorID: d.State.Agent, Type: "comment", SourceTaskID: task,
		Content: fmt.Sprintf("[@发起人](mention://member/%s) 请在本任务的[待确认问题卡片](#demand-question-%s)中答复。", util.UUIDToString(d.ActorID), d.State.QuestionID),
	})
	if err != nil {
		return nil, err
	}
	fields := commentEventFields(notice.Comment())
	fields["revision"] = notice.Revision
	if ref.Valid {
		tag, err := tx.Exec(ctx, `UPDATE issue_question SET delivery='sent',comment_id=$3 WHERE workspace_id=$1 AND id=$2 AND (comment_id IS NULL OR comment_id=$3) AND status='open'`, d.WorkspaceID, ref, id)
		if err != nil {
			return nil, err
		}
		if tag.RowsAffected() != 1 {
			return nil, ErrDemandConflict
		}
		fields["question_ref"] = ref.String()
	}
	payload := map[string]any{"comment": fields, "issue_title": issue.Title, "issue_status": "awaiting_confirmation", "issue_revision": notice.IssueRevision}
	AddCommentIssueTouch(payload, notice.IssueUpdatedAt, notice.IssueLastActivityAt)
	return &events.Event{Type: protocol.EventCommentCreated, WorkspaceID: util.UUIDToString(d.WorkspaceID), ActorType: "agent", ActorID: util.UUIDToString(d.State.Agent), Payload: payload}, nil
}
