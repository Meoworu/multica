package handler

import (
	"encoding/json"
	"testing"
)

func TestWorkbenchTarget(t *testing.T) {
	raw := []byte(`{"local_target":{"id":"r","daemon_id":"d","mode":"in_place","path":"/a"}}`)
	res := []ProjectResourceData{{ID: "r", ResourceType: "local_directory", ResourceRef: json.RawMessage(`{"daemon_id":"d","execution_mode":"in_place","local_path":"/a"}`)}}
	if localTargetChanged(raw, res, "d") || !localTargetChanged(raw, nil, "d") || !localTargetChanged(raw, res, "other") {
		t.Fatal("wrong local target verdict")
	}
}

func TestLocalTargetCannotFollowLaterBinding(t *testing.T) {
	res := []ProjectResourceData{{ID: "b", ResourceType: "local_directory", ResourceRef: json.RawMessage(`{"daemon_id":"d","local_path":"/b"}`)}}
	for _, raw := range []string{"", "{}", `{"local_target":{"none":true}}`, `{"local_target":{"id":"a","daemon_id":"d","mode":"in_place","path":"/a"}}`} {
		if !localTargetChanged([]byte(raw), res, "d") {
			t.Errorf("accepted changed folder for %s", raw)
		}
	}
	if localTargetChanged([]byte(`{"local_target":{"none":true}}`), nil, "d") || !localTargetChanged([]byte("{"), nil, "d") {
		t.Fatal("incorrect empty or corrupt snapshot verdict")
	}
}
