package handlers

import (
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/EMOBase/emobase-genomics/internal/pkg/entity"
	"github.com/EMOBase/emobase-genomics/internal/pkg/jbrowse2"
	"github.com/EMOBase/emobase-genomics/internal/pkg/jobpayload"
	"github.com/rs/zerolog/log"
)

const (
	setupJBrowse2FNAScript = "/app/scripts/setup_jbrowse2_fna.sh"
	setupJBrowse2GFFScript = "/app/scripts/setup_jbrowse2_gff.sh"
)

// SetupFNAJBrowse2Handler runs the FNA JBrowse2 setup script to register the
// genome assembly. On success it tries to enqueue the GFF setup job.
type SetupFNAJBrowse2Handler struct {
	jobRepo         IJobRepository
	appSettingsRepo IAppSettingsRepository
	viewPromoter    jbrowse2.ViewPromoter
}

func NewSetupFNAJBrowse2Handler(jobRepo IJobRepository, appSettingsRepo IAppSettingsRepository, viewPromoter jbrowse2.ViewPromoter) *SetupFNAJBrowse2Handler {
	return &SetupFNAJBrowse2Handler{
		jobRepo:         jobRepo,
		appSettingsRepo: appSettingsRepo,
		viewPromoter:    viewPromoter,
	}
}

func (h *SetupFNAJBrowse2Handler) Handle(ctx context.Context, job entity.Job) (json.RawMessage, error) {
	var payload jobpayload.SetupJBrowse2FNAPayload
	if err := json.Unmarshal(*job.Payload, &payload); err != nil {
		return nil, fmt.Errorf("failed to unmarshal %s payload: %w", entity.JobTypeGenomicFNASetupJBrowse2, err)
	}

	assemblyID := entity.FormatAssemblyID(payload.VersionID, payload.AssemblyVersionID)

	cmd := exec.CommandContext(ctx, setupJBrowse2FNAScript, payload.GenomicFNAPath, assemblyID, payload.DisplayLabel)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("%s script failed: %w\noutput: %s", entity.JobTypeGenomicFNASetupJBrowse2, err, out)
	}

	log.Ctx(ctx).Info().
		Uint64("jobID", job.ID).
		Str("assemblyID", assemblyID).
		Str("scriptOutput", string(out)).
		Msgf("%s completed successfully", entity.JobTypeGenomicFNASetupJBrowse2)

	return nil, nil
}

// OnComplete checks whether a done GENOMIC.GFF job exists for this same
// assembly and, if so, enqueues a GENOMIC.GFF:SETUP_JBROWSE2 job for that file.
func (h *SetupFNAJBrowse2Handler) OnComplete(ctx context.Context, job entity.Job, _ json.RawMessage) error {
	if job.AssemblyVersionID == nil {
		log.Ctx(ctx).Warn().Uint64("jobID", job.ID).Msgf("%s job has no assembly_version_id; skipping GFF chain", entity.JobTypeGenomicFNASetupJBrowse2)
		return nil
	}

	if err := tryEnqueueGFFSetupJBrowse2(ctx, h.jobRepo, job.VersionID, *job.AssemblyVersionID); err != nil {
		log.Ctx(ctx).Warn().Err(err).Msgf("failed to enqueue %s after %s", entity.JobTypeGenomicGFFSetupJBrowse2, entity.JobTypeGenomicFNASetupJBrowse2)
	}
	promoteAssemblyViewIfDefault(ctx, h.appSettingsRepo, h.viewPromoter, job)
	return nil
}

// SetupGFFJBrowse2Handler runs the GFF JBrowse2 setup script to add the
// annotation track and rebuild the text index.
type SetupGFFJBrowse2Handler struct {
	assemblyVersionRepo IAssemblyVersionRepository
	jobRepo             IJobRepository
	appSettingsRepo     IAppSettingsRepository
	viewPromoter        jbrowse2.ViewPromoter
}

