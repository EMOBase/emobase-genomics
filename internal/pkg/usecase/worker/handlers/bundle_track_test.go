package handlers

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/EMOBase/emobase-genomics/internal/pkg/entity"
	"github.com/EMOBase/emobase-genomics/internal/pkg/jobpayload"
)

const trackManifest = "fileName,trackName,category,selectInDefaultSession\n" +
	"t1.gff,Pre-blastoderm,RNA-Seq,true\n" +
	"t2.gff.gz,Second,,false\n"

func trackBundle(t *testing.T, manifest string, assemblyID uint64) (*BundleHandler, *fakeBundleFiles, *fakeBundleJobs, entity.Job, string) {
	t.Helper()
	asm := assemblyID
	return newBundleFixture(t, bundleCase{
		fileType:          entity.FileTypeJBrowseTrackBundle,
		assemblyVersionID: &asm,
		archiveDir:        filepath.Join("v1", "Tcas"),
		entries: []tarEntry{
			{name: "manifest.csv", body: manifest},
			{name: "t1.gff", body: "##gff-version 3"},
			{name: "t2.gff.gz", body: gzipped(t, "##gff-version 3")},
		},
	})
}

func TestBundleHandler_TrackChildrenBelongToBundleAssembly(t *testing.T) {
	h, files, jobs, job, root := trackBundle(t, trackManifest, 7)
	if _, err := h.Handle(context.Background(), job); err != nil {
		t.Fatal(err)
	}

	if len(files.created) != 2 {
		t.Fatalf("created %d child files, want 2", len(files.created))
	}
	// Tracks are per assembly, so their files live in the species folder, next to
	// the archive, and DeleteAssemblyVersion removes that folder with the assembly.
	wantDir := filepath.Join(root, "v1", "Tcas", bundleDirName(testBundleID+".tar.gz", testBundleID))
	for _, f := range files.created {
		if f.FileType != entity.FileTypeJBrowseTrack {
			t.Errorf("child %s type %q, want %q", f.ID, f.FileType, entity.FileTypeJBrowseTrack)
		}
		if f.AssemblyVersionID == nil || *f.AssemblyVersionID != 7 {
			t.Errorf("child %s assembly %v, want 7", f.ID, f.AssemblyVersionID)
		}
		if filepath.Dir(f.FilePath) != wantDir {
			t.Errorf("child %s stored in %s, want %s", f.ID, filepath.Dir(f.FilePath), wantDir)
		}
	}

	if len(jobs.created) != 2 {
		t.Fatalf("created %d child jobs, want 2", len(jobs.created))
	}
	for _, j := range jobs.created {
		if j.Type != entity.JobTypeJBrowseTrack {
			t.Errorf("job type %q, want %q", j.Type, entity.JobTypeJBrowseTrack)
		}
		if j.AssemblyVersionID == nil || *j.AssemblyVersionID != 7 {
			t.Errorf("job %d assembly %v, want 7", j.ID, j.AssemblyVersionID)
		}
		var p jobpayload.JBrowseTrackPayload
		if err := json.Unmarshal(*j.Payload, &p); err != nil {
			t.Fatal(err)
		}
		if p.VersionID != 1 || p.AssemblyVersionID != 7 {
			t.Errorf("job %d payload ids = (%d, %d), want (1, 7)", j.ID, p.VersionID, p.AssemblyVersionID)
		}
	}
	if got := readGzip(t, files.created[1].FilePath); got != "##gff-version 3" {
		t.Errorf("gzipped track content %q", got)
	}
}

// Two rows naming the same track in one bundle would produce two tracks with one
// name on the same assembly. The job must fail before anything is written.
func TestBundleHandler_DuplicateTrackNameFailsWholeBundle(t *testing.T) {
	dup := "fileName,trackName,category,selectInDefaultSession\n" +
		"t1.gff,Same,,false\n" +
		"t2.gff.gz,Same,,false\n"
	h, files, jobs, job, root := trackBundle(t, dup, 7)

	if _, err := h.Handle(context.Background(), job); err == nil {
		t.Fatal("duplicate trackName must fail the job")
	}
	if len(files.created) != 0 || len(jobs.created) != 0 {
		t.Errorf("created %d files and %d jobs, want none", len(files.created), len(jobs.created))
	}
	if _, err := os.Stat(filepath.Join(root, "v1", "Tcas", bundleDirName(testBundleID+".tar.gz", testBundleID))); !os.IsNotExist(err) {
		t.Error("no bundle folder may be left behind when validation fails")
	}
}

