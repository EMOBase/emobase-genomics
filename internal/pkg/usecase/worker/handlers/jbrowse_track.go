package handlers

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strconv"

	"github.com/EMOBase/emobase-genomics/internal/pkg/entity"
	"github.com/EMOBase/emobase-genomics/internal/pkg/jbrowse2"
	"github.com/EMOBase/emobase-genomics/internal/pkg/jobpayload"
	"github.com/rs/zerolog/log"
)

const (
	addJBrowseTrackScript    = "/app/scripts/add_jbrowse_track.sh"
	deleteJBrowseTrackScript = "/app/scripts/delete_jbrowse_track.sh"
)

// JBrowseTrackHandler runs `jbrowse add-track` to register an uploaded track file.
type JBrowseTrackHandler struct {
	jobRepo         IJobRepository
	appSettingsRepo IAppSettingsRepository
	viewPromoter    jbrowse2.ViewPromoter
}

func NewJBrowseTrackHandler(jobRepo IJobRepository, appSettingsRepo IAppSettingsRepository, viewPromoter jbrowse2.ViewPromoter) *JBrowseTrackHandler {
	return &JBrowseTrackHandler{
		jobRepo:         jobRepo,
		appSettingsRepo: appSettingsRepo,
		viewPromoter:    viewPromoter,
	}
}

func (h *JBrowseTrackHandler) Handle(ctx context.Context, job entity.Job) (json.RawMessage, error) {
	var payload jobpayload.JBrowseTrackPayload
	if err := json.Unmarshal(*job.Payload, &payload); err != nil {
		return nil, fmt.Errorf("failed to unmarshal %s payload: %w", entity.JobTypeJBrowseTrack, err)
	}

	trackID := "track-" + payload.FileID
	assemblyID := entity.FormatAssemblyID(payload.VersionID, payload.AssemblyVersionID)

	cmd := exec.CommandContext(ctx, addJBrowseTrackScript,
		payload.FilePath,
		payload.TrackName,
		assemblyID,
		trackID,
		payload.Category,
		strconv.FormatBool(payload.SelectInDefaultSession),
		strconv.FormatBool(payload.TextIndex),
		payload.Description,
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("%s script failed: %w\noutput: %s", entity.JobTypeJBrowseTrack, err, out)
	}

	log.Ctx(ctx).Info().
		Uint64("jobID", job.ID).
		Str("trackId", trackID).
		Str("assemblyID", assemblyID).
		Bool("selectInDefaultSession", payload.SelectInDefaultSession).
		Bool("textIndex", payload.TextIndex).
		Str("scriptOutput", string(out)).
		Msgf("%s completed successfully", entity.JobTypeJBrowseTrack)

	return nil, nil
}

// OnComplete promotes this assembly's JBrowse2 view when its version is the
// current default and rebuilds the assembly's track order. Both are
// best-effort; errors are logged, never returned.
func (h *JBrowseTrackHandler) OnComplete(ctx context.Context, job entity.Job, _ json.RawMessage) error {
	promoteAssemblyViewIfDefault(ctx, h.appSettingsRepo, h.viewPromoter, job)
	reorderAssemblyTracksBestEffort(ctx, h.jobRepo, job)
	return nil
}

// DeleteJBrowseTrackHandler removes the track from JBrowse2 (its config entry,
// default-session entry and copied data files, see delete_jbrowse_track.sh),
// soft-deletes the DB record, and removes the uploaded file from disk.
type DeleteJBrowseTrackHandler struct {
	uploadFileRepo IDeleteUploadFileRepository
}

func NewDeleteJBrowseTrackHandler(uploadFileRepo IDeleteUploadFileRepository) *DeleteJBrowseTrackHandler {
	return &DeleteJBrowseTrackHandler{uploadFileRepo: uploadFileRepo}
}

func (h *DeleteJBrowseTrackHandler) Handle(ctx context.Context, job entity.Job) (json.RawMessage, error) {
	var payload jobpayload.DeleteFilePayload
	if err := json.Unmarshal(*job.Payload, &payload); err != nil {
		return nil, fmt.Errorf("failed to unmarshal %s payload: %w", entity.JobTypeJBrowseTrackDelete, err)
	}

	trackID := "track-" + payload.UploadFileID
	cmd := exec.CommandContext(ctx, deleteJBrowseTrackScript, trackID)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("%s failed: %w\noutput: %s", entity.JobTypeJBrowseTrackDelete, err, out)
	}

	f, err := h.uploadFileRepo.FindByID(ctx, payload.UploadFileID)
	if err != nil {
		return nil, fmt.Errorf("failed to look up upload file: %w", err)
	}
	if f == nil {
		return nil, fmt.Errorf("upload file %q not found", payload.UploadFileID)
	}

	if err := h.uploadFileRepo.SoftDelete(ctx, payload.UploadFileID, payload.DeletedBy); err != nil {
		return nil, fmt.Errorf("failed to soft-delete upload file record: %w", err)
	}

	if err := os.Remove(f.FilePath); err != nil && !os.IsNotExist(err) {
		log.Ctx(ctx).Warn().Err(err).Str("path", f.FilePath).Msg("failed to remove jbrowse track file from disk")
	}

	log.Ctx(ctx).Info().
		Uint64("jobID", job.ID).
		Str("trackId", trackID).
		Msgf("%s completed successfully", entity.JobTypeJBrowseTrackDelete)

	return nil, nil
}
