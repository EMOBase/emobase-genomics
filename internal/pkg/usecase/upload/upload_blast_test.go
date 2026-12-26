package upload

import (
	"context"
	"encoding/json"
	"slices"
	"testing"

	"github.com/EMOBase/emobase-genomics/internal/pkg/entity"
	"github.com/EMOBase/emobase-genomics/internal/pkg/jobpayload"
)

// Every upload file that can become a BLAST database enqueues its own setup
// job as soon as the upload completes, independently of any release call.
func TestUpload_EnqueuesSetupBlastPerFile(t *testing.T) {
	cases := []struct {
		fileType       string
		fileName       string
		processJobType string
		blastJobType   string
	}{
		{entity.FileTypeGenomicFNA, "genomic.fna.gz", entity.JobTypeGenomicFNASetupJBrowse2, entity.JobTypeGenomicFNASetupBlast},
		{entity.FileTypeProteinFAA, "protein.faa.gz", entity.JobTypeProteinFAA, entity.JobTypeProteinFAASetupBlast},
		{entity.FileTypeRNAFNA, "rna.fna.gz", entity.JobTypeRNAFNA, entity.JobTypeRNAFNASetupBlast},
	}

	for _, tc := range cases {
		t.Run(tc.fileType, func(t *testing.T) {
			uc, jobs := newTestUseCase()
			meta := assemblyMeta(tc.fileType, tc.fileName, nil)
			path := "/uploads/v1/Tribolium/" + tc.fileName
			if _, err := uc.enqueueProcessJob(context.Background(), "upload-1", meta, path); err != nil {
				t.Fatal(err)
			}

			var jobTypes []string
			for _, j := range jobs.created {
				jobTypes = append(jobTypes, j.Type)
			}
			if !slices.Contains(jobTypes, tc.processJobType) {
				t.Errorf("created jobs %v, want %s", jobTypes, tc.processJobType)
			}
			if !slices.Contains(jobTypes, tc.blastJobType) {
				t.Errorf("created jobs %v, want %s", jobTypes, tc.blastJobType)
			}

			var blastJob *entity.Job
			for _, j := range jobs.created {
				if j.Type == tc.blastJobType {
					blastJob = j
				}
			}
			if blastJob == nil {
				t.Fatal("BLAST setup job was not created")
			}
			if blastJob.VersionID != 1 || blastJob.AssemblyVersionID == nil || *blastJob.AssemblyVersionID != 7 {
				t.Errorf("blast job scope = (version %d, assembly %v), want (1, 7)", blastJob.VersionID, blastJob.AssemblyVersionID)
			}
			if blastJob.FileID == nil || *blastJob.FileID != "upload-1" {
				t.Errorf("blast job file id = %v, want upload-1", blastJob.FileID)
			}

			var p jobpayload.SetupBlastPayload
			if err := json.Unmarshal(*blastJob.Payload, &p); err != nil {
				t.Fatal(err)
			}
			if p.FilePath != path || p.VersionID != 1 || p.AssemblyVersionID != 7 || p.DisplayLabel != "v1 — Tribolium" {
				t.Errorf("blast payload = %+v", p)
			}
		})
	}
}
