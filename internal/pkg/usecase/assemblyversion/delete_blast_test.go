package assemblyversion

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/EMOBase/emobase-genomics/internal/pkg/entity"
)

func (m *memAssemblies) Delete(context.Context, uint64) error { return nil }

type deleteJobs struct {
	IJobRepository
	created []entity.Job
}

func (*deleteJobs) HasActiveJobsByAssemblyVersionID(context.Context, uint64) (bool, error) {
	return false, nil
}
func (*deleteJobs) DeleteByAssemblyVersionID(context.Context, uint64) error { return nil }
func (j *deleteJobs) Create(_ context.Context, job *entity.Job) error {
	j.created = append(j.created, *job)
	return nil
}

type deleteUploads struct{ IUploadFileRepository }

func (deleteUploads) ListByAssemblyVersionID(context.Context, uint64) ([]entity.UploadFile, error) {
	return nil, nil
}
func (deleteUploads) HardDeleteByAssemblyVersionID(context.Context, uint64) error { return nil }

type deleteES struct{}

func (deleteES) DeleteIndexesByAssemblyVersion(context.Context, string, string) error { return nil }

type defaultVersion struct{ id uint64 }

func (d defaultVersion) GetDefaultVersionID(context.Context) (*uint64, error) { return &d.id, nil }

type recordingBlastClient struct {
	unpublished [][]string
	fail        bool
}

func (c *recordingBlastClient) Unpublish(_ context.Context, names ...string) error {
	c.unpublished = append(c.unpublished, names)
	return nil
}

// Deleting an assembly removes its BLAST databases and asks the BLAST container
// to drop those entries from its in-memory collection, best-effort. No BLAST
// job is enqueued; version_filter.rb's present? check already hides deleted
// files if the HTTP cleanup fails.
func TestDeleteAssemblyVersion_RemovesBlastDatabases(t *testing.T) {
	for name, tc := range map[string]struct {
		files      []string
		wantUnpubl [][]string
	}{
		"with databases": {
			files:      []string{"v1a1-genome.nsq", "v1a1-protein.psq"},
			wantUnpubl: [][]string{{"v1a1-genome", "v1a1-protein", "v1a1-rna"}},
		},
		"no databases": {},
	} {
		t.Run(name, func(t *testing.T) {
			blastDir := t.TempDir()
			for _, f := range append(tc.files, "v1a2-genome.nsq") {
				if err := os.WriteFile(filepath.Join(blastDir, f), nil, 0o644); err != nil {
					t.Fatal(err)
				}
			}
			assemblies := &memAssemblies{rows: []*entity.AssemblyVersion{{ID: 1, VersionID: 1, SpeciesCode: "Tcas"}}}
			jobs := &deleteJobs{}
			client := &recordingBlastClient{}
			uc := New(fakeVersions{}, assemblies, jobs, deleteUploads{}, deleteES{}, defaultVersion{1}, t.TempDir(), blastDir, client)

			if err := uc.DeleteAssemblyVersion(context.Background(), "v1", 1); err != nil {
				t.Fatal(err)
			}

			entries, _ := os.ReadDir(blastDir)
			var left []string
			for _, e := range entries {
				left = append(left, e.Name())
			}
			if !slices.Equal(left, []string{"v1a2-genome.nsq"}) {
				t.Errorf("BLAST files left %v, want only the other assembly's [v1a2-genome.nsq]", left)
			}
			if len(jobs.created) != 0 {
				t.Errorf("enqueued %+v, want no BLAST job", jobs.created)
			}
			if len(client.unpublished) != len(tc.wantUnpubl) {
				t.Fatalf("unpublished = %v, want %v", client.unpublished, tc.wantUnpubl)
			}
			for i := range tc.wantUnpubl {
				if !slices.Equal(client.unpublished[i], tc.wantUnpubl[i]) {
					t.Errorf("unpublished[%d] = %v, want %v", i, client.unpublished[i], tc.wantUnpubl[i])
				}
			}
		})
	}
}
