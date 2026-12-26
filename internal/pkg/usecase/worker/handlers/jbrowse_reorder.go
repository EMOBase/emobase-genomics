package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"

	"github.com/EMOBase/emobase-genomics/internal/pkg/entity"
	"github.com/EMOBase/emobase-genomics/internal/pkg/jobpayload"
	"github.com/rs/zerolog/log"
)

const (
	reorderJBrowseTracksScript = "/app/scripts/reorder_jbrowse_tracks.sh"
	jbrowseDataDir             = "/web/data"
)

// buildJBrowseTrackOrder reconstructs the upload order from existing job rows.
//
// A bundle job's result_metadata lists its child job IDs in manifest.csv order;
// a standalone JBROWSE.TRACK job (single upload) slots in at its own
// created_at. Child IDs are collected in a first pass, so a child row returned
// before its bundle (equal created_at) is never mistaken for a single upload.
// The annotation track created from genomic.gff is not a JBROWSE.TRACK job and
// is always placed first.
func buildJBrowseTrackOrder(assemblyKey string, jobs []entity.Job) []string {
	trackByJob := make(map[uint64]string)
	for _, j := range jobs {
		if j.Type != entity.JobTypeJBrowseTrack ||
			j.Status != entity.JobStatusDone ||
			j.Payload == nil {
			continue
		}
		var payload jobpayload.JBrowseTrackPayload
		if err := json.Unmarshal(*j.Payload, &payload); err != nil || payload.FileID == "" {
			continue
		}
		trackByJob[j.ID] = "track-" + payload.FileID
	}

	// Pass 1: every bundle's child job IDs, and its manifest order.
	childJobIDs := make(map[uint64]bool)
	bundleJobIDs := make(map[uint64][]uint64)
	for _, j := range jobs {
		if j.Type != entity.JobTypeJBrowseTrackBundle ||
			j.Status != entity.JobStatusDone ||
			j.ResultMetadata == nil {
			continue
		}
		var result bundleResult
		if err := json.Unmarshal(*j.ResultMetadata, &result); err != nil {
			continue
		}
		bundleJobIDs[j.ID] = result.JobIDs
		for _, jobID := range result.JobIDs {
			childJobIDs[jobID] = true
		}
	}

	// Pass 2: expand bundles in upload/manifest order and slot single uploads
	// in by their position in the job list.
	seen := make(map[string]bool)
	order := make([]string, 0, len(trackByJob)+1)
	add := func(trackID string) {
		if trackID == "" || seen[trackID] {
			return
		}
		seen[trackID] = true
		order = append(order, trackID)
	}

	for _, j := range jobs {
		switch j.Type {
		case entity.JobTypeJBrowseTrackBundle:
			for _, jobID := range bundleJobIDs[j.ID] {
				add(trackByJob[jobID])
			}
		case entity.JobTypeJBrowseTrack:
			if childJobIDs[j.ID] {
				continue
			}
			add(trackByJob[j.ID])
		}
	}

	defaultTrack := assemblyKey + ".genomic.sorted.gff"
	out := make([]string, 0, len(order)+1)
	out = append(out, defaultTrack)
	for _, trackID := range order {
		if trackID != defaultTrack {
			out = append(out, trackID)
		}
	}
	return out
}

// reorderJBrowseTracks writes the order to reorder_jbrowse_tracks.sh on stdin.
// The script takes the config lock and rewrites this assembly's .tracks order
// plus the order of the tracks already selected in its default-session view;
// it keeps a backup and never touches track data, indexes or membership.
func reorderJBrowseTracks(ctx context.Context, assemblyKey string, order []string) error {
	if len(order) == 0 {
		return nil
	}
	body, err := json.Marshal(order)
	if err != nil {
		return fmt.Errorf("encode track order: %w", err)
	}

	cmd := exec.CommandContext(ctx, reorderJBrowseTracksScript, assemblyKey)
	cmd.Stdin = bytes.NewReader(body)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("reorder tracks for %s: %w\noutput: %s", assemblyKey, err, out)
	}
	log.Ctx(ctx).Info().
		Str("assembly", assemblyKey).
		Int("tracks", len(order)).
		Str("scriptOutput", string(out)).
		Msg("reordered JBrowse2 tracks")
	return nil
}

// isTrackReorderJobType reports whether a job type can add or reorder an
// assembly's JBrowse2 tracks. FNA setup only registers the assembly.
func isTrackReorderJobType(jobType string) bool {
	switch jobType {
	case entity.JobTypeJBrowseTrack, entity.JobTypeGenomicGFFSetupJBrowse2:
		return true
	default:
		return false
	}
}

// shouldReorderTracks reports whether the assembly's job rows call for a
// track reorder: at least one reorder-relevant job is DONE and none is still
// PENDING/RUNNING. While another one is active, the last completing job will
// reorder instead.
func shouldReorderTracks(jobs []entity.Job) bool {
	hasDone := false
	for _, j := range jobs {
		if !isTrackReorderJobType(j.Type) {
			continue
		}
		switch j.Status {
		case entity.JobStatusPending, entity.JobStatusRunning:
			return false
		case entity.JobStatusDone:
			hasDone = true
		}
	}
	return hasDone
}

func lockJBrowseReorder(assemblyKey string) (*os.File, error) {
	path := filepath.Join(jbrowseDataDir, ".jbrowse-reorder-"+assemblyKey+".lock")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		_ = f.Close()
		return nil, err
	}
	return f, nil
}

func unlockJBrowseReorder(f *os.File) {
	_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
	_ = f.Close()
}

// reorderAssemblyVersionTracks rebuilds and applies the assembly's track order
// after an annotation/track upload job completes. It takes a per-assembly lock
// so an older reorder snapshot cannot overwrite a newer one, and skips while
// another reorder-triggering job for the same assembly is still active.
func reorderAssemblyVersionTracks(ctx context.Context, jobRepo IJobRepository, asm entity.AssemblyVersion) error {
	lock, err := lockJBrowseReorder(asm.AssemblyID())
	if err != nil {
		return fmt.Errorf("lock track reorder for %s: %w", asm.AssemblyID(), err)
	}
	defer unlockJBrowseReorder(lock)

	jobs, err := jobRepo.FindByAssemblyVersionID(ctx, asm.ID)
	if err != nil {
		return fmt.Errorf("list jobs for %s: %w", asm.AssemblyID(), err)
	}
	if !shouldReorderTracks(jobs) {
		return nil
	}
	return reorderJBrowseTracks(ctx, asm.AssemblyID(), buildJBrowseTrackOrder(asm.AssemblyID(), jobs))
}

// reorderAssemblyTracksBestEffort reorders the finished job's assembly tracks.
// Errors are logged and swallowed so a cosmetic ordering problem never fails
// an upload job.
func reorderAssemblyTracksBestEffort(ctx context.Context, jobRepo IJobRepository, job entity.Job) {
	if job.AssemblyVersionID == nil || jobRepo == nil {
		return
	}
	asm := entity.AssemblyVersion{ID: *job.AssemblyVersionID, VersionID: job.VersionID}
	if err := reorderAssemblyVersionTracks(ctx, jobRepo, asm); err != nil {
		log.Ctx(ctx).Warn().Err(err).
			Uint64("jobID", job.ID).
			Str("assemblyID", asm.AssemblyID()).
			Msg("failed to reorder JBrowse2 tracks")
	}
}
