package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/EMOBase/emobase-genomics/internal/pkg/entity"
	"github.com/EMOBase/emobase-genomics/internal/pkg/jobpayload"
)

type memDeleteFiles struct{ rows []*entity.UploadFile }

func (m *memDeleteFiles) FindByID(_ context.Context, id string) (*entity.UploadFile, error) {
	for _, f := range m.rows {
		if f.ID == id && f.DeletedAt == nil {
			return f, nil
		}
	}
	return nil, nil
}

func (m *memDeleteFiles) ListByAssemblyVersionID(context.Context, uint64) ([]entity.UploadFile, error) {
	var out []entity.UploadFile
	for _, f := range m.rows {
		if f.DeletedAt == nil {
			out = append(out, *f)
		}
	}
	return out, nil
}

func (*memDeleteFiles) ListIDsReplacedBy(context.Context, string) ([]string, error) {
	return []string{"long-gone", "old"}, nil
}

func (m *memDeleteFiles) SoftDelete(_ context.Context, id, _ string) error {
	now := time.Now()
	for _, f := range m.rows {
		if f.ID == id {
			f.DeletedAt = &now
		}
	}
	return nil
}

type deleteVersions struct{}

func (deleteVersions) FindByID(_ context.Context, id uint64) (*entity.Version, error) {
	return &entity.Version{ID: id, Name: "Tcas 5.2", CreatedAt: time.Unix(1000, 0)}, nil
}

func deleteJob(t *testing.T, id string) entity.Job {
	t.Helper()
	raw, err := json.Marshal(jobpayload.DeleteFilePayload{UploadFileID: id, DeletedBy: "admin"})
	if err != nil {
		t.Fatal(err)
	}
	p := json.RawMessage(raw)
	return entity.Job{Type: entity.JobTypeRNAFNADelete, Payload: &p}
}

// deleteFixture is assembly 3 of version 1 with the RNA file being deleted
// ("cur"), an earlier one that was kept because a job was reading it ("old"),
// and the assembly's other files.
func deleteFixture(t *testing.T) (*memDeleteFiles, func(id string) (onDisk, listed bool)) {
	t.Helper()
	dir, asm, t0 := t.TempDir(), uint64(3), time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	files := &memDeleteFiles{}
	add := func(id, fileType, name string, created time.Time) {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(id), 0o644); err != nil {
			t.Fatal(err)
		}
		files.rows = append(files.rows, &entity.UploadFile{ID: id, VersionID: 1, AssemblyVersionID: &asm, FileType: fileType,
			FilePath: path, UploadStatus: entity.UploadStatusCompleted, CreatedAt: created})
	}
	add("old", entity.FileTypeRNAFNA, "old.fna.gz", t0)
	add("cds", entity.FileTypeCDSFNA, "cds.fna.gz", t0)
	add("cur", entity.FileTypeRNAFNA, "cur.fna.gz", t0.Add(time.Hour))
	return files, func(id string) (bool, bool) {
		for _, f := range files.rows {
			if f.ID == id {
				_, err := os.Stat(f.FilePath)
				return err == nil, f.DeletedAt == nil
			}
		}
		t.Fatalf("no file %s", id)
		return false, false
	}
}

// Deleting the current file empties the type's slot. The steps get the earlier
// files' IDs too, since a failed replacement leaves their documents searchable,
// and an earlier file still stored must go with it, or it would become the
// assembly's current file again and be released. Other types stay.
func TestDeleteSingleFile_RemovesTheFileAndItsPredecessors(t *testing.T) {
	files, state := deleteFixture(t)
	var got DeletedFile
	step := func(_ context.Context, d DeletedFile) error { got = d; return nil }

	if _, err := NewDeleteSingleFileHandler(files, deleteVersions{}, step).Handle(context.Background(), deleteJob(t, "cur")); err != nil {
		t.Fatal(err)
	}
	if want := []string{"cur", "long-gone", "old"}; got.AssemblyKey != "v1a3" || !slices.Equal(got.FileIDs, want) {
		t.Errorf("steps got assembly %s, files %v; want v1a3, %v", got.AssemblyKey, got.FileIDs, want)
	}
	for id, want := range map[string]bool{"cur": false, "old": false, "cds": true} {
		if onDisk, listed := state(id); onDisk != want || listed != want {
			t.Errorf("%s: on disk %v, listed %v; want both %v", id, onDisk, listed, want)
		}
	}
}

// A file whose search data could not be removed must stay listed, with its
// data on disk, so that the admin sees the failure and can delete it again.
func TestDeleteSingleFile_FailedStepKeepsTheFile(t *testing.T) {
	files, state := deleteFixture(t)
	failed := errors.New("elasticsearch is down")
	step := func(context.Context, DeletedFile) error { return failed }

	if _, err := NewDeleteSingleFileHandler(files, deleteVersions{}, step).Handle(context.Background(), deleteJob(t, "cur")); !errors.Is(err, failed) {
		t.Fatalf("got %v, want the step's error", err)
	}
	if onDisk, listed := state("cur"); !onDisk || !listed {
		t.Errorf("on disk %v, listed %v; want both", onDisk, listed)
	}
}