// A manifest selectInDefaultSession the server cannot read fails the whole
// bundle, listed with the row it is on, instead of that track silently being
// left out of the default session.
func TestBundleHandler_UnreadableSelectInDefaultSessionFailsWholeBundle(t *testing.T) {
	bad := "fileName,trackName,category,selectInDefaultSession\n" +
		"t1.gff,First,,yes\n" +
		"t2.gff.gz,Second,,TRUE\n"
	h, files, jobs, job, _ := trackBundle(t, bad, 7)

	_, err := h.Handle(context.Background(), job)
	if err == nil || !strings.Contains(err.Error(), "line 2 (t1.gff)") || !strings.Contains(err.Error(), "selectInDefaultSession") {
		t.Fatalf("error = %v, want manifest line 2 (t1.gff) rejected for selectInDefaultSession", err)
	}
	if len(files.created) != 0 || len(jobs.created) != 0 {
		t.Errorf("created %d files and %d jobs, want none", len(files.created), len(jobs.created))
	}
}

func TestBundleHandler_TrackRerunCreatesNoDuplicates(t *testing.T) {
	h, files, jobs, job, _ := trackBundle(t, trackManifest, 7)
	ctx := context.Background()
	if _, err := h.Handle(ctx, job); err != nil {
		t.Fatal(err)
	}
	firstFiles, firstJobs := len(files.created), len(jobs.created)

	if _, err := h.Handle(ctx, job); err != nil {
		t.Fatal(err)
	}
	if len(files.created) != firstFiles || len(jobs.created) != firstJobs {
		t.Errorf("rerun created %d files and %d jobs more, want none",
			len(files.created)-firstFiles, len(jobs.created)-firstJobs)
	}
}

// textIndex came after the manifest template, so it is an optional column: a
// manifest made from the older template, without it, must still load, its tracks
// left out of text search. When the column is there, each row decides for its
// own track.
func TestBundleHandler_TextIndexColumnIsOptional(t *testing.T) {
	textIndexOf := func(t *testing.T, manifest string) map[string]bool {
		t.Helper()
		h, _, jobs, job, _ := trackBundle(t, manifest, 7)
		if _, err := h.Handle(context.Background(), job); err != nil {
			t.Fatal(err)
		}
		got := map[string]bool{}
		for _, j := range jobs.created {
			var p jobpayload.JBrowseTrackPayload
			if err := json.Unmarshal(*j.Payload, &p); err != nil {
				t.Fatal(err)
			}
			got[p.TrackName] = p.TextIndex
		}
		return got
	}

	if got := textIndexOf(t, trackManifest); len(got) != 2 || got["Pre-blastoderm"] || got["Second"] {
		t.Errorf("manifest without textIndex: textIndex by track = %v, want both false", got)
	}

	withColumn := "fileName,trackName,category,selectInDefaultSession,textIndex\n" +
		"t1.gff,Pre-blastoderm,RNA-Seq,true,true\n" +
		"t2.gff.gz,Second,,false,\n"
	if got := textIndexOf(t, withColumn); len(got) != 2 || !got["Pre-blastoderm"] || got["Second"] {
		t.Errorf("manifest with textIndex: textIndex by track = %v, want only Pre-blastoderm", got)
	}
}

// description is optional in a bundle manifest too, so an older manifest still
// loads. When the column is present, each row's value reaches its track job.
func TestBundleHandler_DescriptionColumnIsOptional(t *testing.T) {
	descriptionsOf := func(t *testing.T, manifest string) map[string]string {
		t.Helper()
		h, _, jobs, job, _ := trackBundle(t, manifest, 7)
		if _, err := h.Handle(context.Background(), job); err != nil {
			t.Fatal(err)
		}
		got := map[string]string{}
		for _, j := range jobs.created {
			var p jobpayload.JBrowseTrackPayload
			if err := json.Unmarshal(*j.Payload, &p); err != nil {
				t.Fatal(err)
			}
			got[p.TrackName] = p.Description
		}
		return got
	}

	if got := descriptionsOf(t, trackManifest); len(got) != 2 || got["Pre-blastoderm"] != "" || got["Second"] != "" {
		t.Errorf("manifest without description: descriptions by track = %v, want both empty", got)
	}

	withColumn := "fileName,trackName,category,selectInDefaultSession,description\n" +
		"t1.gff,Pre-blastoderm,RNA-Seq,true,Embryo RNA-Seq reads\n" +
		"t2.gff.gz,Second,,false,\n"
	got := descriptionsOf(t, withColumn)
	if len(got) != 2 || got["Pre-blastoderm"] != "Embryo RNA-Seq reads" || got["Second"] != "" {
		t.Errorf("manifest with description: descriptions by track = %v", got)
	}
}

