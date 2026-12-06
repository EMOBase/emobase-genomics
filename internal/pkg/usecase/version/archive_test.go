package version

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/EMOBase/emobase-genomics/internal/pkg/entity"
)

// oneVersion stores a single version and counts archive writes.
type oneVersion struct {
	IVersionRepository
	v        entity.Version
	archives int
}

func (r *oneVersion) FindByName(context.Context, string) (*entity.Version, error) {
	v := r.v
	return &v, nil
}

func (r *oneVersion) Archive(_ context.Context, _ uint64, by string) error {
	now := time.Now()
	r.v.ArchivedAt, r.v.ArchivedBy = &now, &by
	r.archives++
	return nil
}

func (r *oneVersion) Unarchive(context.Context, uint64, string) error {
	r.v.ArchivedAt, r.v.ArchivedBy = nil, nil
	return nil
}

type activeVersionJobs struct {
	IJobRepository
	active bool
}

func (j activeVersionJobs) HasActiveJobsByVersionID(context.Context, uint64) (bool, error) {
	return j.active, nil
}

// A pending or running job (or the jobs it chains, like a bundle's children)
// would keep changing the version after it is frozen, so archiving waits until
// none is left.
func TestArchiveVersion_RefusedWhileJobsActive(t *testing.T) {
	versions := &oneVersion{v: entity.Version{ID: 1, Name: "v1"}}
	uc := New(versions, nil, activeVersionJobs{active: true}, nil, nil, nil, "", "")

	if _, err := uc.ArchiveVersion(context.Background(), "v1"); !errors.Is(err, ErrVersionHasActiveJobs) {
		t.Fatalf("got %v, want ErrVersionHasActiveJobs", err)
	}
	if versions.archives != 0 {
		t.Error("version archived while its jobs were still active")
	}
}

// Archiving is a toggle the admin can undo. Archiving twice keeps the first
// archive's time and author rather than rewriting them.
func TestArchiveVersion_UnarchiveReverts(t *testing.T) {
	versions := &oneVersion{v: entity.Version{ID: 1, Name: "v1"}}
	uc := New(versions, nil, activeVersionJobs{}, nil, nil, nil, "", "")
	ctx := context.Background()

	v, err := uc.ArchiveVersion(ctx, "v1")
	if err != nil || !v.IsArchived() {
		t.Fatalf("archive: got %+v, %v; want an archived version", v, err)
	}
	if _, err := uc.ArchiveVersion(ctx, "v1"); err != nil || versions.archives != 1 {
		t.Errorf("second archive: err %v, %d archive writes; want no error and 1 write", err, versions.archives)
	}

	v, err = uc.UnarchiveVersion(ctx, "v1")
	if err != nil || v.IsArchived() {
		t.Fatalf("unarchive: got %+v, %v; want a version that is not archived", v, err)
	}
}

// An archived version takes no change until it is unarchived: releasing would
// rebuild BLAST databases and change the default version, deleting would remove
// all of its data. Both must be refused before touching anything: every other
// repository is nil here, so reaching one panics.
func TestArchivedVersion_RefusesReleaseAndDelete(t *testing.T) {
	at := time.Now()
	versions := &oneVersion{v: entity.Version{ID: 1, Name: "v1", ArchivedAt: &at}}
	uc := New(versions, nil, nil, nil, nil, nil, "", "")
	ctx := context.Background()

	if _, err := uc.ReleaseVersion(ctx, "v1"); !errors.Is(err, ErrVersionArchived) {
		t.Errorf("release: got %v, want ErrVersionArchived", err)
	}
	if err := uc.DeleteVersion(ctx, "v1"); !errors.Is(err, ErrVersionArchived) {
		t.Errorf("delete: got %v, want ErrVersionArchived", err)
	}
}