// A job requeued after its worker died must not undo what came after it: once
// the record is gone it runs no step, which would delete a newer file's data,
// and it never removes a path that another file has taken since.
func TestDeleteSingleFile_RequeuedJobSparesNewerFiles(t *testing.T) {
	files, state := deleteFixture(t)
	steps := 0
	h := NewDeleteSingleFileHandler(files, deleteVersions{}, func(context.Context, DeletedFile) error { steps++; return nil })

	files.rows[1].FilePath = files.rows[2].FilePath // cds.fna now stored at cur's path
	if _, err := h.Handle(context.Background(), deleteJob(t, "cur")); err != nil {
		t.Fatal(err)
	}
	if onDisk, listed := state("cds"); !onDisk || !listed {
		t.Errorf("file that took the path: on disk %v, listed %v; want both", onDisk, listed)
	}
	if _, err := h.Handle(context.Background(), deleteJob(t, "cur")); err != nil || steps != 1 {
		t.Errorf("second run: err %v, %d step runs in all; want nil and 1", err, steps)
	}
}

type recordingIndexDelete struct{ alias, live, assembly string }

func (r *recordingIndexDelete) DeleteStaleIndexes(_ context.Context, alias, live, assembly string) error {
	*r = recordingIndexDelete{alias, live, assembly}
	return nil
}

// The steps must address the same indexes and databases the upload handlers
// write, or a delete would report success and leave the data searchable.
func TestDeleteSteps_TargetWhatTheUploadsBuilt(t *testing.T) {
	ctx := context.Background()
	version, _ := deleteVersions{}.FindByID(ctx, 1)
	d := DeletedFile{Version: version, AssemblyKey: "v1a3", FileIDs: []string{"cur", "old"}}

	var idx recordingIndexDelete
	if err := DeleteAssemblyIndexes(&idx, "emo", "genomiclocation")(ctx, d); err != nil {
		t.Fatal(err)
	}
	if want := (recordingIndexDelete{"emo-genomiclocation-tcas_5.2", "", "v1a3"}); idx != want {
		t.Errorf("assembly indexes: %+v, want %+v", idx, want)
	}

	var seq recordingSequenceRepo
	if err := DeleteSequences(&seq, "emo", "TRANSCRIPT")(ctx, d); err != nil {
		t.Fatal(err)
	}
	if seq.index != "emo-sequence-tcas_5.2-v1a3-1000" || seq.sequenceType != "TRANSCRIPT" || !slices.Equal(seq.ids, d.FileIDs) {
		t.Errorf("sequences: %+v", seq)
	}

	var syn recordingSynonymRepo
	if err := DeleteSynonyms(&syn, "emo")(ctx, d); err != nil {
		t.Fatal(err)
	}
	if syn.index != "emo-synonym-tcas_5.2-v1a3-1000" || len(syn.deletes) != 1 || !slices.Equal(syn.deletes[0], d.FileIDs) {
		t.Errorf("synonyms: %+v", syn)
	}

	db := t.TempDir()
	for _, n := range []string{"v1a3-rna.nsq", "v1a3-genome.nsq"} {
		if err := os.WriteFile(filepath.Join(db, n), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	blast := &recordingBlastClient{}
	if err := DeleteBlastDatabase(blast, db, "rna")(ctx, d); err != nil {
		t.Fatal(err)
	}
	if left, _ := filepath.Glob(db + "/*"); len(left) != 1 || filepath.Base(left[0]) != "v1a3-genome.nsq" {
		t.Errorf("databases left %v, want only v1a3-genome.nsq", left)
	}
	if len(blast.unpublished) != 1 || !slices.Equal(blast.unpublished[0], []string{"v1a3-rna"}) {
		t.Errorf("unpublished %v, want [[v1a3-rna]]", blast.unpublished)
	}
	// A retried delete may find the files already gone but must still drop any
	// stale in-memory entry.
	again := &recordingBlastClient{}
	if err := DeleteBlastDatabase(again, db, "rna")(ctx, d); err != nil {
		t.Fatal(err)
	}
	if len(again.unpublished) != 1 || !slices.Equal(again.unpublished[0], []string{"v1a3-rna"}) {
		t.Errorf("retried delete unpublished %v, want [[v1a3-rna]]", again.unpublished)
	}
}

type chainJobs struct {
	IJobRepository
	deleting bool
	created  int
}

func (*chainJobs) FindDoneByAssemblyVersionAndTypes(context.Context, uint64, []string) ([]entity.Job, error) {
	gff, p := "gff", json.RawMessage(`{}`)
	return []entity.Job{{ID: 1, FileID: &gff, Payload: &p}}, nil
}

func (c *chainJobs) HasActiveJobOfTypeForFile(_ context.Context, _, jobType string) (bool, error) {
	return c.deleting && jobType == entity.JobTypeGenomicGFFDelete, nil
}

func (*chainJobs) HasNonFailedJobOfTypeForFile(context.Context, string, string) (bool, error) {
	return false, nil
}

func (c *chainJobs) Create(context.Context, *entity.Job) error { c.created++; return nil }

// A finished genomic.fna sets up the assembly's GFF in JBrowse2, but not one
// being deleted: its track would be added after the delete job removed it, and
// nothing would ever remove it again.
func TestSetupFNA_DoesNotChainAGFFBeingDeleted(t *testing.T) {
	for deleting, want := range map[bool]int{false: 1, true: 0} {
		jobs := &chainJobs{deleting: deleting}
		if err := tryEnqueueGFFSetupJBrowse2(context.Background(), jobs, 1, 3); err != nil {
			t.Fatal(err)
		}
		if jobs.created != want {
			t.Errorf("deleting %v: enqueued %d jobs, want %d", deleting, jobs.created, want)
		}
	}
}
