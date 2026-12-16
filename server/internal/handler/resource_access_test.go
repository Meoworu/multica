package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/middleware"
)

func TestResourceAdminGate(t *testing.T) {
	const route = "/api/local/resource-subscriptions"
	t.Setenv("MULTICA_LOCAL_MODE", "0")
	recorder := httptest.NewRecorder()
	if _, _, ok := testHandler.requireResourceAdmin(recorder, newRequest("GET", route, nil)); ok || recorder.Code != http.StatusNotFound {
		t.Fatalf("non-Local access: %d", recorder.Code)
	}
	t.Setenv("MULTICA_LOCAL_MODE", "1")
	for _, tt := range []struct {
		header, value string
		status        int
	}{
		{"X-Actor-Source", "task_token", 403},
		{"X-Actor-Source", "mcp", 403},
		{"X-Agent-ID", uuid.NewString(), 403},
		{"X-User-ID", "", 403},
		{"X-Workspace-ID", "invalid", 400},
		{"X-Workspace-ID", uuid.NewString(), 403},
	} {
		req := newRequest("POST", route, nil)
		req.Header.Set(tt.header, tt.value)
		recorder := httptest.NewRecorder()
		if _, _, ok := testHandler.requireResourceAdmin(recorder, req); ok || recorder.Code != tt.status {
			t.Fatalf("%s=%q: status %d", tt.header, tt.value, recorder.Code)
		}
	}
	req := newRequest("GET", route, nil)
	req = req.WithContext(middleware.WithPersonalAccessToken(req.Context(), middleware.PATAuth{UserID: testUserID}))
	recorder = httptest.NewRecorder()
	if _, _, ok := testHandler.requireResourceAdmin(recorder, req); ok || recorder.Code != 403 {
		t.Fatalf("PAT access: %d", recorder.Code)
	}
	for _, role := range []string{"owner", "admin", "member"} {
		ws := dbfx.Workspace(t, "Resource access", "resource-"+uuid.NewString())
		dbfx.Member(t, ws, testUserID, role)
		req := newRequest("GET", route, nil)
		req.Header.Set("X-Workspace-ID", ws)
		recorder := httptest.NewRecorder()
		gotWS, gotUser, ok := testHandler.requireResourceAdmin(recorder, req)
		if role == "member" {
			if ok || recorder.Code != 403 {
				t.Fatalf("ordinary member: %d", recorder.Code)
			}
		} else if !ok || uuidToString(gotWS) != ws || uuidToString(gotUser) != testUserID {
			t.Fatalf("%s: wrong workspace or user, status %d", role, recorder.Code)
		}
	}
}

func TestResourceErrorRedaction(t *testing.T) {
	for _, path := range []string{"../secret", "/secret", "https://secret@example.com", "file?token=secret", "a\nsecret", "skills/example/scripts/main.js"} {
		recorder := httptest.NewRecorder()
		writeResourcePathError(recorder, 422, "invalid_package", path)
		var response map[string]string
		if err := json.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
			t.Fatal(err)
		}
		if recorder.Code != 422 || response["code"] != "invalid_package" || response["error"] == "" || response["recovery"] == "" || strings.Contains(recorder.Body.String(), "secret") {
			t.Fatalf("unexpected error: %s", recorder.Body)
		}
		if strings.HasPrefix(path, "skills/") && response["path"] != path {
			t.Errorf("missing valid path: %s", recorder.Body)
		}
	}
}
