package handlers

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"

	"github.com/EMOBase/emobase-genomics/internal/pkg/blastdb"
	"github.com/EMOBase/emobase-genomics/internal/pkg/entity"
	"github.com/EMOBase/emobase-genomics/internal/pkg/indexname"
	"github.com/EMOBase/emobase-genomics/internal/pkg/jobpayload"
	"github.com/rs/zerolog/log"
)

const (
	deleteJBrowseGFFScript      = "/app/scripts/delete_jbrowse_gff.sh"
	deleteJBrowseAssemblyScript = "/app/scripts/delete_jbrowse_version.sh"
)

type IDeleteSingleFileRepository interface {
	FindByID(ctx context.Context, id string) (*entity.UploadFile, error)
	ListByAssemblyVersionID(ctx context.Context, assemblyVersionID uint64) ([]entity.UploadFile, error)
	ListIDsReplacedBy(ctx context.Context, fileID string) ([]string, error)
	SoftDelete(ctx context.Context, id string, deletedBy string) error
}

type IDeleteAssemblyIndexRepository interface {
	DeleteStaleIndexes(ctx context.Context, aliasName, liveIndexName, assemblyKey string) error
}

type IDeleteSequenceRepository interface {
	DeleteReplaced(ctx context.Context, indexName, sequenceType string, replacedFileIDs []string) error
}

type IDeleteSynonymsRepository interface {
	DeleteByFileIDs(ctx context.Context, indexName string, fileIDs []string) error
}

// DeletedFile is what the cleanup steps need to know about a file being deleted.
type DeletedFile struct {
	Version     *entity.Version
	AssemblyKey string
	// FileIDs holds the file and the earlier ones of its type. A replaced file's
	// documents are removed only once the new file's job succeeds, so after a
	// failed replacement the earlier ones are still searchable.
	FileIDs []string
}

func (d DeletedFile) aliasName(indexPrefix, indexType string) string {
	return fmt.Sprintf("%s-%s-%s", indexPrefix, indexType, indexname.FromVersionName(d.Version.Name))
}

// fixedIndexName is the one index an assembly's sequence or synonym files share.
func (d DeletedFile) fixedIndexName(indexPrefix, indexType string) string {
	return fmt.Sprintf("%s-%s-%d", d.aliasName(indexPrefix, indexType), d.AssemblyKey, d.Version.CreatedAt.Unix())
}

// DeleteStep removes one thing built from a file. It must succeed when there is
// nothing left to remove, since a requeued job runs every step again.
type DeleteStep func(ctx context.Context, d DeletedFile) error

// DeleteAssemblyIndexes deletes every index of indexType the assembly has, for
// the types whose uploads each build an index of their own.
func DeleteAssemblyIndexes(repo IDeleteAssemblyIndexRepository, indexPrefix, indexType string) DeleteStep {
	return func(ctx context.Context, d DeletedFile) error {
		// No live index to keep.
		return repo.DeleteStaleIndexes(ctx, d.aliasName(indexPrefix, indexType), "", d.AssemblyKey)
	}
}

func DeleteSequences(repo IDeleteSequenceRepository, indexPrefix, sequenceType string) DeleteStep {
	return func(ctx context.Context, d DeletedFile) error {
		return repo.DeleteReplaced(ctx, d.fixedIndexName(indexPrefix, "sequence"), sequenceType, d.FileIDs)
	}
}

func DeleteSynonyms(repo IDeleteSynonymsRepository, indexPrefix string) DeleteStep {
	return func(ctx context.Context, d DeletedFile) error {
		return repo.DeleteByFileIDs(ctx, d.fixedIndexName(indexPrefix, "synonym"), d.FileIDs)
	}
}

// DeleteBlastDatabase removes the assembly's database of the given suffix. As
// when an assembly is deleted, the BLAST server is restarted only if the
// default version lost a database, and a failed restart is only logged:
// SequenceServer already hides databases whose files are gone. RemoveBlastHandler
// must not be used for this: it ends by making the version the default.
func DeleteBlastDatabase(appSettingsRepo IAppSettingsRepository, blastDBPath, dbSuffix, containerName string) DeleteStep {
	return func(ctx context.Context, d DeletedFile) error {
		removed, err := blastdb.RemoveDatabase(blastDBPath, d.AssemblyKey, dbSuffix)
		if err != nil {
			return fmt.Errorf("failed to remove BLAST database: %w", err)
		}
		if removed == 0 || containerName == "" {
			return nil
		}
		defaultID, err := appSettingsRepo.GetDefaultVersionID(ctx)
		if err != nil {
			return fmt.Errorf("failed to read default version: %w", err)
		}
		if defaultID == nil || *defaultID != d.Version.ID {
			return nil
		}
		if err := restartDockerContainer(ctx, containerName); err != nil {
			log.Ctx(ctx).Warn().Err(err).Str("container", containerName).Msg("failed to restart blast container after deleting a database")
		}
		return nil
	}
}

