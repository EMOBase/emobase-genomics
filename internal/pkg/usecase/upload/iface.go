package upload

import (
	"context"

	"github.com/EMOBase/emobase-genomics/internal/pkg/entity"
)

type IVersionRepository interface {
	FindByName(ctx context.Context, name string) (*entity.Version, error)
	FindByID(ctx context.Context, id uint64) (*entity.Version, error)
}

type IAssemblyVersionRepository interface {
	FindByID(ctx context.Context, id uint64) (*entity.AssemblyVersion, error)
}

type IJobRepository interface {
	Create(ctx context.Context, j *entity.Job) error
	HasActiveJobOfType(ctx context.Context, versionID uint64, jobType string) (bool, error)
	HasActiveJobOfTypeForAssemblyVersion(ctx context.Context, assemblyVersionID uint64, jobType string) (bool, error)
	HasActiveJobForFileTypeInAssemblyVersion(ctx context.Context, assemblyVersionID uint64, fileType string) (bool, error)
	HasActiveJobOfTypeForFile(ctx context.Context, fileID string, jobType string) (bool, error)
	HasDoneJobOfTypeForFile(ctx context.Context, fileID string, jobType string) (bool, error)
	HasNonFailedJobOfTypeForFile(ctx context.Context, fileID string, jobType string) (bool, error)
	FindLatestByFileAndType(ctx context.Context, fileID string, jobType string) (*entity.Job, error)
	FindByFileIDs(ctx context.Context, fileIDs []string) ([]entity.Job, error)
}

type IUploadFileRepository interface {
	Create(ctx context.Context, f *entity.UploadFile) error
	FindByID(ctx context.Context, id string) (*entity.UploadFile, error)
	ListByVersionID(ctx context.Context, versionID uint64) ([]entity.UploadFile, error)
	UpdateStatus(ctx context.Context, id string, status entity.UploadStatus) error
	SoftDelete(ctx context.Context, id string, deletedBy string) error
	TotalFileSizeByVersionIDs(ctx context.Context, versionIDs []uint64) (map[uint64]int64, error)
	FindLatestCompletedByAssemblyVersionAndType(ctx context.Context, assemblyVersionID uint64, fileType string) (*entity.UploadFile, error)
	ListByAssemblyVersionID(ctx context.Context, assemblyVersionID uint64) ([]entity.UploadFile, error)
}
