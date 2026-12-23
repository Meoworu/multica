package protocol

// MaterialsInputVersion is independent of the resource package manifest version.
const MaterialsInputVersion = 2
const InteractionCapability = "frontend_interaction_v1"
const MaterialsCapability = "materials_confirmation_v2"

// ValidExecutionVersion prevents legacy execution from ignoring new input.
func (c *DemandContext) ValidExecutionVersion() bool {
	if c == nil {
		return false
	}
	if c.PreparedAgent {
		return c.Direct && !c.General && c.Interaction && c.Command == DemandExecute && c.Version == DemandVersion && c.Materials == nil && c.PreparedHead != "" && c.RunID != "" && c.RunID == c.WorkspaceKey && (c.ExecutionMode == "in_place" || c.ExecutionMode == "worktree")
	}
	if c.Interaction && (c.Materials == nil || c.RunID == "" || c.WorkspaceKey != c.RunID || c.ExecutionMode != "in_place" && c.ExecutionMode != "worktree") {
		return false
	}
	if c.Materials == nil {
		return c.Version == DemandVersion
	}
	return c.Direct && !c.General && c.Version == MaterialsInputVersion && c.Materials.Version == MaterialsInputVersion
}

// MaterialSource distinguishes a task identifier from a supplied design source.
type MaterialSource struct {
	ID        string `json:"id"`
	Type      string `json:"type"`
	URL       string `json:"url"`
	SourcePMO string `json:"source_pmo,omitempty"`
	FigmaKey  string `json:"figma_key,omitempty"`
}

type MaterialInput struct {
	Interaction     bool             `json:"interaction,omitempty"`
	RetryUI         bool             `json:"retry_ui,omitempty"`
	TaskID          string           `json:"task_id"`
	RunID           string           `json:"run_id"`
	PMO             string           `json:"pmo"`
	SquadKind       string           `json:"squad_kind"`
	RequirementText string           `json:"requirement_text"`
	Sources         []MaterialSource `json:"sources"`
	SourceRevision  int64            `json:"source_revision"`
}

// MaterialItem records acquisition facts; approval never changes its status.
type MaterialItem struct {
	AcquisitionState string `json:"acquisition_state,omitempty"`
	SourceID         string `json:"source_id"`
	Type             string `json:"type"`
	Source           string `json:"source"`
	Status           string `json:"status"`
	Path             string `json:"path,omitempty"`
	SHA256           string `json:"sha256,omitempty"`
	Reason           string `json:"reason,omitempty"`
}

type RequirementBasis struct {
	Version         int            `json:"version"`
	TaskID          string         `json:"task_id"`
	RunID           string         `json:"run_id"`
	PMO             string         `json:"pmo"`
	SourceRevision  int64          `json:"source_revision"`
	Revision        string         `json:"revision"`
	Materials       []MaterialItem `json:"materials"`
	Missing         []MaterialItem `json:"missing"`
	RequirementText string         `json:"requirement_text"`
	BasisDigest     string         `json:"basis_digest"`
	HasBasis        bool           `json:"has_basis"`
}

// MaterialQuestion may precede material acquisition. Only review has a digest.
func (b RequirementBasis) HasUI() bool {
	for _, item := range b.Materials {
		if item.Type == "ui" {
			return true
		}
	}
	return false
}
func (b RequirementBasis) CanRetryUI() bool {
	for _, item := range b.Missing {
		if item.Type == "ui" && (item.AcquisitionState == "empty" || item.AcquisitionState == "lookup-error") {
			return true
		}
	}
	return false
}

type MaterialQuestion struct {
	Kind             string   `json:"kind"`
	QuestionID       string   `json:"question_id"`
	TaskID           string   `json:"task_id"`
	RunID            string   `json:"run_id"`
	SourceRevision   int64    `json:"source_revision"`
	BasisDigest      string   `json:"basis_digest,omitempty"`
	AvailableActions []string `json:"available_actions"`
	Display          string   `json:"display"`
}

// MaterialApproval is issued by the service, never by the agent workspace.
type MaterialApproval struct {
	UIDisposition  string `json:"ui_disposition,omitempty"`
	DecisionID     string `json:"decision_id"`
	QuestionID     string `json:"question_id"`
	ActorID        string `json:"actor_id"`
	ConfirmedAt    string `json:"confirmed_at"`
	TaskID         string `json:"task_id"`
	RunID          string `json:"run_id"`
	SourceRevision int64  `json:"source_revision"`
	BasisDigest    string `json:"basis_digest"`
	Decision       string `json:"decision"`
}

type MaterialWait struct {
	Reason     string   `json:"reason"`
	Message    string   `json:"message"`
	Actions    []string `json:"actions"`
	TaskID     string   `json:"task_id"`
	QuestionID string   `json:"question_id"`
	Revision   int64    `json:"revision"`
}

// MaterialRecovery identifies a single cleanup; recollection must not clean again.
type MaterialRecovery struct {
	ReleasedRunIDs []string `json:"released_run_ids,omitempty"`
	OperationID    string   `json:"operation_id"`
	TaskID         string   `json:"task_id"`
	SourcePath     string   `json:"source_path"`
	SafetyCheck    string   `json:"safety_check"`
	Stage          string   `json:"stage"`
}

// MaterialState is persisted with the demand, separately from acquisition files.
type MaterialState struct {
	Version   int               `json:"version"`
	Input     MaterialInput     `json:"input"`
	Basis     *RequirementBasis `json:"basis,omitempty"`
	Question  *MaterialQuestion `json:"question,omitempty"`
	Approval  *MaterialApproval `json:"approval,omitempty"`
	Wait      *MaterialWait     `json:"wait,omitempty"`
	Recovery  *MaterialRecovery `json:"recovery,omitempty"`
	HandedOff bool              `json:"handed_off"`
}
