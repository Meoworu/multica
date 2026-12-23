package daemon

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/multica-ai/multica/server/pkg/protocol"
)

func TestFeishuAccount(t *testing.T) {
	home := t.TempDir()
	git := filepath.Join(home, ".gitconfig")
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", home)
	t.Setenv("GIT_CONFIG_GLOBAL", git)
	cfg := Config{LocalStateDir: t.TempDir()}
	c := protocol.DemandContext{WorkspaceID: "w", FeishuOwner: "u", QuestionID: "id", Answer: "other"}
	check := func(want string) {
		t.Helper()
		d := &Daemon{cfg: cfg}
		got, err := d.materialAccount(context.Background(), &c)
		if err != nil || got != want {
			t.Fatalf("account=%q want=%q err=%v", got, want, err)
		}
	}
	check("")
	c.FeishuAccountReply = true
	c.Answer = "已授权"
	if _, err := (&Daemon{cfg: cfg}).materialAccount(context.Background(), &c); err == nil {
		t.Fatal("accepted invalid account")
	}
	c.Answer = " alice.test "
	check("alice.test")
	c.FeishuAccountReply = false
	c.Answer = ""
	check("alice.test")
	files, err := filepath.Glob(filepath.Join(cfg.LocalStateDir, "feishu-accounts", "*.json"))
	if err != nil || len(files) != 1 {
		t.Fatal(files, err)
	}
	if info, err := os.Stat(files[0]); err != nil || info.Mode().Perm() != 0600 {
		t.Fatal(info, err)
	}
	c.FeishuOwner = "other"
	check("")
	c.FeishuOwner = "u"
	c.WorkspaceID = "other"
	check("")
	c.WorkspaceID = "w"
	for _, name := range []string{"git.user", "Display Name", "zhixiang", ".wu", "wu.", "a..b", "a@example.org", "a.b@example.org"} {
		if err := os.WriteFile(git, []byte("[user]\n name = "+name+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
		if name == "git.user" {
			check(name)
		} else {
			check("alice.test")
		}
	}
	for _, raw := range []string{"{", `{"user":42}`} {
		if err := os.WriteFile(files[0], []byte(raw), 0600); err != nil {
			t.Fatal(err)
		}
		check("")
	}
	c.FeishuAccountReply = true
	c.Answer = "updated.user"
	check("updated.user")
	c.FeishuAccountReply = false
	check("updated.user")
	if err := os.Rename(files[0], files[0]+".original"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(files[0]+".original", files[0]); err != nil {
		t.Fatal(err)
	}
	if _, err := (&Daemon{cfg: cfg}).materialAccount(context.Background(), &c); err == nil {
		t.Fatal("trusted symlink")
	}
}
