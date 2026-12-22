package protocol

type ManualPath struct {
	Attachment   string            `json:"attachment,omitempty"`
	SourceRound  int               `json:"source_round,omitempty"`
	ID           string            `json:"id,omitempty"`
	Name         string            `json:"name,omitempty"`
	Precondition string            `json:"precondition,omitempty"`
	Steps        []string          `json:"steps,omitempty"`
	Assertions   []ManualAssertion `json:"assertions,omitempty"`
}

type ManualAssertion struct {
	AttachmentIDs []string `json:"attachment_ids,omitempty"`
	ID            string   `json:"id,omitempty"`
	Sources       []string `json:"sources,omitempty"`
	Expected      string   `json:"expected,omitempty"`
	Required      *bool    `json:"required,omitempty"`
	Depends       []string `json:"depends,omitempty"`
	Result        string   `json:"result,omitempty"`
	Actual        string   `json:"actual,omitempty"`
}

type ManualPlan struct {
	TaskID     string       `json:"task_id"`
	Paths      []ManualPath `json:"paths,omitempty"`
	SpecDigest string       `json:"spec_digest,omitempty"`
	Tree       string       `json:"tree,omitempty"`
	RunID      string       `json:"run_id,omitempty"`
}

type ReviewReceipt struct {
	DesignDigest   string          `json:"design_digest,omitempty"`
	Criteria       map[string]bool `json:"criteria,omitempty"`
	BaselineDigest string          `json:"baseline_digest,omitempty"`
	Verdict        string          `json:"verdict,omitempty"`
	Digest         string          `json:"digest,omitempty"`
	SpecDigest     string          `json:"spec_digest,omitempty"`
	TaskID         string          `json:"task_id,omitempty"`
	Tree           string          `json:"tree,omitempty"`
	Head           string          `json:"head,omitempty"`
	Impact         []string        `json:"impact,omitempty"`
	Basis          string          `json:"basis,omitempty"`
}
