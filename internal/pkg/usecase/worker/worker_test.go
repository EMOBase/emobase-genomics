package worker

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/EMOBase/emobase-genomics/internal/pkg/entity"
)

type fakeJobRepo struct {
	IJobRepository
	done   bool
	failed string
}

func (r *fakeJobRepo) MarkDone(context.Context, uint64, []byte) error { r.done = true; return nil }

func (r *fakeJobRepo) MarkFailed(_ context.Context, _ uint64, meta []byte) error {
	r.failed = string(meta)
	return nil
}

type panickyHandler struct {
	inHandle, inHooks bool
	failureHookErr    error
}

func (h *panickyHandler) Handle(context.Context, entity.Job) (json.RawMessage, error) {
	if h.inHandle {
		var none []string
		_ = none[len(none)] // what a malformed file does to a careless parser
	}
	return json.RawMessage(`{}`), nil
}

func (h *panickyHandler) OnFailure(_ context.Context, _ entity.Job, err error) error {
	h.failureHookErr = err
	if h.inHooks {
		panic("in OnFailure")
	}
	return nil
}

func (h *panickyHandler) OnComplete(context.Context, entity.Job, json.RawMessage) error {
	if h.inHooks {
		panic("in OnComplete")
	}
	return nil
}

// A panic would stop the whole worker with every job it is running, leave this
// job RUNNING, and stop the next worker too once the job is requeued. So it
// must fail its own job only, with an error the uploader can see, and run the
// failure cleanup like any other error.
func TestProcessJob_PanicFailsOnlyItsJob(t *testing.T) {
	repo, h := &fakeJobRepo{}, &panickyHandler{inHandle: true, inHooks: true}
	New(repo, map[string]Handler{"T": h}, 0, 0, 0, 1).processJob(context.Background(), &entity.Job{Type: "T"})

	if repo.done || !strings.Contains(repo.failed, "index out of range") {
		t.Errorf("done %v, failure %q, want the job failed with the panic's message", repo.done, repo.failed)
	}
	if h.failureHookErr == nil {
		t.Error("OnFailure did not run, so partly indexed data would stay")
	}
}

// The completion hook runs after the job is marked DONE, so its panic must
// neither stop the worker nor fail the job.
func TestProcessJob_PanicInCompletionHookKeepsTheJobDone(t *testing.T) {
	repo := &fakeJobRepo{}
	New(repo, map[string]Handler{"T": &panickyHandler{inHooks: true}}, 0, 0, 0, 1).processJob(context.Background(), &entity.Job{Type: "T"})
	if !repo.done || repo.failed != "" {
		t.Errorf("done %v, failure %q, want the job done", repo.done, repo.failed)
	}
}
