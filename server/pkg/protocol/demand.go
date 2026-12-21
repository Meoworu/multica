package protocol

import "encoding/json"

const (
	DemandVersion = 1

	DemandExecute = "execute"
	DemandDeliver = "deliver"
)

// DemandContext is server issued. The daemon resolves paths from the original grant.
type Development struct {
	TechDocURL string `json:"tech_doc_url,omitempty"`
	PMO        string `json:"pmo"`
	Branch     string `json:"branch"`
}
type DemandContext struct {
	TechDocURL       string `json:"tech_doc_url,omitempty"`
	SourceRevision   int64  `json:"source_revision,omitempty"`
	QuestionID       string `json:"question_id,omitempty"`
	ReviewedDesign   string `json:"reviewed_design,omitempty"`
	ReviewedSpec     string `json:"reviewed_spec,omitempty"`
	ReviewedBaseline string `json:"reviewed_baseline,omitempty"`
	Answer           string `json:"answer,omitempty"`
	Feedback         string `json:"feedback,omitempty"`
	BlockedCount     int    `json:"blocked_count,omitempty"`
	RecoverWrites    bool   `json:"recover_writes,omitempty"`
	OldIssue         string `json:"old_issue,omitempty"`
	PreviousTree     string `json:"previous_tree,omitempty"`
	Direct           bool   `json:"direct,omitempty"`
	Choice           string `json:"choice,omitempty"`
	OldRun           string `json:"old_run,omitempty"`

	Version     int    `json:"version,omitempty"`
	Command     string `json:"command,omitempty"`
	DemandID    string `json:"demand_id,omitempty"`
	WorkspaceID string `json:"workspace_id,omitempty"`
	IssueID     string `json:"issue_id,omitempty"`
	ProjectID   string `json:"project_id,omitempty"`
	ResourceID  string `json:"resource_id,omitempty"`
	DaemonID    string `json:"daemon_id,omitempty"`
	TaskID      string `json:"task_id,omitempty"`

	PMO    string `json:"pmo,omitempty"`
	Branch string `json:"branch,omitempty"`

	BaseSHA    string `json:"base_sha,omitempty"`
	Epoch      int64  `json:"epoch,omitempty"`
	Revision   int64  `json:"revision,omitempty"`
	Phase      string `json:"phase,omitempty"`
	RoleKey    string `json:"role_key,omitempty"`
	Round      int    `json:"round,omitempty"`
	Attempt    int    `json:"attempt,omitempty"`
	RunID      string `json:"run_id,omitempty"`
	FeatureRel string `json:"feature_rel,omitempty"`

	Approval *DemandApproval `json:"approval,omitempty"`
}

type DemandApproval struct {
	DesignDigest   string `json:"design_digest,omitempty"`
	BaselineDigest string `json:"baseline_digest,omitempty"`
	ReportDigest   string `json:"report_digest,omitempty"`
	SpecDigest     string `json:"spec_digest,omitempty"`
	VerifyOnly     bool   `json:"verify_only,omitempty"`
	ActorID        string `json:"actor_id,omitempty"`
	Choice         string `json:"choice,omitempty"`
	CandidateTree  string `json:"candidate_tree,omitempty"`
	Head           string `json:"head,omitempty"`

	Acceptance string `json:"acceptance,omitempty"`
}

type DemandReport struct {
	DemandID     string          `json:"demand_id,omitempty"`
	TaskID       string          `json:"task_id,omitempty"`
	Epoch        int64           `json:"epoch,omitempty"`
	Revision     int64           `json:"revision,omitempty"`
	Phase        string          `json:"phase,omitempty"`
	Round        int             `json:"round,omitempty"`
	Attempt      int             `json:"attempt,omitempty"`
	Outcome      string          `json:"outcome,omitempty"`
	Reason       string          `json:"reason,omitempty"`
	RunID        string          `json:"run_id,omitempty"`
	FeatureRel   string          `json:"feature_rel,omitempty"`
	BaseSHA      string          `json:"base_sha,omitempty"`
	ResultDigest string          `json:"result_digest,omitempty"`
	Evidence     json.RawMessage `json:"evidence,omitempty"`
}

type DirectEvidence struct {
	MaterialAttempt string         `json:"material_attempt,omitempty"`
	Question        string         `json:"question,omitempty"`
	Review          *ReviewReceipt `json:"review,omitempty"`
	Plan            *ManualPlan    `json:"plan,omitempty"`
	Tree            string         `json:"tree,omitempty"`
	Diff            string         `json:"diff,omitempty"`
	Commit          string         `json:"commit,omitempty"`
	OldIssue        string         `json:"old_issue,omitempty"`
	OldRun          string         `json:"old_run,omitempty"`
}