func NewSetupGFFJBrowse2Handler(assemblyVersionRepo IAssemblyVersionRepository, jobRepo IJobRepository, appSettingsRepo IAppSettingsRepository, viewPromoter jbrowse2.ViewPromoter) *SetupGFFJBrowse2Handler {
	return &SetupGFFJBrowse2Handler{
		assemblyVersionRepo: assemblyVersionRepo,
		jobRepo:             jobRepo,
		appSettingsRepo:     appSettingsRepo,
		viewPromoter:        viewPromoter,
	}
}

func (h *SetupGFFJBrowse2Handler) Handle(ctx context.Context, job entity.Job) (json.RawMessage, error) {
	var payload jobpayload.SetupJBrowse2GFFPayload
	if err := json.Unmarshal(*job.Payload, &payload); err != nil {
		return nil, fmt.Errorf("failed to unmarshal %s payload: %w", entity.JobTypeGenomicGFFSetupJBrowse2, err)
	}

	// Each assembly links its genes to its own site, so the link base is the
	// assembly's info_url, read now so a re-run uses its current value.
	asm, err := h.assemblyVersionRepo.FindByID(ctx, payload.AssemblyVersionID)
	if err != nil {
		return nil, fmt.Errorf("failed to look up assembly %d: %w", payload.AssemblyVersionID, err)
	}
	if asm == nil {
		return nil, fmt.Errorf("assembly %d not found", payload.AssemblyVersionID)
	}

	assemblyID := entity.FormatAssemblyID(payload.VersionID, payload.AssemblyVersionID)

	cmd := exec.CommandContext(ctx, setupJBrowse2GFFScript,
		payload.GenomicGFFPath,
		assemblyID,
		payload.DisplayLabel,
		payload.GeneIDKey,
		geneLinkBase(asm.InfoURL),
		strconv.Itoa(payload.TrimPrefixChars),
		strconv.Itoa(payload.TrimSuffixChars),
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("%s script failed: %w\noutput: %s", entity.JobTypeGenomicGFFSetupJBrowse2, err, out)
	}

	log.Ctx(ctx).Info().
		Uint64("jobID", job.ID).
		Str("assemblyID", assemblyID).
		Str("scriptOutput", string(out)).
		Msgf("%s completed successfully", entity.JobTypeGenomicGFFSetupJBrowse2)

	return nil, nil
}

// OnComplete promotes this assembly's JBrowse2 view when its version is the
// current default and rebuilds the assembly's track order. Both are
// best-effort; errors are logged, never returned.
func (h *SetupGFFJBrowse2Handler) OnComplete(ctx context.Context, job entity.Job, _ json.RawMessage) error {
	promoteAssemblyViewIfDefault(ctx, h.appSettingsRepo, h.viewPromoter, job)
	reorderAssemblyTracksBestEffort(ctx, h.jobRepo, job)
	return nil
}

