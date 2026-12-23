package handler

import (
	"encoding/json"
	"github.com/multica-ai/multica/server/pkg/protocol"
	"testing"
)

func TestPreparationProjection(t *testing.T) {
	raw := json.RawMessage(`{"phase":"preparation","status":"ready","preparation":{"actual_directory":"/fixture","actual_branch":"feature/a"}}`)
	if string(demandClientView(raw, "")) != string(raw) {
		t.Fatal("preparation hidden before first assignment")
	}
}

func TestInteractionClientProjection(t *testing.T) {
	raw := json.RawMessage(`{"revision":7,"status":"verifying","state":{"interaction":true,"manual":{"stage":"path"}}}`)
	var legacy struct {
		Revision int
		Status   string
		Blocked  string `json:"blocked_reason"`
		State    struct {
			Manual  any
			Upgrade bool `json:"upgrade_required"`
		}
	}
	if err := json.Unmarshal(demandClientView(raw, ""), &legacy); err != nil || legacy.Revision != 7 || legacy.Status != "blocked" || legacy.Blocked == "" || !legacy.State.Upgrade || legacy.State.Manual != nil {
		t.Fatal(legacy, err)
	}
	if string(demandClientView(raw, protocol.InteractionCapability)) != string(raw) {
		t.Fatal("changed new view")
	}
	old := json.RawMessage(`{"state":{"manual":{"stage":"path"}}}`)
	if string(demandClientView(old, "")) != string(old) {
		t.Fatal("changed old run")
	}
}
