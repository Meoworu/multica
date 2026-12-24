package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/multica-ai/multica/server/internal/agentquestion"
	"os"
	"regexp"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

var (
	ErrDemandConflict  = errors.New("demand state conflict")
	ErrDemandForbidden = errors.New("demand access denied")
	ErrDemandInvalid   = errors.New("invalid demand request")
	demandPMO          = regexp.MustCompile(`^(FD|PT|TRAIN)-[0-9]{1,32}$`)
	demandRef          = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9_./-]{0,199}$`)
	demandSHA          = regexp.MustCompile(`^([a-f0-9]{40}|[a-f0-9]{64})$`)
)

type FindingDecision struct {
	ID     string `json:"finding_id"`
	Action string `json:"action"`
}
type DemandRequest struct {
	UI                     *protocol.UIAction        `json:"-"`
	AuthorizationID        string                    `json:"authorization_id,omitempty"`
	DraftRevision          int                       `json:"draft_revision,omitempty"`
	FinalAction            string                    `json:"final_action,omitempty"`
	Paths                  []manualChoice            `json:"paths,omitempty"`
	UIDisposition          string                    `json:"ui_disposition,omitempty"`
	Interaction            bool                      `json:"-"`
	Answers                []agentquestion.Answer    `json:"answers,omitempty"`
	QuestionDigest         string                    `json:"question_digest,omitempty"`
	Decisions              []FindingDecision         `json:"decisions,omitempty"`
	Bulk                   string                    `json:"bulk,omitempty"`
	ArtifactDigest         string                    `json:"artifact_digest,omitempty"`
	FindingsDigest         string                    `json:"findings_digest,omitempty"`
	ExpectedSourceRevision int64                     `json:"expected_source_revision,omitempty"`
	BasisDigest            string                    `json:"basis_digest,omitempty"`
	RequirementText        *string                   `json:"requirement_text,omitempty"`
	TextOperation          string                    `json:"text_operation,omitempty"`
	Sources                []protocol.MaterialSource `json:"sources,omitempty"`
	SourceOperation        string                    `json:"source_operation,omitempty"`
	SourceIDs              []string                  `json:"source_ids,omitempty"`
	SquadID                string                    `json:"squad_id,omitempty"`
	Branch                 string                    `json:"branch,omitempty"`
	RevisionKind           string                    `json:"revision_kind,omitempty"`
	QuestionID             string                    `json:"question_id,omitempty"`
	Attachment             string                    `json:"attachment"`
	ReplyID                string                    `json:"reply_id"`
	PathID                 string                    `json:"path_id"`
	Selected               []string                  `json:"selected"`
	Note                   string                    `json:"note"`
	Digest                 string                    `json:"digest"`
	ReportDigest           string                    `json:"report_digest"`
	Development            *protocol.Development     `json:"development,omitempty"`
	RequestID              string                    `json:"request_id"`
	Revision               int64                     `json:"revision"`
	DemandID               string                    `json:"demand_id"`
	ResourceID             string                    `json:"resource_id"`
	RunID                  string                    `json:"run_id"`
	PMO                    string                    `json:"pmo"`

	Entry         string `json:"entry"`
	Remote        string `json:"remote"`
	Phase         string `json:"phase"`
	Round         int    `json:"round"`
	CandidateTree string `json:"candidate_tree"`
	Head          string `json:"head"`

	Choice string `json:"choice"`
}

type demandRecord struct {
	Preparation        *protocol.PreparationResult `json:"preparation,omitempty"`
	ReceiptPending     bool                        `json:"receipt_pending,omitempty"`
	CanAnswer          *bool                       `json:"can_answer,omitempty"`
	AccessReason       string                      `json:"access_reason,omitempty"`
	NotificationStatus string                      `json:"notification_status,omitempty"`
	ID                 pgtype.UUID                 `json:"id"`
	WorkspaceID        pgtype.UUID                 `json:"workspace_id"`
	IssueID            pgtype.UUID                 `json:"issue_id"`
	ProjectID          pgtype.UUID                 `json:"project_id"`
	ActorID            pgtype.UUID                 `json:"actor_id"`
	CycleID            pgtype.UUID                 `json:"cycle_id"`
	ResourceID         pgtype.UUID                 `json:"resource_id"`
	DaemonID           string                      `json:"daemon_id"`
	SubscriptionID     pgtype.UUID                 `json:"subscription_id"`
	SnapshotID         pgtype.UUID                 `json:"snapshot_id"`
	WorkflowVersion    string                      `json:"workflow_version"`
	Preview            bool                        `json:"preview"`
	PMO                string                      `json:"pmo"`
	RequestedBranch    string                      `json:"requested_branch"`
	Branch             string                      `json:"branch"`
	Remote             string                      `json:"remote"`
	BaseSHA            string                      `json:"base_sha"`
	RunID              pgtype.UUID                 `json:"run_id"`
	FeatureRel         string                      `json:"feature_rel"`
	Phase              string                      `json:"phase"`
	Owner              string                      `json:"owner"`
	Status             string                      `json:"status"`
	Revision           int64                       `json:"revision"`
	TaskID             pgtype.UUID                 `json:"active_task_id"`
	Epoch              int64                       `json:"lease_epoch"`
	BlockedReason      string                      `json:"blocked_reason"`
	ResumeStatus       string                      `json:"resume_status"`
	Round              int                         `json:"round"`
	Attempt            int                         `json:"attempt"`
	State              demandState                 `json:"state"`
}

type demandState struct {
	DocumentWriter     pgtype.UUID              `json:"document_writer"`
	PreviousWorkspace  string                   `json:"previous_workspace,omitempty"`
	PreparedHead       string                   `json:"prepared_head,omitempty"`
	UI                 *protocol.UISession      `json:"ui_session,omitempty"`
	AuthorizationID    string                   `json:"authorization_id,omitempty"`
	ActualDirectory    string                   `json:"actual_directory,omitempty"`
	ConfigDigest       string                   `json:"config_digest,omitempty"`
	ConstitutionSource string                   `json:"constitution_source,omitempty"`
	Interaction        bool                     `json:"interaction,omitempty"`
	ExecutionMode      string                   `json:"execution_mode,omitempty"`
	WorkspaceKey       string                   `json:"workspace_key,omitempty"`
	AppVersion         string                   `json:"app_version,omitempty"`
	DaemonVersion      string                   `json:"daemon_version,omitempty"`
	ConfirmVersion     int                      `json:"confirm_version,omitempty"`
	Release            string                   `json:"release,omitempty"`
	Confirmation       *protocol.Confirmation   `json:"confirmation,omitempty"`
	Decisions          map[string]string        `json:"decisions,omitempty"`
	Opinion            string                   `json:"opinion,omitempty"`
	Planner            pgtype.UUID              `json:"planner"`
	WaitSince          int64                    `json:"wait_since,omitempty"`
	WaitSeconds        int64                    `json:"wait_seconds,omitempty"`
	ClaimRevision      int64                    `json:"claim_revision,omitempty"`
	Materials          *protocol.MaterialState  `json:"materials,omitempty"`
	General            *generalState            `json:"general,omitempty"`
	TechDocURL         string                   `json:"tech_doc_url,omitempty"`
	SourceRevision     int64                    `json:"source_revision,omitempty"`
	QuestionID         string                   `json:"question_id,omitempty"`
	FeishuQuestion     bool                     `json:"feishu_question,omitempty"`
	MaterialAttempt    string                   `json:"material_attempt,omitempty"`
	Question           string                   `json:"question,omitempty"`
	Answer             string                   `json:"answer,omitempty"`
	Manual             *manualSession           `json:"manual,omitempty"`
	Review             *protocol.ReviewReceipt  `json:"review,omitempty"`
	Blocks             int                      `json:"blocks,omitempty"`
	ReviewHistory      []protocol.ReviewReceipt `json:"reviews,omitempty"`
	RecoverWrites      bool                     `json:"recover_writes,omitempty"`
	Agent              pgtype.UUID              `json:"agent"`
	Diff               string                   `json:"diff,omitempty"`
	OldRun             string                   `json:"old_run,omitempty"`
	Choice             string                   `json:"choice,omitempty"`
	OldIssue           string                   `json:"old_issue,omitempty"`
	Commit             string                   `json:"commit,omitempty"`

	AcceptanceResult string `json:"acceptance_result"`

	Squad          pgtype.UUID `json:"squad"`
	RoleKey        string      `json:"role_key"`
	LastDirectTask pgtype.UUID `json:"last_direct_task"`
	Previous       string      `json:"previous_phase"`

	CandidateTree string `json:"candidate_tree"`
	Head          string `json:"head"`

	Acceptance string                   `json:"acceptance"`
	Approval   *protocol.DemandApproval `json:"approval,omitempty"`

	Entry string `json:"entry"`
}

func (d *demandRecord) view() (json.RawMessage, error) {
	copy := *d
	copy.State.Approval = nil
	if m := copy.State.Manual; m != nil && m.Stage == "report" {
		v := *m
		v.AvailableActions = d.reportActions()
		copy.State.Manual = &v
	}
	copy.State.Answer = ""
	copy.State.Opinion = ""
	if g := copy.State.General; g != nil {
		v := *g
		v.Pending = nil
		v.DecisionID = ""
		copy.State.General = &v
	}

	return json.Marshal(copy)
}

func demandRead(ctx context.Context, tx pgx.Tx, ws, id pgtype.UUID, byIssue, lock bool) (*demandRecord, error) {
	stmt := "SELECT to_jsonb(d) FROM demand_workspace d WHERE workspace_id=$1 AND id=$2"
	if byIssue {
		stmt = "SELECT to_jsonb(d) FROM demand_workspace d WHERE workspace_id=$1 AND issue_id=$2 ORDER BY (status <> 'released') DESC, created_at DESC,id DESC LIMIT 1"
	}
	if lock {
		stmt += " FOR NO KEY UPDATE"
	}
	var d demandRecord
	if err := tx.QueryRow(ctx, stmt, ws, id).Scan(&d); err != nil {
		return nil, err
	}
	return &d, nil
}

func (d *demandRecord) save(ctx context.Context, tx pgx.Tx) error {
	if err := d.seal(ctx, tx); err != nil {
		return err
	}
	err := tx.QueryRow(ctx, `UPDATE demand_workspace SET revision=revision+1,updated_at=now(),base_sha=$4,run_id=$5,feature_rel=$6,phase=$7,owner=$8,status=$9,active_task_id=$10,lease_epoch=$11,heartbeat=now(),blocked_reason=$12,resume_status=$13,round=$14,attempt=$15,state=$16,remote=$17 WHERE workspace_id=$1 AND id=$2 AND revision=$3 RETURNING revision`, d.WorkspaceID, d.ID, d.Revision, d.BaseSHA, d.RunID, d.FeatureRel, d.Phase, d.Owner, d.Status, d.TaskID, d.Epoch, d.BlockedReason, d.ResumeStatus, d.Round, d.Attempt, d.State, d.Remote).Scan(&d.Revision)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrDemandConflict
	}
	if err == nil && d.Status == "blocked" {
		// Preserve the exact step identity at the transition, before projection
		// freezes the snapshot. Older events without it remain unclassified.
		_, err = tx.Exec(ctx, `UPDATE task_metric_event SET data=data||jsonb_build_object('round',$4::integer,'id',$5::uuid)
 WHERE workspace_id=$1 AND issue_id=$2 AND source_kind='demand' AND source_event_id=$3
 AND kind='demand' AND current_setting('multica.metrics', true)='on'`, d.WorkspaceID, d.IssueID, fmt.Sprintf("%s:%d", d.ID.String(), d.Revision), d.Round, d.TaskID)
	}
	if err == nil && (d.WorkflowVersion == "direct" || d.WorkflowVersion == generalVersion) {
		if d.State.AuthorizationID != "" {
			_, err = tx.Exec(ctx, `UPDATE development_request SET stage=$3,reason=$4,active=$3<>'released',revision=revision+1 WHERE workspace_id=$1 AND demand_id=$2 AND active`, d.WorkspaceID, d.ID, d.Status, d.BlockedReason)
			if err != nil {
				return err
			}
		}
		if err = d.syncStep(ctx, tx); err != nil {
			return err
		}
		return d.projectStatus(ctx, tx)
	}
	return err
}

func (s *TaskService) GetDemand(ctx context.Context, ws, issue pgtype.UUID, viewer ...pgtype.UUID) (json.RawMessage, error) {
	if s.TxStarter == nil || os.Getenv("MULTICA_LOCAL_MODE") != "1" {
		return nil, ErrDemandForbidden
	}
	tx, err := s.TxStarter.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	d, err := demandRead(ctx, tx, ws, issue, true, true)
	if len(viewer) > 0 && (errors.Is(err, pgx.ErrNoRows) || err == nil && d.Status == "released") {
		if pending, e := pendingDevelopment(ctx, tx, ws, issue, viewer[0]); !errors.Is(e, pgx.ErrNoRows) {
			return pending, e
		}
	}
	if err != nil {
		return nil, err
	}
	if d.WorkflowVersion == "direct" {
		var result *protocol.PreparationResult
		e := tx.QueryRow(ctx, `SELECT binding->'result' FROM development_request WHERE workspace_id=$1 AND demand_id=$2`, ws, d.ID).Scan(&result)
		if e == nil {
			d.Preparation = result
		} else if !errors.Is(e, pgx.ErrNoRows) {
			return nil, e
		}
	}
	// Older confirmation cards collapsed known daemon errors into a generic
	// code. Recover only allowlisted reasons, without rewriting the receipt.
	if d.WorkflowVersion == "direct" && d.Status == "blocked" && d.BlockedReason == "execution_failed" && d.State.LastDirectTask.Valid && len(viewer) > 0 && viewer[0] == d.ActorID {
		task, err := db.New(tx).GetAgentTask(ctx, d.State.LastDirectTask)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return nil, err
		}
		if task.IssueID == issue && task.Status == "failed" {
			d.BlockedReason = confirmationReason(task.Error.String)
		}
	}
	// A lost daemon reply may leave a finished task attached. A retry
	// rechecks the approved commit against the actual local history.
	if d.WorkflowVersion == "direct" && d.TaskID.Valid {
		task, e := db.New(tx).GetAgentTask(ctx, d.TaskID)
		if e != nil {
			return nil, e
		}
		if d.confirmationStage() {
			d.ReceiptPending = task.CompletedAt.Valid
		} else if task.CompletedAt.Valid {
			if e = d.blockMissingReceipt(ctx, tx); e != nil {
				return nil, e
			}
			d.TaskID = pgtype.UUID{}
			if e = d.save(ctx, tx); e != nil {
				return nil, e
			}
			if e = tx.Commit(ctx); e != nil {
				return nil, e
			}
		}
	}
	if len(viewer) > 0 && d.confirmationStage() {
		permitted := viewer[0] == d.ActorID && d.Status == "awaiting_user" && !d.TaskID.Valid
		d.CanAnswer = &permitted
		if viewer[0] != d.ActorID {
			d.AccessReason = "initiator_only"
		}
		if permitted && d.State.QuestionID != "" {
			err = tx.QueryRow(ctx, `SELECT COALESCE((SELECT CASE WHEN comment_id IS NOT NULL AND due_at IS NULL THEN 'sent' WHEN due_at IS NULL THEN 'cancelled' WHEN attempts>0 THEN 'retrying' ELSE 'pending' END FROM confirmation_notice WHERE workspace_id=$1 AND demand_id=$2 AND run_id=$3 AND question_id=$4::text::uuid),'unknown')`, ws, d.ID, d.RunID, d.State.QuestionID).Scan(&d.NotificationStatus)
			if err != nil {
				return nil, err
			}
		}
	}
	if len(viewer) > 0 && viewer[0] != d.ActorID && d.WorkflowVersion == "direct" {
		d.State = demandState{ConfirmVersion: d.State.ConfirmVersion}
	}
	return d.view()
}

func validDemandRef(ref string) bool {
	if !demandRef.MatchString(ref) || strings.Contains(ref, "..") || strings.HasSuffix(ref, ".") {
		return false
	}
	for _, part := range strings.Split(ref, "/") {
		if part == "" || strings.HasPrefix(part, ".") || strings.HasSuffix(part, ".lock") {
			return false
		}
	}
	return true
}

func (s *TaskService) ChangeDemand(ctx context.Context, issue db.Issue, actor pgtype.UUID, op string, req DemandRequest) (json.RawMessage, error) {
	if os.Getenv("MULTICA_LOCAL_MODE") != "1" || !actor.Valid || s.TxStarter == nil {
		return nil, ErrDemandForbidden
	}
	if strings.TrimSpace(req.RequestID) == "" || len(req.RequestID) > 128 {
		return nil, ErrDemandInvalid
	}
	if req.Entry == "" || req.Entry == "direct" || req.Entry == "general" {
		if m, e := s.Queries.GetMemberByUserAndWorkspace(ctx, db.GetMemberByUserAndWorkspaceParams{WorkspaceID: issue.WorkspaceID, UserID: actor}); e != nil || m.Role == "guest" {
			return nil, ErrDemandForbidden
		}
		if req.Entry == "general" {
			return s.changeGeneral(ctx, issue, actor, op, req)
		}
		return s.changeDirect(ctx, issue, actor, op, req)
	}
	return nil, ErrDemandInvalid
}
