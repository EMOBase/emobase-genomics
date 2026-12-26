package handlers

import (
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"time"

	"github.com/EMOBase/emobase-genomics/internal/pkg/entity"
	"github.com/EMOBase/emobase-genomics/internal/pkg/jobpayload"
	"github.com/rs/zerolog/log"
)

const setupBlastScript = "/app/scripts/setup_blast.sh"

// SetupBlastHandler runs makeblastdb to build a SequenceServer-compatible
// BLAST database from an uploaded file. Output paths are computed per job from
// the payload's AssemblyID — BLAST DB filenames are flat, per-(assembly, type)
// names under one shared blastDBPath, not 3 fixed global slots, since every
// assembly under every Database Version is simultaneously BLASTable.
// The makeblastdb title is "{version} — {assembly} {type}".
type SetupBlastHandler struct {
	dbType      string // makeblastdb -dbtype: "nucl" or "prot"
	typeLabel   string // e.g. "Genome", "Protein", "RNA" — for the -title
	dbSuffix    string // e.g. "genome", "protein", "rna" — for the -out filename
	blastDBPath string
	jobRepo     IJobRepository
}

func NewSetupBlastHandler(
	dbType, typeLabel, dbSuffix, blastDBPath string,
	jobRepo IJobRepository,
) *SetupBlastHandler {
	return &SetupBlastHandler{
		dbType:      dbType,
		typeLabel:   typeLabel,
		dbSuffix:    dbSuffix,
		blastDBPath: blastDBPath,
		jobRepo:     jobRepo,
	}
}

func (h *SetupBlastHandler) Handle(ctx context.Context, job entity.Job) (json.RawMessage, error) {
	var payload jobpayload.SetupBlastPayload
	if err := json.Unmarshal(*job.Payload, &payload); err != nil {
		return nil, fmt.Errorf("failed to unmarshal setup_blast payload: %w", err)
	}
	if payload.DisplayLabel == "" {
		return nil, fmt.Errorf("setup_blast payload has no display_label")
	}

	assemblyID := entity.FormatAssemblyID(payload.VersionID, payload.AssemblyVersionID)
	out := fmt.Sprintf("%s/%s-%s", h.blastDBPath, assemblyID, h.dbSuffix)
	title := fmt.Sprintf("%s %s", payload.DisplayLabel, h.typeLabel)

	cmd := exec.CommandContext(ctx, setupBlastScript,
		payload.FilePath, h.dbType, title, out,
	)

	cmdOut, err := cmd.CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("setup_blast script failed: %w\noutput: %s", err, cmdOut)
	}

	log.Ctx(ctx).Info().
		Str("jobType", job.Type).
		Str("out", out).
		Msg("makeblastdb completed successfully")

	return nil, nil
}

// OnComplete enqueues BLAST:PUBLISH for the database this job built. The
// publish job is linked to the same upload file and assembly so it appears in
// the file detail modal and its failure surfaces on that file.
func (h *SetupBlastHandler) OnComplete(ctx context.Context, job entity.Job, _ json.RawMessage) error {
	if job.AssemblyVersionID == nil {
		return fmt.Errorf("%s job has no assembly_version_id", job.Type)
	}

	assemblyID := entity.FormatAssemblyID(job.VersionID, *job.AssemblyVersionID)
	dbName := fmt.Sprintf("%s-%s", assemblyID, h.dbSuffix)
	rawPayload, err := json.Marshal(jobpayload.PublishBlastPayload{
		DatabaseName: dbName,
		TriggerJobID: job.ID,
		Action:       "setup",
	})
	if err != nil {
		return fmt.Errorf("failed to marshal %s payload: %w", entity.JobTypeBlastPublish, err)
	}
	p := json.RawMessage(rawPayload)
	now := time.Now().UTC()
	publishJob := &entity.Job{
		VersionID:         job.VersionID,
		AssemblyVersionID: job.AssemblyVersionID,
		FileID:            job.FileID,
		Type:              entity.JobTypeBlastPublish,
		Description:       entity.JobDescriptions[entity.JobTypeBlastPublish],
		Payload:           &p,
		Status:            entity.JobStatusPending,
		CreatedAt:         now,
		UpdatedAt:         now,
	}
	if err := h.jobRepo.Create(ctx, publishJob); err != nil {
		return fmt.Errorf("failed to create %s job for %s: %w", entity.JobTypeBlastPublish, dbName, err)
	}
	log.Ctx(ctx).Info().
		Uint64("jobID", publishJob.ID).
		Str("database", dbName).
		Msgf("%s job enqueued", entity.JobTypeBlastPublish)
	return nil
}
