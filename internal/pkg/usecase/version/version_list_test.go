package version

import (
	"context"
	"testing"

	"github.com/EMOBase/emobase-genomics/internal/pkg/entity"
)

// speciesVersions holds one version per species code and filters by species
// like the real repository.
type speciesVersions struct {
	IVersionRepository
	bySpecies map[string]entity.Version
}

func (r speciesVersions) matching(speciesCode string) []entity.Version {
	var out []entity.Version
	for code, v := range r.bySpecies {
		if speciesCode == "" || code == speciesCode {
			out = append(out, v)
		}
	}
	return out
}

func (r speciesVersions) List(_ context.Context, speciesCode string, _, _ int) ([]entity.Version, error) {
	return r.matching(speciesCode), nil
}

func (r speciesVersions) Count(_ context.Context, speciesCode string) (int, error) {
	return len(r.matching(speciesCode)), nil
}

type noAssemblies struct{ IAssemblyVersionRepository }

func (noAssemblies) ListByVersionID(context.Context, uint64) ([]entity.AssemblyVersion, error) {
	return nil, nil
}

type noFileSizes struct{ IUploadFileRepository }

func (noFileSizes) TotalFileSizeByVersionIDs(context.Context, []uint64) (map[uint64]int64, error) {
	return nil, nil
}

// A species' side lists only its own versions, and total must count those same
// versions: a total over every version would offer pages that come back empty.
func TestListVersions_SpeciesFiltersPageAndTotal(t *testing.T) {
	uc := &UseCase{
		versionRepo:         speciesVersions{bySpecies: map[string]entity.Version{"Tcas": {ID: 1}, "Dmel": {ID: 2}}},
		appSettingsRepo:     fakeSettings{},
		uploadFileRepo:      noFileSizes{},
		assemblyVersionRepo: noAssemblies{},
	}

	got, err := uc.ListVersions(context.Background(), "Tcas", 1, 20)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Versions) != 1 || got.Versions[0].ID != 1 || got.Total != 1 {
		t.Fatalf("got %d versions of total %d, want only version 1 of total 1", len(got.Versions), got.Total)
	}
}
