package handler

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/service"
)

func TestDemandRejectsInvalidPayloads(t *testing.T) {
	for _, body := range []string{`{"pmo":"FD-1","worktree":"/tmp"}`, `{"command":"push"}`, `{}{}`,
		`{"development":{"pmo":"FD-1","tech_doc_url":"https://example.feishu.cn/docx/a","tech_doc_url":""}}`,
	} {
		if decodeDemand(httptest.NewRecorder(), httptest.NewRequest("POST", "/", strings.NewReader(body)), &service.DemandRequest{}) {
			t.Fatal(body)
		}
	}
}
