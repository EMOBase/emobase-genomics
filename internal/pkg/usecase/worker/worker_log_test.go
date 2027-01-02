package worker

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/EMOBase/emobase-genomics/internal/pkg/entity"
	"github.com/rs/zerolog/log"
)

type logTestRepo struct{ IJobRepository }

func (logTestRepo) MarkDone(context.Context, uint64, []byte) error   { return nil }
func (logTestRepo) MarkFailed(context.Context, uint64, []byte) error { return nil }

type loggingHandler struct{ err error }

func (h loggingHandler) Handle(ctx context.Context, _ entity.Job) (json.RawMessage, error) {
	log.Ctx(ctx).Warn().Msg("from Handle")
	return nil, h.err
}

func (loggingHandler) OnComplete(ctx context.Context, _ entity.Job, _ json.RawMessage) error {
	log.Ctx(ctx).Warn().Msg("from OnComplete")
	return nil
}

func (loggingHandler) OnFailure(ctx context.Context, _ entity.Job, _ error) error {
	log.Ctx(ctx).Warn().Msg("from OnFailure")
	return nil
}

// Handlers swallow best-effort failures (an unreachable BLAST registry, a file
// left on disk) and only log them, so a lost log line hides the failure for
// good. Each must be written, and name the job it came from.
func TestProcessJob_HandlerLogsAreWrittenWithTheirJob(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		want []string
	}{
		{"done", nil, []string{"from Handle", "from OnComplete"}},
		{"failed", errors.New("boom"), []string{"from Handle", "from OnFailure"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var buf bytes.Buffer
			original := log.Logger
			log.Logger = log.Output(&buf)
			defer func() { log.Logger = original }()

			New(logTestRepo{}, map[string]Handler{"T": loggingHandler{tc.err}}, 0, 0, 0, 1).
				processJob(context.Background(), &entity.Job{ID: 7, Type: "T"})

			for _, msg := range tc.want {
				var line string
				for _, l := range strings.Split(buf.String(), "\n") {
					if strings.Contains(l, msg) {
						line = l
					}
				}
				if !strings.Contains(line, `"jobID":7`) || !strings.Contains(line, `"jobType":"T"`) {
					t.Errorf("log line for %q = %q, want it written with its job's ID and type", msg, line)
				}
			}
		})
	}
}
