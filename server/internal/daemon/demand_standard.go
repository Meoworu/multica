//go:build !demandpreview

package daemon

var previewDemandMember demandMember

func demandPreviewEnabled(string) bool          { return false }
func demandCapabilities(base []string) []string { return base }
