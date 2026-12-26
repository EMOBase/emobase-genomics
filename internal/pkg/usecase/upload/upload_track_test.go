package upload

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/EMOBase/emobase-genomics/internal/pkg/entity"
	"github.com/EMOBase/emobase-genomics/internal/pkg/jobpayload"
	tusd "github.com/tus/tusd/v2/pkg/handler"
)

// A track upload is checked before any data is sent, so a selectInDefaultSession
// value the server cannot read fails the upload, instead of the track silently
// being left out of the default session.
func TestTrackUpload_RejectsUnreadableSelectInDefaultSession(t *testing.T) {
	uc, _ := newTestUseCase()
	_, err := preUpload(uc, tusd.MetaData{
		"fileType":               entity.FileTypeJBrowseTrack,
		"fileName":               "coverage.bw.gz",
		"version":                "v1",
		"assembly":               "7",
		"trackName":              "Coverage",
		"selectInDefaultSession": "yes",
	})
	requireStatus(t, err, http.StatusBadRequest, "selectInDefaultSession")
}

// A single upload must read the field like a bundle row does. This path once
// parsed it untrimmed, so a " true" here was read as false.
func TestTrackUpload_JobReadsTrimmedSelectInDefaultSession(t *testing.T) {
	uc, jobs := newTestUseCase()
	_, err := uc.enqueueProcessJob(context.Background(), "u1", tusd.MetaData{
		"fileType":               entity.FileTypeJBrowseTrack,
		"_versionID":             "1",
		"_assemblyVersionID":     "7",
		"trackName":              "Coverage",
		"selectInDefaultSession": " true",
	}, "/uploads/v1/Tribolium/coverage.bw.gz")
	if err != nil {
		t.Fatal(err)
	}
	if len(jobs.created) != 1 || jobs.created[0].Type != entity.JobTypeJBrowseTrack {
		t.Fatalf("created %v, want one %s job", jobs.created, entity.JobTypeJBrowseTrack)
	}
	var p jobpayload.JBrowseTrackPayload
	if err := json.Unmarshal(*jobs.created[0].Payload, &p); err != nil {
		t.Fatal(err)
	}
	if !p.SelectInDefaultSession {
		t.Error(`selectInDefaultSession " true" was read as false`)
	}
}

// textIndex on a track that can't be indexed (only GFF3 and VCF can) is ignored
// by add_jbrowse_track.sh, not refused: the upload must go through.
func TestTrackUpload_AcceptsTextIndexForUnindexableTrack(t *testing.T) {
	uc, _ := newTestUseCase()
	if _, err := preUpload(uc, tusd.MetaData{
		"fileType":  entity.FileTypeJBrowseTrack,
		"fileName":  "coverage.bw.gz",
		"version":   "v1",
		"assembly":  "7",
		"trackName": "Coverage",
		"textIndex": "true",
	}); err != nil {
		t.Fatalf("textIndex on a bigwig was refused: %v", err)
	}
}

// A single upload must hand textIndex to its job, as a bundle row does, or the
// track is never indexed.
func TestTrackUpload_JobCarriesTextIndex(t *testing.T) {
	uc, jobs := newTestUseCase()
	_, err := uc.enqueueProcessJob(context.Background(), "u1", tusd.MetaData{
		"fileType":           entity.FileTypeJBrowseTrack,
		"fileName":           "genes.gff3.gz",
		"_versionID":         "1",
		"_assemblyVersionID": "7",
		"trackName":          "Genes",
		"textIndex":          "true",
	}, "/uploads/v1/Tribolium/genes.gff3.gz")
	if err != nil {
		t.Fatal(err)
	}
	if len(jobs.created) != 1 {
		t.Fatalf("created %d jobs, want 1", len(jobs.created))
	}
	var p jobpayload.JBrowseTrackPayload
	if err := json.Unmarshal(*jobs.created[0].Payload, &p); err != nil {
		t.Fatal(err)
	}
	if !p.TextIndex {
		t.Error("textIndex true was not carried into the job payload")
	}
}

func TestTrackUpload_JobCarriesTrimmedDescription(t *testing.T) {
	uc, jobs := newTestUseCase()
	_, err := uc.enqueueProcessJob(context.Background(), "u1", tusd.MetaData{
		"fileType":           entity.FileTypeJBrowseTrack,
		"fileName":           "coverage.bw.gz",
		"_versionID":         "1",
		"_assemblyVersionID": "7",
		"trackName":          "Coverage",
		"description":        "  Read coverage from RNA-Seq  ",
	}, "/uploads/v1/Tribolium/coverage.bw.gz")
	if err != nil {
		t.Fatal(err)
	}
	if len(jobs.created) != 1 {
		t.Fatalf("created %d jobs, want 1", len(jobs.created))
	}
	var p jobpayload.JBrowseTrackPayload
	if err := json.Unmarshal(*jobs.created[0].Payload, &p); err != nil {
		t.Fatal(err)
	}
	if p.Description != "Read coverage from RNA-Seq" {
		t.Errorf("description = %q, want trimmed value", p.Description)
	}
}
