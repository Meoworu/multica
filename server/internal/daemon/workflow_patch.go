package daemon

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"
)

// workflowPatch is a daemon-owned view of two immutable Git objects. Never
// expose the temporary file name or use an agent-supplied path to read it.
type workflowPatch struct {
	file   *os.File
	Size   int64
	Binary bool
}

func openWorkflowPatch(ctx context.Context, root, base, tree string) (*workflowPatch, error) {
	if !cleanCheckoutPath(root) || !gitObjectID.MatchString(base) || !gitObjectID.MatchString(tree) {
		return nil, errCandidate
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	f, err := os.CreateTemp("", "multica-review-*")
	if err != nil {
		return nil, err
	}
	p := &workflowPatch{file: f}
	ready := false
	defer func() {
		if !ready {
			p.Close()
		}
	}()
	cmd := checkoutGitCommand(ctx, root, nil, "diff", "--no-ext-diff", "--no-textconv", "--no-color", "--full-index", base, tree, "--")
	cmd.Env = append(cmd.Env, "LC_ALL=C")
	cmd.Stdout = f
	if err = cmd.Run(); err != nil {
		return nil, err
	}
	if p.Size, err = f.Seek(0, io.SeekCurrent); err != nil {
		return nil, err
	}
	reader := bufio.NewReader(io.NewSectionReader(f, 0, p.Size))
	start := true
	for {
		line, err := reader.ReadSlice('\n')
		if start && bytes.HasPrefix(line, []byte("Binary files ")) {
			p.Binary = true
			break
		}
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil && !errors.Is(err, bufio.ErrBufferFull) {
			return nil, err
		}
		start = err == nil
	}
	ready = true
	return p, nil
}

func (p *workflowPatch) ReadChunk(offset int64) ([]byte, error) {
	if offset < 0 || offset >= p.Size {
		return nil, io.EOF
	}
	b := make([]byte, min(p.Size-offset, 512<<10))
	if _, err := p.file.ReadAt(b, offset); err != nil {
		return nil, io.ErrUnexpectedEOF
	}
	return b, nil
}
func (p *workflowPatch) Close() error {
	return errors.Join(p.file.Close(), os.Remove(p.file.Name()))
}

// Keep the existing transport bound. A reference is never a partial diff.
// Recreate it from the same objects on the reviewing device before use.
const localPatchPrefix = "Local Git patch (content omitted from transport): "

func (p *workflowPatch) transport() (string, error) {
	if p.Size == 0 {
		return "", nil
	}
	if p.Size <= 512<<10 && !p.Binary {
		b, err := p.ReadChunk(0)
		if err != nil {
			return "", err
		}
		if utf8.Valid(b) {
			return strings.TrimSuffix(string(b), "\n"), nil
		}
	}
	h := sha256.New()
	if _, err := io.CopyN(h, io.NewSectionReader(p.file, 0, p.Size), p.Size); err != nil {
		return "", err
	}
	return fmt.Sprintf("%s%d bytes, sha256=%x, binary files omitted by Git=%t", localPatchPrefix, p.Size, h.Sum(nil), p.Binary), nil
}

func (w *checkoutWorkspace) candidateDiff(ctx context.Context, tree string) (string, error) {
	p, err := openWorkflowPatch(ctx, w.Tree, w.BaseSHA, tree)
	if err != nil {
		return "", err
	}
	defer p.Close()
	return p.transport()
}

func (w *checkoutWorkspace) writeReviewDiff(ctx context.Context, tree, diff, path string) error {
	if !cleanCheckoutPath(filepath.Dir(path)) {
		return errOwnership
	}
	var source io.Reader = strings.NewReader(diff)
	if strings.HasPrefix(diff, localPatchPrefix) {
		p, err := openWorkflowPatch(ctx, w.Tree, w.BaseSHA, tree)
		if err != nil {
			return err
		}
		defer p.Close()
		if ref, err := p.transport(); err != nil || ref != diff {
			return errCandidate
		}
		source = io.NewSectionReader(p.file, 0, p.Size)
	}
	if err := copyFileAtomically(path, source); err != nil {
		return err
	}
	return os.Chmod(path, 0400)
}
