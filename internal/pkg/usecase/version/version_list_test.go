package version

import (
	"context"
	"slices"
	"testing"

	"github.com/EMOBase/emobase-genomics/internal/pkg/entity"
)

// listVersions holds versions newest first, pages them like the real
// repository, and records the species code each call filtered by.
type listVersions struct {
	IVersionRepository
	versions []entity.Version
	species  []string
}

func (r *listVersions) List(_ context.Context, speciesCode string, offset, limit int) ([]entity.Version, error) {
	r.species = append(r.species, speciesCode)
	return r.versions[min(offset, len(r.versions)):min(offset+limit, len(r.versions))], nil
}

func (r *listVersions) Count(_ context.Context, speciesCode string) (int, error) {
	r.species = append(r.species, speciesCode)
	return len(r.versions), nil
}

// oneAssemblyEach gives version N one assembly, also numbered N.
type oneAssemblyEach struct{ IAssemblyVersionRepository }

func (oneAssemblyEach) ListByVersionID(_ context.Context, versionID uint64) ([]entity.AssemblyVersion, error) {
	return []entity.AssemblyVersion{{ID: versionID, VersionID: versionID}}, nil
}

// failedJobs reports a failed job for the assemblies in failed and a done job
// for every other one, with no shared (orthology) jobs.
type failedJobs struct {
	IJobRepository
	failed map[uint64]bool
}

func (j failedJobs) StatusCountsByAssemblyVersionID(_ context.Context, id uint64) (entity.JobStatusCounts, error) {
	if j.failed[id] {
		return entity.JobStatusCounts{FailedCount: 1, TotalCount: 1}, nil
	}
	return entity.JobStatusCounts{DoneCount: 1, TotalCount: 1}, nil
}

func (failedJobs) StatusCountsForSharedJobs(context.Context, uint64) (entity.JobStatusCounts, error) {
	return entity.JobStatusCounts{}, nil
}

type noFileSizes struct{ IUploadFileRepository }

func (noFileSizes) TotalFileSizeByVersionIDs(context.Context, []uint64) (map[uint64]int64, error) {
	return nil, nil
}

// The status filter applies before paging: status is computed, so paging the
// database first would leave pages short of matches and skip the matches that
// fall on other database pages, and total must count only the matches, or the
// client offers pages that come back empty.
func TestListVersions_StatusFilterPagesOverMatchingVersions(t *testing.T) {
	repo := &listVersions{versions: []entity.Version{{ID: 5}, {ID: 4}, {ID: 3}, {ID: 2}, {ID: 1}}}
	uc := &UseCase{
		versionRepo:         repo,
		appSettingsRepo:     fakeSettings{},
		jobRepo:             failedJobs{failed: map[uint64]bool{5: true, 4: true, 2: true}},
		uploadFileRepo:      noFileSizes{},
		assemblyVersionRepo: oneAssemblyEach{},
	}

	for _, tc := range []struct {
		page int
		want []uint64
	}{{1, []uint64{5, 4}}, {2, []uint64{2}}, {3, nil}} {
		got, err := uc.ListVersions(context.Background(), "Tcas", VersionStatusError, tc.page, 2)
		if err != nil {
			t.Fatal(err)
		}
		var ids []uint64
		for _, v := range got.Versions {
			ids = append(ids, v.ID)
			if v.Status != VersionStatusError {
				t.Errorf("page %d: version %d has status %s", tc.page, v.ID, v.Status)
			}
		}
		if !slices.Equal(ids, tc.want) || got.Total != 3 {
			t.Errorf("page %d: got versions %v of total %d, want %v of total 3", tc.page, ids, got.Total, tc.want)
		}
	}

	// The species filter is the database's: every call must pass it on.
	for _, s := range repo.species {
		if s != "Tcas" {
			t.Fatalf("repository filtered by species %q, want Tcas", s)
		}
	}
}
