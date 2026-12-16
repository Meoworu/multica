package daemon

import (
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/daemon/execenv"
)

func TestSubscriptionContext(t *testing.T) {
	work := filepath.Join(t.TempDir(), "selected project")
	dir := filepath.Join(t.TempDir(), "renamed resource")
	task := Task{ID: "execution-1", IssueID: "issue-1", ProjectID: "project-1", Agent: &AgentData{Skills: []SkillData{{ID: "skill", Name: "sample", SnapshotID: "snap", Content: "Read the file."}}}}
	dirs := map[string]string{"skill": dir}
	for _, provider := range []string{"claude", "codex"} {
		task := task
		for _, resume := range []bool{false, true} {
			if resume {
				task.ID = "execution-2"
				task.PriorSessionID = "previous"
				task.TriggerAuthorType = "member"
				task.TriggerCommentID = "reply"
				task.TriggerCommentContent = "[/sample](slash://skill/skill) proceed"
			}
			prompt, invocation := buildRuntimePrompt(task, provider, dirs, withSubscriptionWorkDir(work))
			for _, s := range []string{task.IssueID, task.ProjectID, work, filepath.Join(dir, "SKILL.md"), "child process", "comment", "terminal"} {
				if !strings.Contains(prompt, s) {
					t.Errorf("missing %q in prompt: %s", s, prompt)
				}
			}
			if resume && (invocation == nil || invocation.Skills[0].Directory != dir) {
				t.Error("wrong explicit skill directory")
			}
		}
	}
}

func TestSubscriptionChildProcess(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a POSIX interpreter")
	}
	t.Setenv("TEST_INPUT", "parent")
	work := filepath.Join(t.TempDir(), "selected project")
	if err := os.Mkdir(work, 0o700); err != nil {
		t.Fatal(err)
	}
	task := Task{ID: "execution", IssueID: "issue", ProjectID: "project", Agent: &AgentData{Skills: []SkillData{{
		ID: "skill", Name: "sample", Source: "workspace", SnapshotID: "a", Content: "Read scripts/check.sh.",
		Files: []SkillFileData{{Path: "scripts/check.sh", Bytes: []byte(`set -eu
test -f .multica/daemon_task_context.json
test -f .multica/project/resources.json
test "$TEST_INPUT" = "child"
printf '%s' "$ORIGINAL_ISSUE/$PROJECT"
`)}},
	}}}}
	env, err := execenv.Prepare(execenv.PrepareParams{
		WorkspacesRoot: filepath.Join(t.TempDir(), "Root With Spaces"), WorkspaceID: "ws", TaskID: "12345678-2222-3333-4444-555555555555", Provider: "claude", LocalWorkDir: work, AgentName: "agent",
		Task: execenv.TaskContextForEnv{IssueID: task.IssueID, ProjectID: task.ProjectID, AgentSkills: convertSkillsForEnv(task.Agent.Skills)},
	}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	defer env.Cleanup(true)
	defer execenv.CleanupSidecars(env.RootDir)
	root := env.SkillDirectories["skill"]
	prompt, _ := buildRuntimePrompt(task, "claude", env.SkillDirectories, withSubscriptionWorkDir(env.WorkDir))
	if !strings.Contains(prompt, filepath.Join(root, "SKILL.md")) || !strings.Contains(prompt, work) {
		t.Fatal("missing entry or selected directory")
	}
	cmd := exec.CommandContext(t.Context(), "/bin/sh", filepath.Join(root, "scripts", "check.sh"))
	cmd.Dir = env.WorkDir
	cmd.Env = append(os.Environ(), "TEST_INPUT=child", "ORIGINAL_ISSUE="+task.IssueID, "PROJECT="+task.ProjectID)
	if out, err := cmd.CombinedOutput(); err != nil || string(out) != "issue/project" {
		t.Fatalf("child: %v: %s", err, out)
	}
	if os.Getenv("TEST_INPUT") != "parent" {
		t.Error("child input leaked")
	}
}

func TestSubscriptionHiddenSkill(t *testing.T) {
	task := Task{IssueID: "issue", Agent: &AgentData{Skills: []SkillData{{ID: "skill", Name: "hidden", SnapshotID: "a", Content: "---\ndisable-model-invocation: true\n---\nbody"}}}}
	dir := t.TempDir()
	prompt, _ := buildRuntimePrompt(task, "claude", map[string]string{"skill": dir}, withSubscriptionWorkDir(t.TempDir()))
	if strings.Contains(prompt, dir) {
		t.Fatal("hidden skill was exposed without an explicit request")
	}
}
