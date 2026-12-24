package handler

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/pkg/protocol"
)

func TestMetricRequestRejectsInvalidPayloads(t *testing.T) {
	for _, body := range []string{`{"page":1,"worktree":"/tmp"}`, `{"command":"push"}`, `{}{}`,
		`{"mode":"one","mode":"two"}`,
	} {
		if decodeMetricRequest(httptest.NewRecorder(), httptest.NewRequest("POST", "/", strings.NewReader(body)), &protocol.TaskMetricsRequest{}) {
			t.Fatal(body)
		}
	}
}
