package protocol

// WorkflowCheckout is bound by the server to one project directory and issue
// cycle. A claim carries the resource reference, never a caller-supplied path.
type WorkflowCheckout struct {
	Project  string `json:"project_id"`
	Resource string `json:"resource_id"`
	Device   string `json:"daemon_id"`
	Branch   string `json:"branch"`
	Cycle    string `json:"cycle_id,omitempty"`
}
