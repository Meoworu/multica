package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/multica-ai/multica/server/pkg/protocol"
)

// Read the host configuration before preparing the agent's isolated HOME.
// Never use the project's author identity or the agent's display name.
func globalFeishuUser(ctx context.Context) string {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", "config", "--global", "user.name")
	cmd.Dir = string(filepath.Separator)
	out, err := cmd.Output()
	name := strings.TrimSpace(string(out))
	if err != nil || !protocol.ValidFeishuUser(name) || !strings.Contains(name, ".") || strings.ContainsAny(name, "@") || strings.HasSuffix(name, ".") || strings.Contains(name, "..") {
		return ""
	}
	return name
}

type feishuAccount struct {
	User string `json:"user"`
}

func (d *Daemon) materialAccount(ctx context.Context, c *protocol.DemandContext) (string, error) {
	if c.FeishuOwner == "" || c.WorkspaceID == "" || !filepath.IsAbs(d.cfg.LocalStateDir) {
		return "", errOwnership
	}
	dir := filepath.Join(d.cfg.LocalStateDir, "feishu-accounts")
	name := demandDigest([]byte(c.WorkspaceID+"\x00"+c.FeishuOwner)) + ".json"
	path := filepath.Join(dir, name)
	if c.FeishuAccountReply {
		user := strings.TrimSpace(c.Answer)
		if c.QuestionID == "" || !protocol.ValidFeishuUser(user) {
			return "", errOwnership
		}
		if err := ensureTerminalReportDir(dir); err != nil {
			return "", err
		}
		if err := writeDurableRecord(dir, name, feishuAccount{User: user}); err != nil {
			return "", err
		}
		return user, nil
	}
	if user := globalFeishuUser(ctx); user != "" {
		return user, nil
	}
	if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
		return "", nil
	} else if err != nil {
		return "", err
	}
	root, err := filepath.EvalSymlinks(d.cfg.LocalStateDir)
	if err != nil {
		return "", err
	}
	path = filepath.Join(root, "feishu-accounts", name)
	var cached feishuAccount
	if err := demandRead(path, &cached); err != nil {
		// Re-prompt on malformed content, but preserve filesystem and ownership errors.
		var syntax *json.SyntaxError
		var field *json.UnmarshalTypeError
		if errors.As(err, &syntax) || errors.As(err, &field) {
			return "", nil
		}
		return "", err
	}
	if !protocol.ValidFeishuUser(cached.User) {
		return "", nil
	}
	return cached.User, nil
}
