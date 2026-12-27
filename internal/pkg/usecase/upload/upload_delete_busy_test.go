package upload

import (
	"context"
	"errors"
	"testing"

	"github.com/EMOBase/emobase-genomics/internal/pkg/entity"
)

// loadingFile is a file of the given type, and the one job working on it.
type loadingFile struct {
	IUploadFileRepository
	fileType string
}

func (f loadingFile) FindByID(_ context.Context, id string) (*entity.UploadFile, error) {
	return &entity.UploadFile{ID: id, VersionID: 1, FileType: f.fileType, UploadStatus: entity.UploadStatusCompleted}, nil
}

type loadingFileJobs struct{ jobsOfFiles }

func (j loadingFileJobs) HasActiveJobOfTypeForFile(_ context.Context, _, jobType string) (bool, error) {
	job := j.existing[0]
	return job.Type == jobType && (job.Status == entity.JobStatusPending || job.Status == entity.JobStatusRunning), nil
}

// A job still loading a file goes on indexing after the file's delete job is
// done, and the record needed to delete those rows is gone by then: they would
// stay searchable for good. Once the load is over, failed or not, the file must
// be deletable, since deleting it is how an admin clears a failure.
func TestDeleteFile_RefusedWhileTheFileIsLoading(t *testing.T) {
	for fileType, loadJob := range map[string]string{
		entity.FileTypeSpeciesSynonym: entity.JobTypeSpeciesSynonym,
		entity.FileTypeOrthologyTSV:   entity.JobTypeOrthologyTSV,
		entity.FileTypeJBrowseTrack:   entity.JobTypeJBrowseTrack,
	} {
		for status, want := range map[entity.JobStatus]error{
			entity.JobStatusPending: ErrUploadFileBusy,
			entity.JobStatusRunning: ErrUploadFileBusy,
			entity.JobStatusDone:    nil,
			entity.JobStatusFailed:  nil,
		} {
			uc, jobs := newTestUseCase()
			id := "f1"
			uc.uploadRepo = loadingFile{fileType: fileType}
			uc.jobRepo = loadingFileJobs{jobsOfFiles{fakeUploadJobs: jobs, existing: []entity.Job{{FileID: &id, Type: loadJob, Status: status}}}}

			_, err := uc.DeleteFile(context.Background(), id, "admin")
			if !errors.Is(err, want) {
				t.Errorf("%s, load job %s: got %v, want %v", fileType, status, err, want)
			}
			if enqueued := len(jobs.created) == 1; enqueued != (want == nil) {
				t.Errorf("%s, load job %s: enqueued %d delete jobs", fileType, status, len(jobs.created))
			}
		}
	}
}
