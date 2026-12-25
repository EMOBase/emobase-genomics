package version

import (
	"context"

	"github.com/EMOBase/emobase-genomics/internal/pkg/entity"
)

type IVersionRepository interface {
	Create(ctx context.Context, v *entity.Version) error
	FindByName(ctx context.Context, name string) (*entity.Version, error)
	List(ctx context.Context, speciesCode string, offset, limit int) ([]entity.Version, error)
	ListPublic(ctx context.Context) ([]entity.Version, error)
	ListNames(ctx context.Context) ([]string, error)
	Count(ctx context.Context, speciesCode string) (int, error)
	Delete(ctx context.Context, id uint64) error
	Archive(ctx context.Context, id uint64, by string) error
	Unarchive(ctx context.Context, id uint64, by string) error
}

type IAppSettingsRepository interface {
	SetDefaultVersion(ctx context.Context, versionID uint64) error
	GetDefaultVersionID(ctx context.Context) (*uint64, error)
}

type IJobRepository interface {
	StatusCountsByAssemblyVersionID(ctx context.Context, assemblyVersionID uint64) (entity.JobStatusCounts, error)
	StatusCountsForSharedJobs(ctx context.Context, versionID uint64) (entity.JobStatusCounts, error)
	FindByVersionID(ctx context.Context, versionID uint64) ([]entity.Job, error)
	FindByAssemblyVersionID(ctx context.Context, assemblyVersionID uint64) ([]entity.Job, error)
	FindByFileIDs(ctx context.Context, fileIDs []string) ([]entity.Job, error)
	Create(ctx context.Context, j *entity.Job) error
	HasActiveJobOfTypeForAssemblyVersion(ctx context.Context, assemblyVersionID uint64, jobType string) (bool, error)
	HasNonDoneJobsForFile(ctx context.Context, fileID string) (bool, error)
	HasActiveJobsByVersionID(ctx context.Context, versionID uint64) (bool, error)
	DeleteByVersionID(ctx context.Context, versionID uint64) error
}

type IUploadFileRepository interface {
	TotalFileSizeByVersionIDs(ctx context.Context, versionIDs []uint64) (map[uint64]int64, error)
	ListByVersionID(ctx context.Context, versionID uint64) ([]entity.UploadFile, error)
	ListByVersionIDAndType(ctx context.Context, versionID uint64, fileType string, offset, limit int) ([]entity.UploadFile, error)
	CountByVersionIDAndType(ctx context.Context, versionID uint64, fileType string) (int, error)
	ListCurrentCompletedSharedByVersionID(ctx context.Context, versionID uint64) ([]entity.UploadFile, error)
	ListCurrentCompletedByAssemblyVersionID(ctx context.Context, assemblyVersionID uint64) ([]entity.UploadFile, error)
	ListByAssemblyVersionID(ctx context.Context, assemblyVersionID uint64) ([]entity.UploadFile, error)
	HardDeleteByVersionID(ctx context.Context, versionID uint64) error
}

type IAssemblyVersionRepository interface {
	ListByVersionID(ctx context.Context, versionID uint64) ([]entity.AssemblyVersion, error)
	DeleteByVersionID(ctx context.Context, versionID uint64) error
}

type IVersionESRepository interface {
	DeleteIndexesByVersion(ctx context.Context, versionName string, versionID uint64) error
}

// IBlastDatabaseClient removes deleted databases' entries from SequenceServer's
// in-memory database list.
type IBlastDatabaseClient interface {
	Unpublish(ctx context.Context, names ...string) error
}
