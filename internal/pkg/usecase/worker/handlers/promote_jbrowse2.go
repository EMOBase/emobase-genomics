package handlers

import (
	"context"

	"github.com/EMOBase/emobase-genomics/internal/pkg/entity"
	"github.com/EMOBase/emobase-genomics/internal/pkg/jbrowse2"
	"github.com/rs/zerolog/log"
)

// promoteAssemblyViewIfDefault promotes the job's assembly view in JBrowse2
// only when the assembly's Database Version is the current default. Promotion
// is best-effort: errors are logged and never fail the upload job.
func promoteAssemblyViewIfDefault(ctx context.Context, appSettingsRepo IAppSettingsRepository, promoter jbrowse2.ViewPromoter, job entity.Job) {
	if job.AssemblyVersionID == nil || appSettingsRepo == nil || promoter == nil {
		return
	}
	defaultID, err := appSettingsRepo.GetDefaultVersionID(ctx)
	if err != nil {
		log.Ctx(ctx).Warn().Err(err).Uint64("jobID", job.ID).
			Msg("failed to read default version for JBrowse2 view promotion")
		return
	}
	if defaultID == nil || *defaultID != job.VersionID {
		return
	}
	assemblyKey := entity.FormatAssemblyID(job.VersionID, *job.AssemblyVersionID)
	if err := promoter.SetDefaultView(ctx, assemblyKey); err != nil {
		log.Ctx(ctx).Warn().Err(err).
			Uint64("jobID", job.ID).
			Str("assemblyID", assemblyKey).
			Msg("failed to promote JBrowse2 default view")
	}
}
