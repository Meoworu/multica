package service

import (
	"encoding/json"
	"testing"
)

func TestMaterialResourceCapability(t *testing.T) {
	for _, tc := range []struct {
		raw       string
		supported bool
	}{
		{`{"key":"gflight-international-frontend"}`, false},
		{`{"key":"gflight-international-frontend","material_input_version":2}`, false},
		{`{"key":"gflight-international-frontend","required_capabilities":["materials_confirmation_v2"]}`, false},
		{`{"key":"gflight-international-frontend","material_input_version":2,"required_capabilities":["materials_confirmation_v2"]}`, true},
		{`{"key":"gflight-international-frontend","material_input_version":3,"required_capabilities":["materials_confirmation_v2"]}`, false},
		{`{"key":"other","material_input_version":2,"required_capabilities":["materials_confirmation_v2"]}`, false},
	} {
		var s ResourceSquad
		if err := json.Unmarshal([]byte(tc.raw), &s); err != nil {
			t.Fatal(err)
		}
		if s.SupportsMaterialConfirmation() != tc.supported {
			t.Fatal(tc.raw)
		}
	}
}

func TestInteractionRequiresFrontendMaterials(t *testing.T) {
	var s ResourceSquad
	if json.Unmarshal([]byte(`{"key":"gflight-international-frontend","material_input_version":2,"required_capabilities":["materials_confirmation_v2","frontend_interaction_v1"]}`), &s) != nil || !s.SupportsInteraction() {
		t.Fatal("missing interaction")
	}
	s.Key = "general"
	if s.SupportsInteraction() {
		t.Fatal("general")
	}
}