// DeleteJBrowseAnnotation removes the annotation track made from a genomic.gff.
func DeleteJBrowseAnnotation() DeleteStep { return runAssemblyScript(deleteJBrowseGFFScript) }

// DeleteJBrowseAssembly removes the JBrowse2 assembly made from a genomic.fna,
// with every track on it. The API refuses to delete a genomic.fna while the
// assembly has any.
func DeleteJBrowseAssembly() DeleteStep { return runAssemblyScript(deleteJBrowseAssemblyScript) }

func runAssemblyScript(script string) DeleteStep {
	return func(ctx context.Context, d DeletedFile) error {
		out, err := exec.CommandContext(ctx, script, d.AssemblyKey).CombinedOutput()
		if err != nil {
			return fmt.Errorf("%s failed: %w\noutput: %s", script, err, out)
		}
		return nil
	}
}

// DeleteSingleFileHandler deletes an assembly's file of a one-file-per-assembly
// type (entity.SingleFileTypes): first what was built from it, by its steps,
// then the stored file, then its record.
type DeleteSingleFileHandler struct {
	uploadFileRepo IDeleteSingleFileRepository
	versionRepo    IVersionRepository
	steps          []DeleteStep
}

func NewDeleteSingleFileHandler(uploadFileRepo IDeleteSingleFileRepository, versionRepo IVersionRepository, steps ...DeleteStep) *DeleteSingleFileHandler {
	return &DeleteSingleFileHandler{uploadFileRepo: uploadFileRepo, versionRepo: versionRepo, steps: steps}
}

func (h *DeleteSingleFileHandler) Handle(ctx context.Context, job entity.Job) (json.RawMessage, error) {
	var payload jobpayload.DeleteFilePayload
	if err := json.Unmarshal(*job.Payload, &payload); err != nil {
		return nil, fmt.Errorf("failed to unmarshal %s payload: %w", job.Type, err)
	}

	f, err := h.uploadFileRepo.FindByID(ctx, payload.UploadFileID)
	if err != nil {
		return nil, fmt.Errorf("failed to look up upload file: %w", err)
	}
	if f == nil {
		// The record goes last, so a worker that died right after left nothing to do.
		log.Ctx(ctx).Info().Uint64("jobID", job.ID).Str("fileID", payload.UploadFileID).Msg("file is already deleted")
		return nil, nil
	}
	if f.AssemblyVersionID == nil {
		return nil, fmt.Errorf("upload file %q has no assembly", f.ID)
	}

	version, err := h.versionRepo.FindByID(ctx, f.VersionID)
	if err != nil {
		return nil, fmt.Errorf("failed to look up version: %w", err)
	}
	if version == nil {
		return nil, fmt.Errorf("version %d not found", f.VersionID)
	}
	earlier, err := h.uploadFileRepo.ListIDsReplacedBy(ctx, f.ID)
	if err != nil {
		return nil, fmt.Errorf("failed to list earlier files: %w", err)
	}

	d := DeletedFile{
		Version:     version,
		AssemblyKey: entity.FormatAssemblyID(f.VersionID, *f.AssemblyVersionID),
		FileIDs:     append([]string{f.ID}, earlier...),
	}
	for _, step := range h.steps {
		if err := step(ctx, d); err != nil {
			return nil, err
		}
	}
	return nil, h.removeStored(ctx, *f, payload.DeletedBy)
}

// removeStored removes f and any earlier file of its type still there (one a
// job was reading when it was replaced), which would otherwise become the
// assembly's current file again. The path of any other file is left alone: a
// file uploaded since may have taken a deleted one's name. f's record goes
// last, since a requeued job stops once it is gone.
func (h *DeleteSingleFileHandler) removeStored(ctx context.Context, f entity.UploadFile, deletedBy string) error {
	files, err := h.uploadFileRepo.ListByAssemblyVersionID(ctx, *f.AssemblyVersionID)
	if err != nil {
		return fmt.Errorf("failed to list assembly files: %w", err)
	}
	var doomed []entity.UploadFile
	keep := make(map[string]bool)
	for _, other := range files {
		switch {
		case other.ID == f.ID || other.UploadStatus != entity.UploadStatusCompleted:
		case other.FileType == f.FileType && !other.CreatedAt.After(f.CreatedAt):
			doomed = append(doomed, other)
		default:
			keep[other.FilePath] = true
		}
	}
	for _, d := range append(doomed, f) {
		if !keep[d.FilePath] {
			if err := os.Remove(d.FilePath); err != nil && !os.IsNotExist(err) {
				return fmt.Errorf("failed to remove stored file: %w", err)
			}
		}
		if err := h.uploadFileRepo.SoftDelete(ctx, d.ID, deletedBy); err != nil {
			return fmt.Errorf("failed to soft-delete upload file record: %w", err)
		}
	}
	return nil
}
