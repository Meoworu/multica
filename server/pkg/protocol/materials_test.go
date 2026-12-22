package protocol

import (
	"encoding/json"
	"testing"
)

func TestMaterialExecutionVersion(t *testing.T) {
	for _, tc := range []struct {
		name    string
		context DemandContext
		valid   bool
	}{
		{"legacy", DemandContext{Version: DemandVersion}, true},
		{"legacy-general", DemandContext{Version: DemandVersion, General: true}, true},
		{"new", DemandContext{Version: MaterialsInputVersion, Direct: true, Materials: &MaterialState{Version: MaterialsInputVersion}}, true},
		{"ignored-new-field", DemandContext{Version: DemandVersion, Materials: &MaterialState{Version: MaterialsInputVersion}}, false},
		{"missing-input", DemandContext{Version: MaterialsInputVersion, Direct: true}, false},
		{"unknown-version", DemandContext{Version: 99}, false},
		{"unknown-input", DemandContext{Version: MaterialsInputVersion, Direct: true, Materials: &MaterialState{Version: 99}}, false},
		{"general-does-not-review", DemandContext{Version: MaterialsInputVersion, General: true, Materials: &MaterialState{Version: MaterialsInputVersion}}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.context.ValidExecutionVersion() != tc.valid {
				t.Fatal(tc.context)
			}
		})
	}
}

func TestLegacyMaterialStateRemainsAbsent(t *testing.T) {
	var c DemandContext
	if err := json.Unmarshal([]byte(`{"version":1,"direct":true}`), &c); err != nil {
		t.Fatal(err)
	}
	if c.Materials != nil || !c.ValidExecutionVersion() {
		t.Fatal(c)
	}
	data, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		t.Fatal(err)
	}
	if _, ok := fields["materials"]; ok {
		t.Fatal("legacy context gained materials")
	}
}
