package execenv

import (
	"strings"
	"testing"
)

func TestConfirmationBrief(t *testing.T) {
	for _, ctx := range []TaskContextForEnv{{}, {HasProjectWorkflow: true}, {HasProjectWorkflow: true, ProjectWorkflowStatusMap: true}} {
		ctx.PlatformConfirmation = true
		var b strings.Builder
		writeWorkflowIssue(&b, ctx)
		writeOutput(&b, kindIssue, ctx)
		if strings.Contains(b.String(), "multica issue comment add") || !strings.Contains(b.String(), "platform owns status") {
			t.Fatal(b.String())
		}
	}
}
