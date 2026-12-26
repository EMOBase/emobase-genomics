package version

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/EMOBase/emobase-genomics/internal/pkg/entity"
)

type fakeVersions struct{ IVersionRepository }

func (fakeVersions) FindByName(_ context.Context, name string) (*entity.Version, error) {
	return &entity.Version{ID: 1, Name: name}, nil
}

type fakeAssemblies struct {
	IAssemblyVersionRepository
	empty bool
}

func (f fakeAssemblies) ListByVersionID(_ context.Context, versionID uint64) ([]entity.AssemblyVersion, error) {
	if f.empty {
		return nil, nil
	}
	return []entity.AssemblyVersion{{ID: 7, VersionID: versionID, SpeciesCode: "Tcas"}}, nil
}

type fakeUploads struct {
	IUploadFileRepository
	files  []entity.UploadFile
	shared []entity.UploadFile
}

func (u fakeUploads) ListCurrentCompletedSharedByVersionID(context.Context, uint64) ([]entity.UploadFile, error) {
	return u.shared, nil
}

func (u fakeUploads) ListCurrentCompletedByAssemblyVersionID(context.Context, uint64) ([]entity.UploadFile, error) {
	return u.files, nil
}

type fakeJobs struct {
	IJobRepository
	nonDone map[string]bool
	created []string
}

func (j *fakeJobs) HasNonDoneJobsForFile(_ context.Context, fileID string) (bool, error) {
	return j.nonDone[fileID], nil
}

func (j *fakeJobs) Create(_ context.Context, job *entity.Job) error {
	j.created = append(j.created, job.Type)
	return nil
}

type recordingSettings struct {
	IAppSettingsRepository
	defaultID *uint64
	sets      []uint64
}

func (s *recordingSettings) SetDefaultVersion(_ context.Context, id uint64) error {
	s.defaultID = &id
	s.sets = append(s.sets, id)
	return nil
}

func (s *recordingSettings) GetDefaultVersionID(context.Context) (*uint64, error) {
	return s.defaultID, nil
}

type recordingPromoter struct {
	promoted []string
	fail     bool
}

func (p *recordingPromoter) SetDefaultView(_ context.Context, assemblyID string) error {
	p.promoted = append(p.promoted, assemblyID)
	if p.fail {
		return errors.New("view promotion failed")
	}
	return nil
}

// Release switches the default version after the current files' jobs are all
// DONE, enqueues no jobs itself, and promotes its assemblies' JBrowse2 views.
func TestReleaseVersion_SetsDefaultOnly(t *testing.T) {
	jobs := &fakeJobs{}
	settings := &recordingSettings{}
	promoter := &recordingPromoter{}
	blastDir := t.TempDir()
	uc := New(fakeVersions{}, settings, jobs, fakeUploads{files: []entity.UploadFile{{ID: "g", FileType: entity.FileTypeGenomicFNA}}}, fakeAssemblies{}, nil, t.TempDir(), blastDir)
	uc.viewPromoter = promoter

	result, err := uc.ReleaseVersion(context.Background(), "v1")
	if err != nil {
		t.Fatalf("release failed: %v", err)
	}
	if result.Version.ID != 1 || result.Version.Name != "v1" {
		t.Errorf("released version = %+v, want id 1 name v1", result.Version)
	}
	if !slices.Equal(settings.sets, []uint64{1}) {
		t.Errorf("SetDefaultVersion called with %v, want [1]", settings.sets)
	}
	if !slices.Equal(promoter.promoted, []string{"v1a7"}) {
		t.Errorf("promoted views = %v, want [v1a7]", promoter.promoted)
	}
	if len(jobs.created) != 0 {
		t.Errorf("release enqueued jobs %v, want none", jobs.created)
	}
	if len(result.Jobs) != 0 {
		t.Errorf("release returned jobs %v, want none", result.Jobs)
	}

	marker, err := os.ReadFile(filepath.Join(blastDir, defaultVersionMarker))
	if err != nil {
		t.Fatalf("read default version marker: %v", err)
	}
	if string(marker) != "1\n" {
		t.Errorf("default version marker = %q, want %q", marker, "1\n")
	}
}

