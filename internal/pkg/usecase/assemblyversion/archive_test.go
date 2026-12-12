package assemblyversion

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"time"

	"github.com/EMOBase/emobase-genomics/internal/pkg/entity"
)

type archivedVersion struct{}

func (archivedVersion) FindByName(_ context.Context, name string) (*entity.Version, error) {
	at := time.Now()
	return &entity.Version{ID: 1, Name: name, ArchivedAt: &at}, nil
}

// An archived version's assemblies take no change: no new assembly, no edit,
// no image change, no delete, until the version is unarchived. Each is refused
// before it writes anything: the job, upload and ES repositories are nil, so
// reaching them panics, and the stored row must be left as it was.
func TestArchivedVersion_RefusesAssemblyChanges(t *testing.T) {
	info := "https://example.org"
	asms := &memAssemblies{rows: []*entity.AssemblyVersion{{ID: 1, VersionID: 1, Name: "Tcas", DirName: "Tcas", InfoURL: &info}}}
	uc := New(archivedVersion{}, asms, nil, nil, nil, nil, t.TempDir(), "")
	ctx := context.Background()
	empty := ""

	changes := map[string]func() error{
		"create": func() error {
			_, err := uc.CreateAssemblyVersion(ctx, "v1", "Other", "Tribolium castaneum", "")
			return err
		},
		"update": func() error {
			_, err := uc.UpdateAssemblyVersion(ctx, "v1", 1, AssemblyVersionUpdate{InfoURL: &empty})
			return err
		},
		"set image": func() error {
			_, err := uc.SetAssemblyVersionImage(ctx, "v1", 1, bytes.NewReader(nil), 0)
			return err
		},
		"delete image": func() error { return uc.DeleteAssemblyVersionImage(ctx, "v1", 1) },
		"delete":       func() error { return uc.DeleteAssemblyVersion(ctx, "v1", 1) },
	}
	for name, change := range changes {
		if err := change(); !errors.Is(err, ErrVersionArchived) {
			t.Errorf("%s: got %v, want ErrVersionArchived", name, err)
		}
	}
	if len(asms.rows) != 1 || asms.rows[0].InfoURL == nil {
		t.Errorf("assemblies changed: %+v", asms.rows)
	}
}
