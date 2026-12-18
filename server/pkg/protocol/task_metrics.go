package protocol

// TaskMetricsRequest is local-only. Credential material never crosses this boundary.
type TaskMetricsRequest struct {
	Mode      string         `json:"mode"`
	Members   []MetricMember `json:"members"`
	Reason    string         `json:"reason"`
	Token     string         `json:"token"`
	SkipUsage bool           `json:"-"`
	Page      int            `json:"page"`
	Version   string         `json:"version"`
	Target    string         `json:"target"`
	Since     int64          `json:"since"`
	Issue     string         `json:"issue"`
	Lease     string         `json:"lease"`
	Revision  int64          `json:"revision"`
	Result    string         `json:"result"`
	Record    string         `json:"record"`
	PMOBase   string         `json:"pmoBase"`
	Developer string         `json:"developer"`
	Digest    string         `json:"digest"`
}

type MetricMember struct {
	Issue    string `json:"issue"`
	Revision int64  `json:"revision"`
}
