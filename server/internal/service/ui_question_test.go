package service

import (
	"github.com/multica-ai/multica/server/pkg/protocol"
	"testing"
)

func TestUIActionScope(t *testing.T) {
	u := &protocol.UISession{ID: "session", Round: 2, Candidate: "tree", Prompt: &protocol.UIPrompt{Step: "selection", Actions: []string{"select"}, Cases: map[string]string{"a": "first", "b": "second"}}}
	a := protocol.UIAction{Session: "session", Round: 2, Step: "selection", Action: "select", Cases: []string{"b"}, ReplyID: "r"}
	if !validUIAction(u, a) {
		t.Fatal("selection rejected")
	}
	for _, bad := range [][]string{nil, {"b", "b"}, {"outside"}} {
		a.Cases = bad
		if validUIAction(u, a) {
			t.Fatal("invalid selection")
		}
	}
	a.Cases = []string{"a"}
	a.Round = 1
	if validUIAction(u, a) {
		t.Fatal("stale round")
	}
	a.Round = 2
	a.Action = "confirm_local"
	if validUIAction(u, a) {
		t.Fatal("approval via UI")
	}
}
