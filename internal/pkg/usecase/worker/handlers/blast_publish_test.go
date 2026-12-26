package handlers

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/EMOBase/emobase-genomics/internal/pkg/entity"
	"github.com/EMOBase/emobase-genomics/internal/pkg/jobpayload"
)

type recordingJobs struct {
	IJobRepository
	created []*entity.Job
}

func (r *recordingJobs) Create(_ context.Context, job *entity.Job) error {
	job.ID = uint64(len(r.created) + 1)
	r.created = append(r.created, job)
	return nil
}

type recordingBlastClient struct {
	published   []string
	unpublished [][]string
}

func (c *recordingBlastClient) Publish(_ context.Context, name string) error {
	c.published = append(c.published, name)
	return nil
}

func (c *recordingBlastClient) Unpublish(_ context.Context, names ...string) error {
	c.unpublished = append(c.unpublished, slices.Clone(names))
	return nil
}

func TestSetupBlastHandler_HandleRejectsMissingDisplayLabel(t *testing.T) {
	raw, err := json.Marshal(jobpayload.SetupBlastPayload{FilePath: "/uploads/v1/genome.gz", VersionID: 1, AssemblyVersionID: 7})
	if err != nil {
		t.Fatal(err)
	}
	p := json.RawMessage(raw)
	_, err = NewSetupBlastHandler("nucl", "Genome", "genome", t.TempDir(), &recordingJobs{}).Handle(context.Background(), entity.Job{Payload: &p})
	if err == nil || !strings.Contains(err.Error(), "display_label") {
		t.Fatalf("error = %v, want missing display_label", err)
	}
}

func TestSetupBlastHandler_OnCompleteEnqueuesPublish(t *testing.T) {
	asm := uint64(7)
	fileID := "file-1"
	jobs := &recordingJobs{}
	h := NewSetupBlastHandler("nucl", "Genome", "genome", t.TempDir(), jobs)

	job := entity.Job{ID: 42, VersionID: 1, AssemblyVersionID: &asm, FileID: &fileID, Type: entity.JobTypeGenomicFNASetupBlast}
	if err := h.OnComplete(context.Background(), job, nil); err != nil {
		t.Fatal(err)
	}
	if len(jobs.created) != 1 {
		t.Fatalf("created %d jobs, want 1", len(jobs.created))
	}
	got := jobs.created[0]
	if got.Type != entity.JobTypeBlastPublish || got.VersionID != 1 || got.AssemblyVersionID == nil || *got.AssemblyVersionID != 7 || got.FileID == nil || *got.FileID != "file-1" {
		t.Errorf("publish job = %+v, want BLAST:PUBLISH linked to version/assembly/file", got)
	}
	var p jobpayload.PublishBlastPayload
	if err := json.Unmarshal(*got.Payload, &p); err != nil {
		t.Fatal(err)
	}
	if p.DatabaseName != "v1a7-genome" || p.TriggerJobID != 42 || p.Action != "setup" {
		t.Errorf("payload = %+v", p)
	}
}

func TestPublishBlastHandler_PublishesDatabase(t *testing.T) {
	raw, err := json.Marshal(jobpayload.PublishBlastPayload{DatabaseName: "v2a4-protein"})
	if err != nil {
		t.Fatal(err)
	}
	p := json.RawMessage(raw)
	client := &recordingBlastClient{}
	h := NewPublishBlastHandler(client)

	if _, err := h.Handle(context.Background(), entity.Job{ID: 1, Payload: &p}); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(client.published, []string{"v2a4-protein"}) {
		t.Errorf("published = %v, want [v2a4-protein]", client.published)
	}
}
