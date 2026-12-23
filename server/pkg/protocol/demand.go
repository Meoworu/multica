package protocol

import (
	"encoding/json"
	"github.com/multica-ai/multica/server/internal/agentquestion"
	"regexp"
)

var feishuUserPattern = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}(@[A-Za-z0-9.-]+)?$`)

// Display names with spaces and free-form replies are not account identifiers.
func ValidFeishuUser(name string) bool { return feishuUserPattern.MatchString(name) }

const (
	ConfirmationCapability = "frontend_confirmation_v1"
	DemandVersion          = 1
	GeneralCapability      = "general_v1"

	PreparedAgentCapability = "prepared_agent_v1"
	DemandExecute           = "execute"
	DemandDeliver           = "deliver"
)

// DemandContext is server issued. The daemon resolves paths from the original grant.
// DevelopmentPreparation is claimed by a local device independently of agent tasks.
type DevelopmentPreparation struct {
	ID       string          `json:"id"`
	Revision int64           `json:"revision"`
	Context  DemandContext   `json:"context"`
	Resource json.RawMessage `json:"resource"`
}

type PreparationResult struct {
	ID        string `json:"id"`
	Revision  int64  `json:"revision"`
	Directory string `json:"actual_directory"`
	Branch    string `json:"actual_branch"`
	Head      string `json:"head"`
	Reason    string `json:"reason"`
}

type Development struct {
	TechDocURL string `json:"tech_doc_url,omitempty"`
	PMO        string `json:"pmo"`
	Branch     string `json:"branch"`
}
type DemandContext struct {
	PreparedAgent      bool              `json:"prepared_agent,omitempty"`
	PreviousWorkspace  string            `json:"previous_workspace,omitempty"`
	PreparedHead       string            `json:"prepared_head,omitempty"`
	UI                 *UISession        `json:"ui_session,omitempty"`
	ConfigDigest       string            `json:"config_digest,omitempty"`
	Interaction        bool              `json:"interaction,omitempty"`
	ExecutionMode      string            `json:"execution_mode,omitempty"`
	WorkspaceKey       string            `json:"workspace_key,omitempty"`
	Opinion            string            `json:"opinion,omitempty"`
	Decisions          map[string]string `json:"decisions,omitempty"`
	ConfirmVersion     int               `json:"confirm_version,omitempty"`
	Confirmation       *Confirmation     `json:"confirmation,omitempty"`
	Materials          *MaterialState    `json:"materials,omitempty"`
	FeishuOwner        string            `json:"feishu_owner,omitempty"`
	FeishuAccountReply bool              `json:"feishu_account_reply,omitempty"`
	General            bool              `json:"general,omitempty"`
	GeneralCapability  string            `json:"general_capability,omitempty"`
	DecisionID         string            `json:"decision_id,omitempty"`
	PreviousInputs     string            `json:"previous_inputs,omitempty"`

	TechDocURL       string `json:"tech_doc_url,omitempty"`
	SourceRevision   int64  `json:"source_revision,omitempty"`
	QuestionID       string `json:"question_id,omitempty"`
	ReviewedDesign   string `json:"reviewed_design,omitempty"`
	ReviewedSpec     string `json:"reviewed_spec,omitempty"`
	ReviewedBaseline string `json:"reviewed_baseline,omitempty"`
	Answer           string `json:"answer,omitempty"`
	Feedback         string `json:"feedback,omitempty"`
	RequirementText  string `json:"requirement_text,omitempty"`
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
	AppVersion    string          `json:"-"`
	DaemonVersion string          `json:"-"`
	DemandID      string          `json:"demand_id,omitempty"`
	TaskID        string          `json:"task_id,omitempty"`
	Epoch         int64           `json:"epoch,omitempty"`
	Revision      int64           `json:"revision,omitempty"`
	Phase         string          `json:"phase,omitempty"`
	Round         int             `json:"round,omitempty"`
	Attempt       int             `json:"attempt,omitempty"`
	Outcome       string          `json:"outcome,omitempty"`
	Reason        string          `json:"reason,omitempty"`
	RunID         string          `json:"run_id,omitempty"`
	FeatureRel    string          `json:"feature_rel,omitempty"`
	BaseSHA       string          `json:"base_sha,omitempty"`
	ResultDigest  string          `json:"result_digest,omitempty"`
	Evidence      json.RawMessage `json:"evidence,omitempty"`
}

type Finding struct {
	ID         string `json:"id"`
	Level      string `json:"level"`
	Location   string `json:"location"`
	Impact     string `json:"impact"`
	Suggestion string `json:"suggestion"`
}
type Analysis struct {
	Findings       []Finding `json:"findings"`
	GateReason     string    `json:"gate_reason,omitempty"`
	GatePassed     bool      `json:"gate_passed"`
	ArtifactDigest string    `json:"artifact_digest"`
	FindingsDigest string    `json:"findings_digest,omitempty"`
}
type Confirmation struct {
	Questions      []agentquestion.Question `json:"questions,omitempty"`
	QuestionDigest string                   `json:"question_digest,omitempty"`
	Version        int                      `json:"version"`
	Kind           string                   `json:"kind"`
	Next           string                   `json:"next,omitempty"`
	QuestionID     string                   `json:"question_id,omitempty"`
	Analysis       *Analysis                `json:"analysis,omitempty"`
}
type DeliveryReceipt struct {
	Commit string `json:"commit"`
	Parent string `json:"parent"`
	Tree   string `json:"tree"`
	Report string `json:"report_digest"`
}

type DirectEvidence struct {
	Delivery           *DeliveryReceipt         `json:"delivery,omitempty"`
	UI                 *UIPrompt                `json:"ui_prompt,omitempty"`
	Questions          []agentquestion.Question `json:"questions,omitempty"`
	ActualDirectory    string                   `json:"actual_directory,omitempty"`
	ActualBranch       string                   `json:"actual_branch,omitempty"`
	ConfigDigest       string                   `json:"config_digest,omitempty"`
	ConstitutionSource string                   `json:"constitution_source,omitempty"`
	Confirmation       *Confirmation            `json:"confirmation,omitempty"`
	MaterialBasis      *RequirementBasis        `json:"material_basis,omitempty"`
	MaterialQuestion   *MaterialQuestion        `json:"material_question,omitempty"`
	MaterialWait       *MaterialWait            `json:"material_wait,omitempty"`
	FeishuAccount      bool                     `json:"feishu_account,omitempty"`
	MaterialAttempt    string                   `json:"material_attempt,omitempty"`
	Question           string                   `json:"question,omitempty"`
	Review             *ReviewReceipt           `json:"review,omitempty"`
	Plan               *ManualPlan              `json:"plan,omitempty"`
	Tree               string                   `json:"tree,omitempty"`
	Diff               string                   `json:"diff,omitempty"`
	Commit             string                   `json:"commit,omitempty"`
	OldIssue           string                   `json:"old_issue,omitempty"`
	OldRun             string                   `json:"old_run,omitempty"`
}

type GeneralDocs struct {
	Spec string `json:"spec"`
	Plan string `json:"plan"`
}
type GeneralEvidence struct {
	Docs       GeneralDocs    `json:"docs"`
	DiffDigest string         `json:"diff_digest,omitempty"`
	DiffBytes  int            `json:"diff_bytes,omitempty"`
	Risks      string         `json:"risks,omitempty"`
	Unverified string         `json:"unverified,omitempty"`
	Tree       string         `json:"tree,omitempty"`
	Diff       string         `json:"-"`
	Inputs     string         `json:"inputs,omitempty"`
	Question   string         `json:"question,omitempty"`
	Summary    string         `json:"summary,omitempty"`
	Report     string         `json:"report,omitempty"`
	DecisionID string         `json:"decision_id,omitempty"`
	Items      []GeneralItem  `json:"items,omitempty"`
	Review     *ReviewReceipt `json:"review,omitempty"`
	Isolated   bool           `json:"isolated,omitempty"`
}

type GeneralItem struct {
	ID       string `json:"id,omitempty"`
	Task     string `json:"task,omitempty"`
	Result   string `json:"result,omitempty"`
	Evidence string `json:"evidence,omitempty"`
}

const IssueQuestionCapability = "issue_question_v1"

type QuestionPage struct {
	Items           []QuestionCard `json:"items"`
	ActionableCount int            `json:"actionable_count"`
	Before          string         `json:"before,omitempty"`
}
type QuestionCard struct {
	Attempt         int                `json:"attempt,omitempty"`
	AuthorizationID string             `json:"authorization_id,omitempty"`
	SubjectRevision int64              `json:"subject_revision"`
	ID              string             `json:"id"`
	Version         int32              `json:"version"`
	Kind            string             `json:"kind"`
	CommentID       string             `json:"comment_id,omitempty"`
	QuestionID      string             `json:"question_id"`
	RunID           string             `json:"run_id,omitempty"`
	Status          string             `json:"status"`
	Delivery        string             `json:"delivery"`
	Snapshot        json.RawMessage    `json:"snapshot,omitempty"`
	CanAnswer       bool               `json:"can_answer"`
	AllowedActions  []string           `json:"allowed_actions"`
	RetryActions    []string           `json:"retry_actions"`
	Reply           *QuestionReply     `json:"reply,omitempty"`
	Execution       *QuestionExecution `json:"execution,omitempty"`
	SuccessorID     string             `json:"successor_id,omitempty"`
}
type QuestionReply struct {
	ID       string          `json:"reply_id"`
	Actor    string          `json:"actor_id"`
	Created  string          `json:"created_at"`
	Snapshot json.RawMessage `json:"snapshot"`
}
type QuestionExecution struct {
	Agent   string `json:"target_agent"`
	Status  string `json:"status"`
	Reason  string `json:"reason"`
	Attempt int32  `json:"attempt"`
	Step    string `json:"step"`
}
type QuestionRetry struct {
	Step      string `json:"step"`
	RequestID string `json:"request_id"`
	Attempt   int32  `json:"attempt"`
}

type UISession struct {
	Independent bool      `json:"independent,omitempty"`
	ID          string    `json:"session_id"`
	Source      string    `json:"source_task,omitempty"`
	Candidate   string    `json:"candidate"`
	Round       int       `json:"round"`
	Prompt      *UIPrompt `json:"prompt,omitempty"`
	Action      *UIAction `json:"action,omitempty"`
}
type UIPrompt struct {
	ID      string            `json:"id"`
	Step    string            `json:"step"`
	Device  string            `json:"device"`
	Scope   string            `json:"scope"`
	Lines   []string          `json:"lines"`
	Actions []string          `json:"actions"`
	Cases   map[string]string `json:"cases,omitempty"`
	Report  string            `json:"report_digest,omitempty"`
}
type UIAction struct {
	Session  string   `json:"session_id"`
	Round    int      `json:"round"`
	Step     string   `json:"step"`
	Revision int64    `json:"revision"`
	ReplyID  string   `json:"reply_id"`
	Action   string   `json:"action"`
	Cases    []string `json:"case_ids,omitempty"`
	Report   string   `json:"report_digest,omitempty"`
}

// QuestionEnvelope is scoped to a single task and its private terminal report.
// No authentication data or arbitrary request fields cross the process boundary.
type QuestionEnvelope struct {
	Task, Issue, Parent, Key string
	Payload                  agentquestion.Payload
}
