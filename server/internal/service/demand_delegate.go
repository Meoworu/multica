package service

import (
	"context"
	"encoding/json"
	"os"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// Accept an explicit, standalone development object. Quoted examples and
// unrelated task prose must not turn a discussion into a development run.
func delegatedInput(text string) (protocol.Development, bool, error) {
	var envelope struct {
		Development *protocol.Development `json:"development"`
	}
	found := false
	fenced := false
	for line := range strings.SplitSeq(text, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "```") || strings.HasPrefix(line, "~~~") {
			fenced = !fenced
			continue
		}
		if fenced || !strings.HasPrefix(line, "{") || !strings.Contains(line, `"development"`) {
			continue
		}
		decoder := json.NewDecoder(strings.NewReader(line))
		decoder.DisallowUnknownFields()
		if found || !uniqueJSON([]byte(line), &envelope) || decoder.Decode(&envelope) != nil || envelope.Development == nil {
			return protocol.Development{}, true, ErrDemandInvalid
		}
		found = true
	}
	if !found {
		return protocol.Development{}, false, nil
	}
	v, err := normalizeDevelopment(*envelope.Development)
	return v, true, err
}

// StartDelegatedDemand accepts a resolved direct-squad leader handoff only when
// the persisted comment, source run and target belong to this issue and squad.
func (s *TaskService) StartDelegatedDemand(ctx context.Context, i db.Issue, c db.Comment, target pgtype.UUID) (bool, error) {
	if s == nil || s.TxStarter == nil || os.Getenv("MULTICA_LOCAL_MODE") != "1" || i.AssigneeType.String != "squad" || c.AuthorType != "agent" || !c.SourceTaskID.Valid {
		return false, nil
	}
	dev, found, err := delegatedInput(c.Content)
	if !found || err != nil {
		return found, err
	}
	tx, err := s.TxStarter.Begin(ctx)
	if err != nil {
		return true, err
	}
	var actor pgtype.UUID
	err = tx.QueryRow(ctx, `SELECT src.originator_user_id FROM issue i
 JOIN squad sq ON sq.workspace_id=i.workspace_id AND sq.id=i.assignee_id AND sq.archived_at IS NULL AND sq.handoff_mode='direct'
 JOIN comment c ON c.workspace_id=i.workspace_id AND c.issue_id=i.id AND c.author_type='agent' AND c.author_id=sq.leader_id AND c.deleted_at IS NULL
 JOIN agent_task_queue src ON src.id=c.source_task_id AND src.issue_id=i.id AND src.is_leader_task AND src.squad_id=sq.id AND src.agent_id=sq.leader_id
 JOIN resource_binding b ON b.workspace_id=i.workspace_id AND b.kind='squad' AND b.object_id=sq.id AND b.package_key='gflight-international-frontend' AND NOT b.withdrawn
 JOIN resource_binding a ON a.workspace_id=i.workspace_id AND a.subscription_id=b.subscription_id AND a.kind='agent' AND a.package_key='materials' AND NOT a.withdrawn
 WHERE i.workspace_id=$1 AND i.id=$2 AND i.assignee_type='squad' AND i.assignee_id=$3 AND i.project_id=$4 AND c.id=$5 AND c.source_task_id=$6 AND c.content=$7 AND a.object_id=$8`, i.WorkspaceID, i.ID, i.AssigneeID, i.ProjectID, c.ID, c.SourceTaskID, c.Content, target).Scan(&actor)
	tx.Rollback(ctx)
	if err != nil || !actor.Valid {
		return true, ErrDemandForbidden
	}
	_, err = s.ChangeDemand(ctx, i, actor, "start", DemandRequest{RequestID: c.ID.String(), Entry: "direct", Development: &dev})
	return true, err
}

// Ordinary comments remain visible in the thread but cannot consume a question.
func (s *TaskService) WaitingForDemandAnswer(ctx context.Context, i db.Issue) bool {
	if s == nil || s.TxStarter == nil || os.Getenv("MULTICA_LOCAL_MODE") != "1" || i.Status != "awaiting_confirmation" {
		return false
	}
	tx, err := s.TxStarter.Begin(ctx)
	if err != nil {
		return true
	}
	defer tx.Rollback(ctx)
	var waiting bool
	err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM demand_workspace WHERE workspace_id=$1 AND issue_id=$2 AND workflow_version IN ('direct','general-v1') AND status='awaiting_user' AND state->>'question_id'<>'')`, i.WorkspaceID, i.ID).Scan(&waiting)
	return err != nil || waiting
}
