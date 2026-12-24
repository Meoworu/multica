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
	Analysis
	Alternate
	MissingMember
	DuplicateName
	AddedStep
	UnknownStatus
	Plain
	UnsafePath
	AnalysisBadDigest
	RenamedRole
	ConflictingCategory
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
		"workflows/sample.json":  []byte(`{"workflow":"sample","version":"1","name":"Sample","steps":[{"status_key":"todo","handler":{"type":"agent","name":"Reader"}},{"status_key":"done"},{"status_key":"cancelled"}]}`),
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
	if v >= Analysis {
		delete(files, "workflows/sample.json")
		files["agents.json"] = []byte(`[{"key":"analyst","name":"分析员","instructions":"分析","skills":["sample"]},{"key":"review","name":"复核员","instructions":"复核","skills":["sample"]},{"key":"deliver","name":"交付员","instructions":"交付","skills":["sample"]}]`)
		squad := `[{"key":"analysis","name":"分析组","leader_key":"analyst","handoff_mode":"leader","members":[{"agent_key":"analyst","role":"分析"},{"agent_key":"review","role":"复核"},{"agent_key":"deliver","role":"交付"}],"workflow":"analysis-demo"}]`
		workflow := `
{
  "workflow": "analysis-demo",
  "version": "1",
  "name": "数据分析演示",
  "steps": [
    {"status_key":"todo","handler":{"type":"agent","name":"分析员"},"instructions":"给出数据来源和分析结论。","next_status_key":"in_review"},
    {"status_key":"in_review","handler":{"type":"agent","name":"复核员"},"instructions":"复核口径，需要修改时退回。","next_status_key":"deliver","back_status_key":"todo"},
    {"status_key":"deliver","new_status":{"name":"分析交付","category":"started"},"handler":{"type":"agent","name":"交付员"},"instructions":"将结果交付至原任务。","next_status_key":"done"},
    {"status_key":"done"},
    {"status_key":"cancelled"}
  ]
}
`
		switch v {
		case RenamedRole:
			files["agents.json"] = []byte(strings.ReplaceAll(string(files["agents.json"]), "分析员", "研究员"))
			workflow = strings.ReplaceAll(workflow, "分析员", "研究员")
		case ConflictingCategory:
			workflow = strings.Replace(workflow, `"category":"started"`, `"category":"unstarted"`, 1)
		case Alternate:
			workflow = strings.ReplaceAll(workflow, "分析交付", "汇总交付")
			files[Script] = []byte("// alternate source")
		case MissingMember:
			squad = strings.ReplaceAll(squad, `,{"agent_key":"review","role":"复核"}`, "")
		case DuplicateName:
			files["agents.json"] = []byte(strings.ReplaceAll(string(files["agents.json"]), "复核员", "分析员"))
		case AddedStep:
			workflow = strings.Replace(workflow, `"version": "1"`, `"version": "2"`, 1)
			workflow = strings.Replace(workflow, `"next_status_key":"done"}`, `"next_status_key":"check"},{"status_key":"check","new_status":{"name":"确认交付","category":"started"},"handler":{"type":"agent","name":"复核员"},"next_status_key":"done"}`, 1)
		case UnknownStatus:
			workflow = strings.Replace(workflow, `"next_status_key":"done"`, `"next_status_key":"unknown"`, 1)
		case Plain:
			squad = strings.ReplaceAll(squad, `,"workflow":"analysis-demo"`, "")
		case UnsafePath:
			files["skills/sample/../escape"] = []byte("x")
		}
		files["squads.json"] = []byte(squad)
		if v != Plain {
			files["workflows/analysis-demo.json"] = []byte(workflow)
		}
	}
	return seal(files, v)
}

func WithLimits(limits map[string]any) Release {
	files := Build(Analysis).Files
	var agents []map[string]any
	if err := json.Unmarshal(files["agents.json"], &agents); err != nil {
		panic(err)
	}
	for _, agent := range agents {
		if value, ok := limits[agent["key"].(string)]; ok {
			agent["max_concurrent_tasks"] = value
		}
	}
	raw, err := json.Marshal(agents)
	if err != nil {
		panic(err)
	}
	files["agents.json"] = raw
	return seal(files, Analysis)
}

func seal(files map[string][]byte, v Variant) Release {
	hashes := map[string]string{}
	for k, b := range files {
		hashes[k] = fmt.Sprintf("%x", sha256.Sum256(b))
	}
	if v == BadDigest || v == AnalysisBadDigest {
		hashes[Script] = fmt.Sprintf("%064d", 0)
	}
	raw, err := json.Marshal(map[string]any{"schemaVersion": 1, "qspecVersion": "1", "flashVersion": "1", "script": "sh", "files": hashes})
	if err != nil {
		panic(err)
	}
	return Release{raw, files}
}