// geneLinkBaseEscaper percent-encodes the characters that setup_jbrowse2_gff.sh
// cannot embed: it puts the link base inside a single-quoted JEXL string and an
// unquoted href, and URL validation lets these through. "%" is left alone, so
// an already-encoded URL is not encoded twice.
var geneLinkBaseEscaper = strings.NewReplacer(
	"'", "%27", `"`, "%22", "<", "%3C", ">", "%3E", `\`, "%5C", " ", "%20",
)

// geneLinkBase is the prefix the script prepends to each gene ID in the
// annotation track's detail link. The assembly's info_url is its site root, so
// the link is "<info_url>/details/<geneID>"; a trailing slash on info_url is
// dropped so the path never doubles. Empty when the assembly has none, and the
// script then adds no link.
func geneLinkBase(infoURL *string) string {
	if infoURL == nil {
		return ""
	}
	base := strings.TrimRight(*infoURL, "/")
	if base == "" {
		return ""
	}
	return geneLinkBaseEscaper.Replace(base + "/details/")
}

// tryEnqueueGFFSetupJBrowse2 looks up the latest done GENOMIC.GFF job for this
// assembly and, if found and not already queued, enqueues
// GENOMIC.GFF:SETUP_JBROWSE2. Scoped to assemblyVersionID (not versionID) so
// a different assembly's GFF within the same Database Version is never
// mistakenly picked up here.
func tryEnqueueGFFSetupJBrowse2(ctx context.Context, jobRepo IJobRepository, versionID, assemblyVersionID uint64) error {
	doneGFFJobs, err := jobRepo.FindDoneByAssemblyVersionAndTypes(ctx, assemblyVersionID, []string{entity.JobTypeGenomicGFF})
	if err != nil {
		return fmt.Errorf("failed to find done %s jobs: %w", entity.JobTypeGenomicGFF, err)
	}
	if len(doneGFFJobs) == 0 {
		return nil // no GFF uploaded yet
	}

	// Pick the latest done GFF job (highest ID = most recent upload).
	latest := doneGFFJobs[0]
	for _, j := range doneGFFJobs[1:] {
		if j.ID > latest.ID {
			latest = j
		}
	}

	if latest.FileID == nil {
		return nil
	}

	// A GFF being deleted keeps its record until its delete job is done.
	// Setting its track up now would add it back after that job removed it.
	deleting, err := jobRepo.HasActiveJobOfTypeForFile(ctx, *latest.FileID, entity.JobTypeGenomicGFFDelete)
	if err != nil {
		return fmt.Errorf("failed to check for a %s job: %w", entity.JobTypeGenomicGFFDelete, err)
	}
	if deleting {
		return nil
	}

	exists, err := jobRepo.HasNonFailedJobOfTypeForFile(ctx, *latest.FileID, entity.JobTypeGenomicGFFSetupJBrowse2)
	if err != nil {
		return fmt.Errorf("failed to check existing %s job: %w", entity.JobTypeGenomicGFFSetupJBrowse2, err)
	}
	if exists {
		return nil
	}

	var p jobpayload.GenomicGFFPayload
	if err := json.Unmarshal(*latest.Payload, &p); err != nil {
		return fmt.Errorf("failed to unmarshal %s job payload: %w", entity.JobTypeGenomicGFF, err)
	}

	rawPayload, err := json.Marshal(jobpayload.SetupJBrowse2GFFPayload{
		VersionID:         versionID,
		AssemblyVersionID: assemblyVersionID,
		DisplayLabel:      p.DisplayLabel,
		GenomicGFFPath:    p.FilePath,
		GeneIDKey:         p.GeneIDKey,
		TrimPrefixChars:   p.TrimPrefixChars,
		TrimSuffixChars:   p.TrimSuffixChars,
	})
	if err != nil {
		return fmt.Errorf("failed to marshal %s payload: %w", entity.JobTypeGenomicGFFSetupJBrowse2, err)
	}

	rp := json.RawMessage(rawPayload)
	now := time.Now().UTC()
	j := &entity.Job{
		VersionID:         versionID,
		AssemblyVersionID: &assemblyVersionID,
		FileID:            latest.FileID,
		Type:              entity.JobTypeGenomicGFFSetupJBrowse2,
		Description:       entity.JobDescriptions[entity.JobTypeGenomicGFFSetupJBrowse2],
		Payload:           &rp,
		Status:            entity.JobStatusPending,
		CreatedAt:         now,
		UpdatedAt:         now,
	}

	if err := jobRepo.Create(ctx, j); err != nil {
		return fmt.Errorf("failed to create %s job: %w", entity.JobTypeGenomicGFFSetupJBrowse2, err)
	}

	log.Ctx(ctx).Info().
		Uint64("jobID", j.ID).
		Str("gffFileID", *latest.FileID).
		Msgf("%s job enqueued", entity.JobTypeGenomicGFFSetupJBrowse2)

	return nil
}
