package daemon

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// Optional producer/consumer test. Run only on an explicitly selected
// locally generated pack, with a local PRD and all HTTP requests disabled.
func TestDemandOfflineIntake(t *testing.T) {
	pack := os.Getenv("MULTICA_TEST_DEMAND_PACK")
	if pack == "" {
		t.Skip("requires local test pack")
	}
	script := filepath.Join(pack, "skills/gflight-speckit-fe-prepare/scripts/prepare.cjs")
	base, src, c := demandFixture(t)
	w, done, err := openDemand(t.Context(), base, src, c)
	if err != nil {
		t.Fatal(err)
	}
	defer done()
	c.Phase = "materials"
	env, err := w.memberEnv(c)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), "node", "-e", `require(process.argv[1])({local:'button',ui:'no'},async()=>{throw Error('offline')}).then(x=>{if(!x.usable)process.exitCode=2})`, script)
	cmd.Dir = w.Tree
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + base}
	for k, v := range env {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("intake: %v %s", err, out)
	}
	if err = w.reconcileRun(c); err != nil {
		t.Fatal(err)
	}
	c.Phase = "specify"
	c.RunID = w.RunID
	c.FeatureRel = w.FeatureRel
	next, err := w.memberEnv(c)
	if err != nil || next["QSPEC_MULTICA_RUN"] != w.RunID || next["QSPEC_MULTICA_FEATURE"] != filepath.Join(w.Tree, w.FeatureRel) {
		t.Fatalf("invalid handoff: %v", err)
	}
}
