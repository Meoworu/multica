package handler

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/service"
)

func TestDemandRejectsClientPaths(t *testing.T) {
	for _, body := range []string{`{"pmo":"FD-1","worktree":"/tmp"}`, `{"command":"push"}`, `{}{}`} {
		if decodeDemand(httptest.NewRecorder(), httptest.NewRequest("POST", "/", strings.NewReader(body)), &service.DemandRequest{}) {
			t.Fatal(body)
		}
	}
}
