package cli

import (
	"encoding/json"
	"os"

	"github.com/multica-ai/multica/server/pkg/protocol"
)

const QuestionEnvelopePrefix = ".multica-pending-question-"

func RetainQuestion(q protocol.QuestionEnvelope) error {
	dir := os.Getenv("MULTICA_QUESTION_OUTBOX")
	if dir == "" || q.Task == "" || q.Key == "" {
		return nil
	}
	f, err := os.CreateTemp(dir, QuestionEnvelopePrefix)
	if err != nil {
		return err
	}
	if err = json.NewEncoder(f).Encode(q); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}
