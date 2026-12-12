package upload

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/EMOBase/emobase-genomics/internal/pkg/entity"
	tusd "github.com/tus/tusd/v2/pkg/handler"
)

// archivedVersions returns every version as archived.
type archivedVersions struct{}

func (archivedVersions) FindByName(_ context.Context, name string) (*entity.Version, error) {
	at := time.Now()
	return &entity.Version{ID: 1, Name: name, ArchivedAt: &at}, nil
}

func (archivedVersions) FindByID(_ context.Context, id uint64) (*entity.Version, error) {
	at := time.Now()
	return &entity.Version{ID: id, Name: "v1", ArchivedAt: &at}, nil
}

// An archived version takes no new file: the upload is refused before any data
// is sent, with a 409 the admin can act on (unarchive first).
func TestPreUpload_RefusesArchivedVersion(t *testing.T) {
	uc, _ := newTestUseCase()
	uc.versionRepo = archivedVersions{}

	_, err := preUpload(uc, tusd.MetaData{"fileType": entity.FileTypeJBrowseTrack, "fileName": "cov.bw.gz",
		"version": "v1", "assembly": "7", "trackName": "Coverage"})
	requireStatus(t, err, http.StatusConflict, ErrVersionArchived.Error())
}

// Archiving does not wait for uploads in progress, so an upload started before
// the archive can finish after it. It must then change nothing: no file stored
// in the version's folder, no job enqueued, and its staged data removed so the
// client's retry cannot end in a false success.
func TestUploadFinish_RefusesArchivedVersion(t *testing.T) {
	uc, jobs := newFinishTestUseCase(t)
	uc.versionRepo = archivedVersions{}

	err := stageAndFinish(t, uc, "up1", assemblyMeta(entity.FileTypeRNAFNA, "rna.fna.gz", nil), "\x1f\x8b") // gzip magic, checked at upload finish
	requireStatus(t, err, http.StatusConflict, ErrVersionArchived.Error())

	if len(jobs.created) != 0 {
		t.Errorf("enqueued %d jobs for an archived version, want none", len(jobs.created))
	}
	if _, err := os.Stat(filepath.Join(uc.uploadDir, "v1")); !os.IsNotExist(err) {
		t.Errorf("version folder exists (err %v), want nothing stored", err)
	}
	if _, err := os.Stat(filepath.Join(uc.uploadDir, "up1")); !os.IsNotExist(err) {
		t.Errorf("staged upload kept (err %v), want it removed", err)
	}
}

type deletableFile struct{ IUploadFileRepository }

func (deletableFile) FindByID(_ context.Context, id string) (*entity.UploadFile, error) {
	return &entity.UploadFile{ID: id, VersionID: 1, FileType: entity.FileTypeJBrowseTrack}, nil
}

// Deleting a file changes the version, so an archived version's files can't be
// deleted. The refusal comes before any job is enqueued: a delete job, once
// queued, would remove the file whatever the version's state.
func TestDeleteFile_RefusesArchivedVersion(t *testing.T) {
	uc, jobs := newTestUseCase()
	uc.versionRepo = archivedVersions{}
	uc.uploadRepo = deletableFile{}

	if _, err := uc.DeleteFile(context.Background(), "f1", "admin"); !errors.Is(err, ErrVersionArchived) {
		t.Fatalf("got %v, want ErrVersionArchived", err)
	}
	if len(jobs.created) != 0 {
		t.Errorf("enqueued %d jobs, want none", len(jobs.created))
	}
}
