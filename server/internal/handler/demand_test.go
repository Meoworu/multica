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
	for _, p := range []string{"", "..", "/a", "specs/../x", "a\\b", ".env", "a/.git/HEAD", "a/node_modules/x", "keys/server.pem"} {
		if validArchivePath(p) {
			t.Fatal(p)
		}
	}
	if !validArchivePath("specs/FD-1/ui/button.png") {
		t.Fatal("valid archive path rejected")
	}
}

func TestDemandPreviewScope(t *testing.T) {
	id := resourceID()
	if demandPreview(id) {
		t.Fatal("enabled by default")
	}
	t.Setenv("MULTICA_DEMAND_WORKSPACE_ID", uuidToString(id))
	t.Setenv("MULTICA_DEMAND_PREVIEW", "1")
	t.Setenv("MULTICA_DEMAND_REPOSITORY", "test-source")
	if trustedDemandRepository(id, "test-source") != demandPreviewBuild || trustedDemandRepository(id, "other") || trustedDemandRepository(resourceID(), "test-source") {
		t.Fatal("preview not scoped")
	}
}