func TestReleaseVersion_ViewPromotionFailureDoesNotFailRelease(t *testing.T) {
	settings := &recordingSettings{}
	promoter := &recordingPromoter{fail: true}
	uc := New(fakeVersions{}, settings, &fakeJobs{}, fakeUploads{}, fakeAssemblies{}, nil, t.TempDir(), t.TempDir())
	uc.viewPromoter = promoter

	if _, err := uc.ReleaseVersion(context.Background(), "v1"); err != nil {
		t.Fatalf("release failed on view promotion error: %v", err)
	}
	if !slices.Equal(settings.sets, []uint64{1}) {
		t.Errorf("SetDefaultVersion called with %v, want [1]", settings.sets)
	}
}

func TestReleaseVersion_RefusesNoAssemblies(t *testing.T) {
	settings := &recordingSettings{}
	uc := New(fakeVersions{}, settings, &fakeJobs{}, fakeUploads{}, fakeAssemblies{empty: true}, nil, t.TempDir(), t.TempDir())

	_, err := uc.ReleaseVersion(context.Background(), "v1")
	if !errors.Is(err, ErrRequiredFileNotUploaded) {
		t.Fatalf("release error = %v, want ErrRequiredFileNotUploaded", err)
	}
	if len(settings.sets) != 0 {
		t.Errorf("SetDefaultVersion called with %v, want none", settings.sets)
	}
}

// An assembly keeps every jbrowse.track (and species.synonym) it uploads, so
// one that failed must block the release even when a newer file of its type
// succeeded: otherwise the version is published with a track missing from
// JBrowse2 and nothing tells the admin. The failed track comes first because
// a check of one file per type would keep the newer, done one and miss it.
func TestReleaseVersion_RefusesFailedOlderFileOfMultiFileType(t *testing.T) {
	for _, ft := range []string{entity.FileTypeJBrowseTrack, entity.FileTypeSpeciesSynonym} {
		t.Run(ft, func(t *testing.T) {
			jobs := &fakeJobs{nonDone: map[string]bool{"old": true}}
			files := []entity.UploadFile{{ID: "old", FileType: ft}, {ID: "new", FileType: ft}}
			settings := &recordingSettings{}
			uc := New(fakeVersions{}, settings, jobs, fakeUploads{files: files}, fakeAssemblies{}, nil, t.TempDir(), t.TempDir())

			_, err := uc.ReleaseVersion(context.Background(), "v1")
			if !errors.Is(err, ErrFileJobsNotComplete) {
				t.Fatalf("release error = %v, want ErrFileJobsNotComplete", err)
			}
			if len(settings.sets) != 0 {
				t.Errorf("failed release still set default %v", settings.sets)
			}
			if len(jobs.created) != 0 {
				t.Errorf("refused release enqueued %v", jobs.created)
			}
		})
	}
}

// Orthology is checked for the whole Database Version: every orthology.tsv,
// since a version keeps them all and a failed older one leaves its species
// pair's orthology out of the release, and the latest orthology.bundle, since
// a bundle that failed extracts nothing and only a newer bundle can clear it.
func TestReleaseVersion_RefusesFailedSharedOrthologyFile(t *testing.T) {
	cases := map[string][]entity.UploadFile{
		"failed older orthology.tsv": {
			{ID: "old", FileType: entity.FileTypeOrthologyTSV},
			{ID: "new", FileType: entity.FileTypeOrthologyTSV},
		},
		"failed latest orthology.bundle": {
			{ID: "old", FileType: entity.FileTypeOrthologyBundle},
		},
	}
	for name, shared := range cases {
		t.Run(name, func(t *testing.T) {
			jobs := &fakeJobs{nonDone: map[string]bool{"old": true}}
			settings := &recordingSettings{}
			uc := New(fakeVersions{}, settings, jobs, fakeUploads{shared: shared}, fakeAssemblies{}, nil, t.TempDir(), t.TempDir())

			_, err := uc.ReleaseVersion(context.Background(), "v1")
			if !errors.Is(err, ErrFileJobsNotComplete) {
				t.Fatalf("release error = %v, want ErrFileJobsNotComplete", err)
			}
			if len(settings.sets) != 0 {
				t.Errorf("failed release still set default %v", settings.sets)
			}
			if len(jobs.created) != 0 {
				t.Errorf("refused release enqueued %v", jobs.created)
			}
		})
	}
}
