package upload

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/EMOBase/emobase-genomics/internal/pkg/entity"
)

func (m *memUploads) FindByID(_ context.Context, id string) (*entity.UploadFile, error) {
	if f := m.rows[id]; f != nil && f.DeletedAt == nil {
		c := *f
		return &c, nil
	}
	return nil, nil
}

// deleteJobs answers the active-job checks from the busy file types and the
// active job types of assembly 7.
type deleteJobs struct {
	*fakeUploadJobs
	busyFileTypes, activeJobTypes []string
}

func (d deleteJobs) HasActiveJobForFileTypeInAssemblyVersion(_ context.Context, asm uint64, fileType string) (bool, error) {
	return asm == 7 && slices.Contains(d.busyFileTypes, fileType), nil
}

func (d deleteJobs) HasActiveJobOfTypeForAssemblyVersion(_ context.Context, asm uint64, jobType string) (bool, error) {
	return asm == 7 && slices.Contains(d.activeJobTypes, jobType), nil
}

func (deleteJobs) HasActiveJobOfTypeForFile(context.Context, string, string) (bool, error) {
	return false, nil
}

func (deleteJobs) FindByFileIDs(context.Context, []string) ([]entity.Job, error) { return nil, nil }

// row adds a completed file of assembly asm, without storing anything.
func (m *memUploads) row(id string, asm uint64, fileType string, created time.Time) {
	m.rows[id] = &entity.UploadFile{ID: id, VersionID: 1, AssemblyVersionID: &asm, FileType: fileType,
		UploadStatus: entity.UploadStatusCompleted, CreatedAt: created}
}

// Every file type an admin can upload one of must be deletable, by the job
// whose handler knows what was built from that type.
func TestDeleteFile_EverySingleFileTypeHasItsDeleteJob(t *testing.T) {
	want := map[string]string{
		entity.FileTypeGenomicFNA: "GENOMIC.FNA:DELETE",
		entity.FileTypeGenomicGFF: "GENOMIC.GFF:DELETE",
		entity.FileTypeRNAFNA:     "RNA.FNA:DELETE",
		entity.FileTypeCDSFNA:     "CDS.FNA:DELETE",
		entity.FileTypeProteinFAA: "PROTEIN.FAA:DELETE",
		entity.FileTypeDsRNACSV:   "DSRNA.CSV:DELETE",
	}
	for _, fileType := range entity.SingleFileTypes {
		uc, jobs := newTestUseCase()
		uploads := &memUploads{rows: map[string]*entity.UploadFile{}}
		uploads.row("f1", 7, fileType, time.Now())
		uc.uploadRepo, uc.jobRepo = uploads, deleteJobs{fakeUploadJobs: jobs}

		job, err := uc.DeleteFile(context.Background(), "f1", "admin")
		if err != nil {
			t.Errorf("%s: %v", fileType, err)
			continue
		}
		if job.Type != want[fileType] || job.Description == "" || *job.FileID != "f1" || *job.AssemblyVersionID != 7 {
			t.Errorf("%s: job %+v, want a described %s job of f1 in assembly 7", fileType, job, want[fileType])
		}
	}
}