// The template right before description was added had textIndex but no
// description column. A bundle built against it must still load, with
// descriptions empty and textIndex read from its column.
func TestBundleHandler_PreviousTemplateWithoutDescriptionLoads(t *testing.T) {
	previous := "fileName,trackName,category,selectInDefaultSession,textIndex\n" +
		"t1.gff,Pre-blastoderm,RNA-Seq,true,true\n" +
		"t2.gff.gz,Second,,false,\n"
	h, _, jobs, job, _ := trackBundle(t, previous, 7)
	if _, err := h.Handle(context.Background(), job); err != nil {
		t.Fatal(err)
	}
	if len(jobs.created) != 2 {
		t.Fatalf("created %d jobs, want 2", len(jobs.created))
	}
	for _, j := range jobs.created {
		var p jobpayload.JBrowseTrackPayload
		if err := json.Unmarshal(*j.Payload, &p); err != nil {
			t.Fatal(err)
		}
		if p.Description != "" {
			t.Errorf("%s: description = %q, want empty", p.TrackName, p.Description)
		}
		wantTextIndex := p.TrackName == "Pre-blastoderm"
		if p.TextIndex != wantTextIndex {
			t.Errorf("%s: textIndex = %v, want %v", p.TrackName, p.TextIndex, wantTextIndex)
		}
	}
}

// Bundle extraction can take minutes on a large archive. The worker publishes
// its file count and phase in the job payload's "progress" object, which the
// API already returns, so the UI can show that it is still moving.
func TestBundleHandler_PublishesExtractionProgress(t *testing.T) {
	h, _, jobs, job, _ := trackBundle(t, trackManifest, 7)
	if _, err := h.Handle(context.Background(), job); err != nil {
		t.Fatal(err)
	}

	type progressUpdate struct {
		UploadFileID string `json:"upload_file_id"`
		Progress     struct {
			Phase   string  `json:"phase"`
			Percent float64 `json:"percent"`
			Current int     `json:"current"`
			Total   int     `json:"total"`
			Message string  `json:"message"`
			Details struct {
				File string `json:"file"`
			} `json:"details"`
		} `json:"progress"`
	}

	updates := make([]progressUpdate, 0, len(jobs.updates))
	for _, raw := range jobs.updates {
		var u progressUpdate
		if err := json.Unmarshal(raw, &u); err != nil {
			t.Fatal(err)
		}
		if u.UploadFileID != testBundleID {
			t.Errorf("update dropped the original payload field upload_file_id: %q", u.UploadFileID)
		}
		updates = append(updates, u)
	}

	// validating, extracting 0/2, start/done t1, start/done t2, creating-jobs.
	if len(updates) != 7 {
		t.Fatalf("got %d progress updates, want 7: %+v", len(updates), updates)
	}
	wantPhases := []string{"validating", "extracting", "extracting", "extracting", "extracting", "extracting", "creating-jobs"}
	for i, want := range wantPhases {
		if updates[i].Progress.Phase != want {
			t.Errorf("update %d phase = %q, want %q", i, updates[i].Progress.Phase, want)
		}
	}

	// While a large file is being written, current stays put but the message
	// names it, so the UI does not look frozen mid-file.
	inProgress := updates[4].Progress
	if inProgress.Current != 1 || inProgress.Details.File != "t2.gff.gz" {
		t.Errorf("in-progress update = %d done, file %q; want 1 done, t2.gff.gz",
			inProgress.Current, inProgress.Details.File)
	}
	if inProgress.Message != "Extracting (1/2 files)" {
		t.Errorf("in-progress message = %q, want Extracting (1/2 files)", inProgress.Message)
	}

	lastExtract := updates[5].Progress
	if lastExtract.Current != 2 || lastExtract.Total != 2 || lastExtract.Percent != 100 {
		t.Errorf("final extraction progress = %d/%d %.0f%%, want 2/2 100%%",
			lastExtract.Current, lastExtract.Total, lastExtract.Percent)
	}
	if lastExtract.Details.File != "t2.gff.gz" {
		t.Errorf("final extraction file = %q, want t2.gff.gz", lastExtract.Details.File)
	}
	if lastExtract.Message != "Extracting (2/2 files)" {
		t.Errorf("message = %q", lastExtract.Message)
	}
}
