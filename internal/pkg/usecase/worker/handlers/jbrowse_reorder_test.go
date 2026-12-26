package handlers

import (
	"encoding/json"
	"fmt"
	"reflect"
	"testing"

	"github.com/EMOBase/emobase-genomics/internal/pkg/entity"
)

func rawTrackJob(id uint64, fileID string, status entity.JobStatus) entity.Job {
	payload := json.RawMessage(fmt.Sprintf(
		`{"file_id":%q,"track_name":%q}`, fileID, "track-"+fileID))
	return entity.Job{
		ID:      id,
		Type:    entity.JobTypeJBrowseTrack,
		Status:  status,
		Payload: &payload,
	}
}

func rawBundleJob(id uint64, jobIDs []uint64, status entity.JobStatus) entity.Job {
	body, _ := json.Marshal(map[string]any{"jobIds": jobIDs})
	result := json.RawMessage(body)
	return entity.Job{
		ID:             id,
		Type:           entity.JobTypeJBrowseTrackBundle,
		Status:         status,
		ResultMetadata: &result,
	}
}

func rawGFFSetupJob(status entity.JobStatus) entity.Job {
	return entity.Job{Type: entity.JobTypeGenomicGFFSetupJBrowse2, Status: status}
}

// The upload-time reorder runs only after every track/annotation job for the
// assembly is DONE; ignored job types and failed jobs do not block it.
func TestShouldReorderTracks(t *testing.T) {
	cases := map[string]struct {
		jobs []entity.Job
		want bool
	}{
		"no jobs":           {jobs: nil, want: false},
		"done track":        {jobs: []entity.Job{rawTrackJob(1, "f1", entity.JobStatusDone)}, want: true},
		"done gff setup":    {jobs: []entity.Job{rawGFFSetupJob(entity.JobStatusDone)}, want: true},
		"pending track":     {jobs: []entity.Job{rawTrackJob(1, "f1", entity.JobStatusDone), rawTrackJob(2, "f2", entity.JobStatusPending)}, want: false},
		"running gff setup": {jobs: []entity.Job{rawTrackJob(1, "f1", entity.JobStatusDone), rawGFFSetupJob(entity.JobStatusRunning)}, want: false},
		"only failed track": {jobs: []entity.Job{rawTrackJob(1, "f1", entity.JobStatusFailed)}, want: false},
		"failed does not block": {
			jobs: []entity.Job{rawTrackJob(1, "f1", entity.JobStatusDone), rawTrackJob(2, "f2", entity.JobStatusFailed)},
			want: true,
		},
		"unrelated active job ignored": {
			jobs: []entity.Job{rawTrackJob(1, "f1", entity.JobStatusDone), rawBundleJob(2, nil, entity.JobStatusPending)},
			want: true,
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			if got := shouldReorderTracks(tc.jobs); got != tc.want {
				t.Errorf("shouldReorderTracks() = %v, want %v", got, tc.want)
			}
		})
	}
}

// Bundles expand in manifest order (their result_metadata.jobIds), standalone
// single uploads keep upload order, child jobs are not repeated, and the
// annotation track created from genomic.gff is always first.
func TestBuildJBrowseTrackOrder_ManifestAndSingleUploads(t *testing.T) {
	jobs := []entity.Job{
		rawBundleJob(10, []uint64{20, 21}, entity.JobStatusDone),
		rawTrackJob(20, "f20", entity.JobStatusDone), // child, manifest row 1
		rawTrackJob(21, "f21", entity.JobStatusDone), // child, manifest row 2
		rawTrackJob(30, "single", entity.JobStatusDone),
		rawBundleJob(40, []uint64{50, 99}, entity.JobStatusDone), // 99 missing
		rawTrackJob(50, "f50", entity.JobStatusDone),
		rawBundleJob(60, []uint64{61}, entity.JobStatusFailed),
		rawTrackJob(61, "f61", entity.JobStatusFailed),
		rawTrackJob(70, "f70", entity.JobStatusPending),
	}

	got := buildJBrowseTrackOrder("v1a1", jobs)
	want := []string{
		"v1a1.genomic.sorted.gff",
		"track-f20",
		"track-f21",
		"track-single",
		"track-f50",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("order = %v, want %v", got, want)
	}
}

func TestBuildJBrowseTrackOrder_NoTracks(t *testing.T) {
	got := buildJBrowseTrackOrder("v1a1", nil)
	want := []string{"v1a1.genomic.sorted.gff"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("order = %v, want %v", got, want)
	}
}

// A child row can be returned before its bundle when created_at ties. Child IDs
// are collected first, so it must not be mistaken for a standalone upload.
func TestBuildJBrowseTrackOrder_ChildBeforeBundle(t *testing.T) {
	jobs := []entity.Job{
		rawTrackJob(20, "f20", entity.JobStatusDone), // child, returned first
		rawTrackJob(30, "single", entity.JobStatusDone),
		rawBundleJob(10, []uint64{20, 21}, entity.JobStatusDone),
		rawTrackJob(21, "f21", entity.JobStatusDone),
	}

	got := buildJBrowseTrackOrder("v1a1", jobs)
	want := []string{
		"v1a1.genomic.sorted.gff",
		"track-single",
		"track-f20",
		"track-f21",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("order = %v, want %v", got, want)
	}
}