// Refused deletes: of a file that was replaced (its delete would remove what the
// current file built), while a job reads or rebuilds the type, and of a
// genomic.fna whose JBrowse2 assembly still carries tracks, or is about to.
// Finished bundles stay listed as a record and carry nothing, and another
// assembly's tracks are drawn on another genome, so neither may block.
func TestDeleteFile_RefusesWhatItWouldBreak(t *testing.T) {
	t0 := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	for name, tc := range map[string]struct {
		delete string
		extra  map[string]string // ID to type, in assembly 7
		busy   []string
		want   error
	}{
		"replaced file":               {delete: "rna-old", want: ErrUploadFileNotCurrent},
		"current file":                {delete: "rna-new"},
		"type has an active job":      {delete: "rna-new", busy: []string{entity.FileTypeRNAFNA}, want: ErrUploadFileBusy},
		"another type's job":          {delete: "rna-new", busy: []string{entity.FileTypeCDSFNA}},
		"genome alone":                {delete: "fna"},
		"genome with annotations":     {delete: "fna", extra: map[string]string{"gff": entity.FileTypeGenomicGFF}, want: ErrGenomeHasTracks},
		"genome with a track":         {delete: "fna", extra: map[string]string{"t": entity.FileTypeJBrowseTrack}, want: ErrGenomeHasTracks},
		"genome with finished bundle": {delete: "fna", extra: map[string]string{"b": entity.FileTypeJBrowseTrackBundle}},
		"genome with running bundle":  {delete: "fna", busy: []string{entity.FileTypeJBrowseTrackBundle}, want: ErrUploadFileBusy},
		"genome with GFF just stored": {delete: "fna", busy: []string{entity.FileTypeGenomicGFF}, want: ErrUploadFileBusy},
		"annotations despite tracks":  {delete: "gff", extra: map[string]string{"gff": entity.FileTypeGenomicGFF, "t": entity.FileTypeJBrowseTrack}},
	} {
		t.Run(name, func(t *testing.T) {
			uc, jobs := newTestUseCase()
			uploads := &memUploads{rows: map[string]*entity.UploadFile{}}
			uploads.row("rna-old", 7, entity.FileTypeRNAFNA, t0)
			uploads.row("rna-new", 7, entity.FileTypeRNAFNA, t0.Add(time.Hour))
			uploads.row("fna", 7, entity.FileTypeGenomicFNA, t0)
			uploads.row("other-assembly-gff", 8, entity.FileTypeGenomicGFF, t0)
			uploads.row("other-assembly-track", 8, entity.FileTypeJBrowseTrack, t0)
			for id, fileType := range tc.extra {
				uploads.row(id, 7, fileType, t0)
			}
			uc.uploadRepo, uc.jobRepo = uploads, deleteJobs{fakeUploadJobs: jobs, busyFileTypes: tc.busy}

			_, err := uc.DeleteFile(context.Background(), tc.delete, "admin")
			if !errors.Is(err, tc.want) {
				t.Fatalf("got %v, want %v", err, tc.want)
			}
			wantJobs := 1
			if tc.want != nil {
				wantJobs = 0
			}
			if len(jobs.created) != wantJobs {
				t.Errorf("enqueued %d jobs, want %d", len(jobs.created), wantJobs)
			}
		})
	}
}

// A delete job removes everything built from its type (or, for the genome, the
// whole JBrowse2 assembly), so an upload stored while it waits would lose its
// data to it. An upload may have started before the delete, so finishing one is
// refused too, leaving nothing stored and no job. Other types are unaffected.
func TestUpload_RefusedWhileADeleteWouldUndoIt(t *testing.T) {
	for name, tc := range map[string]struct {
		fileType, fileName, deleting string
		refused                      bool
	}{
		"same type":             {entity.FileTypeRNAFNA, "rna.fna.gz", entity.JobTypeRNAFNADelete, true},
		"another type":          {entity.FileTypeRNAFNA, "rna.fna.gz", entity.JobTypeCDSFNADelete, false},
		"not on the genome":     {entity.FileTypeRNAFNA, "rna.fna.gz", entity.JobTypeGenomicFNADelete, false},
		"track on the genome":   {entity.FileTypeJBrowseTrack, "a.bw.gz", entity.JobTypeGenomicFNADelete, true},
		"track, deleting a GFF": {entity.FileTypeJBrowseTrack, "a.bw.gz", entity.JobTypeGenomicGFFDelete, false},
		"bundle on the genome":  {entity.FileTypeJBrowseTrackBundle, "b.tar.gz", entity.JobTypeGenomicFNADelete, true},
		"annotations on genome": {entity.FileTypeGenomicGFF, "g.gff.gz", entity.JobTypeGenomicFNADelete, true},
	} {
		t.Run(name, func(t *testing.T) {
			uc, jobs := newFinishTestUseCase(t)
			uc.jobRepo = deleteJobs{fakeUploadJobs: jobs, activeJobTypes: []string{tc.deleting}}

			create := map[string]string{"assembly": "7", "trackName": "A", "geneIDKey": "ID", "trimPrefixChars": "0", "trimSuffixChars": "0"}
			_, createErr := preUpload(uc, assemblyMeta(tc.fileType, tc.fileName, create))
			if !tc.refused {
				if createErr != nil {
					t.Errorf("create refused: %v", createErr)
				}
				return
			}
			requireStatus(t, createErr, http.StatusConflict, tc.deleting)

			meta := assemblyMeta(tc.fileType, tc.fileName, nil)
			err := stageAndFinish(t, uc, "up1", meta, "\x1f\x8bnew")
			requireStatus(t, err, http.StatusConflict, tc.deleting)
			if len(jobs.created) != 0 {
				t.Errorf("enqueued %d jobs, want none", len(jobs.created))
			}
			for _, path := range []string{uc.storedPath(meta), filepath.Join(uc.uploadDir, "up1")} {
				if _, err := os.Stat(path); !os.IsNotExist(err) {
					t.Errorf("%s exists (err %v), want nothing stored or staged", path, err)
				}
			}
		})
	}
}
