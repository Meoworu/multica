// Package resourcetest builds isolated v1 releases without a Git checkout.
package resourcetest

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strings"
)

const Script = "skills/sample/scripts/run.js"

type Variant int

const (
	Single Variant = iota
	Multi
	ScriptUpdate
	BadDigest
	ConflictingUpdate
	DescriptionUpdate
	SkillOnly
	RolesOnly
)

type Release struct {
	Manifest []byte
	Files    map[string][]byte
}

func Build(v Variant) Release {
	files := map[string][]byte{
		"skills/sample/SKILL.md": []byte("---\nname: sample\ndescription: Check a local fixture\n---\nRead the input.\n"),
		"agents.json":            []byte(`[{"key":"reader","name":"Reader","instructions":"Read the fixture.","skills":["sample"]}]`),
		"squads.json":            []byte(`[{"key":"team","name":"Team","leader_key":"reader","members":[{"agent_key":"reader","role":"Reader"}],"handoff_mode":"leader","instructions":"Read.","workflow":"sample"}]`),
		"workflows/sample.json":  []byte(`{"workflow":"sample","version":"1","preparation":["Reader"]}`),
	}
	if v != Single {
		files[Script] = []byte("require('./lib/check.js')\n")
		files["skills/sample/scripts/lib/check.js"] = []byte("// dependency\r\n")
		files["skills/sample/templates/input.md"] = []byte("# Input\n")
		files["skills/sample/references/read me.md"] = []byte("Example\n")
	}
	switch v {
	case ScriptUpdate, BadDigest:
		files[Script] = append(files[Script], []byte("// B\n")...)
	case DescriptionUpdate:
		files["skills/sample/SKILL.md"] = []byte("---\nname: sample\ndescription: New description\n---\nRead the input.\n")
	case SkillOnly:
		delete(files, "agents.json")
		delete(files, "squads.json")
		delete(files, "workflows/sample.json")
	case RolesOnly:
		for path := range files {
			if strings.HasPrefix(path, "skills/") {
				delete(files, path)
			}
		}
		files["agents.json"] = []byte(`[{"key":"reader","name":"Reader","instructions":"Read the fixture.","skills":[]}]`)
	case ConflictingUpdate:
		files[Script] = append(files[Script], []byte("// independent edit\n")...)
	}
	hashes := map[string]string{}
	for k, b := range files {
		hashes[k] = fmt.Sprintf("%x", sha256.Sum256(b))
	}
	if v == BadDigest {
		hashes[Script] = fmt.Sprintf("%064d", 0)
	}
	raw, err := json.Marshal(map[string]any{"schemaVersion": 1, "qspecVersion": "1", "flashVersion": "1", "script": "sh", "files": hashes})
	if err != nil {
		panic(err)
	}
	return Release{raw, files}
}
