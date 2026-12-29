package upload

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/EMOBase/emobase-genomics/internal/pkg/auth"
	"github.com/EMOBase/emobase-genomics/internal/pkg/entity"
	"github.com/EMOBase/emobase-genomics/internal/pkg/jobpayload"
	"github.com/EMOBase/emobase-genomics/internal/pkg/uploadspec"
	synonymparser "github.com/EMOBase/emobase-genomics/internal/pkg/usecase/synonym/parser"
	"github.com/rs/zerolog/log"
	"github.com/tus/tusd/v2/pkg/filelocker"
	"github.com/tus/tusd/v2/pkg/filestore"
	tusd "github.com/tus/tusd/v2/pkg/handler"
)

type UseCase struct {
	Handler             http.Handler
	tusHandler          *tusd.Handler
	uploadDir           string
	versionRepo         IVersionRepository
	assemblyVersionRepo IAssemblyVersionRepository
	jobRepo             IJobRepository
	uploadRepo          IUploadFileRepository
}

func New(
	uploadDir string,
	tusBasePath string,
	staleUploadAge time.Duration,
	versionRepo IVersionRepository,
	assemblyVersionRepo IAssemblyVersionRepository,
	jobRepo IJobRepository,
	uploadRepo IUploadFileRepository,
) (*UseCase, error) {
	store := filestore.New(uploadDir)
	locker := filelocker.New(uploadDir)

	composer := tusd.NewStoreComposer()
	store.UseIn(composer)
	locker.UseIn(composer)

	uc := &UseCase{
		uploadDir:           uploadDir,
		versionRepo:         versionRepo,
		assemblyVersionRepo: assemblyVersionRepo,
		jobRepo:             jobRepo,
		uploadRepo:          uploadRepo,
	}

	handler, err := tusd.NewHandler(tusd.Config{
		BasePath:                  tusBasePath,
		StoreComposer:             composer,
		DisableDownload:           true,
		NotifyCreatedUploads:      true,
		PreUploadCreateCallback:   uc.handlePreUploadCreate,
		PreFinishResponseCallback: uc.handlePreFinish,
		RespectForwardedHeaders:   true,
	})
	if err != nil {
		log.Error().Err(err).Msg("unable to create tusd handler")
		return nil, err
	}

	uc.tusHandler = handler
	uc.Handler = handler

	go uc.processEvents()

	if staleUploadAge > 0 {
		go uc.runStaleCleanup(staleUploadAge)
	}

	return uc, nil
}

func (uc *UseCase) handlePreUploadCreate(hook tusd.HookEvent) (tusd.HTTPResponse, tusd.FileInfoChanges, error) {
	meta := hook.Upload.MetaData

	// 1. Validate fileType.
	fileType := meta["fileType"]
	if _, ok := allowedFileTypes[fileType]; !ok {
		allowed := make([]string, 0, len(allowedFileTypes))
		for k := range allowedFileTypes {
			allowed = append(allowed, k)
		}
		return tusd.HTTPResponse{}, tusd.FileInfoChanges{}, uploadError(http.StatusBadRequest,
			fmt.Sprintf("invalid fileType %q, must be one of: %s", fileType, strings.Join(allowed, ", ")))
	}

	// 2. Validate fileName.
	fileName := meta["fileName"]
	if !fileNamePattern.MatchString(fileName) {
		return tusd.HTTPResponse{}, tusd.FileInfoChanges{}, uploadError(http.StatusBadRequest,
			"invalid fileName: must be 1–255 characters and must not contain path separators or control characters")
	}

	// 3. Reject files whose extension does not fit the file type before any data
	// is stored. A bundle is a .tar.gz or .zip archive (a plain gzip holds only
	// one file); every other type is a single gzip file.
	lower := strings.ToLower(fileName)
	if _, isBundle := uploadspec.Bundles[fileType]; isBundle {
		if !strings.HasSuffix(lower, ".tar.gz") && !strings.HasSuffix(lower, ".zip") {
			return tusd.HTTPResponse{}, tusd.FileInfoChanges{}, uploadError(http.StatusBadRequest,
				fmt.Sprintf("%s uploads must be a .tar.gz or .zip archive", fileType))
		}
	} else if !strings.HasSuffix(lower, ".gz") && !strings.HasSuffix(lower, ".gzip") {
		return tusd.HTTPResponse{}, tusd.FileInfoChanges{}, uploadError(http.StatusBadRequest,
			"only gzip files are accepted (.gz or .gzip)")
	}

	// 4. Validate file-type-specific metadata fields.
	if fileType == entity.FileTypeOrthologyTSV {
		if err := uploadspec.ValidateOrthologyMeta(meta); err != nil {
			return tusd.HTTPResponse{}, tusd.FileInfoChanges{}, uploadError(http.StatusBadRequest, err.Error())
		}
	}
	if fileType == entity.FileTypeGenomicGFF {
		if strings.TrimSpace(meta["geneIDKey"]) == "" {
			return tusd.HTTPResponse{}, tusd.FileInfoChanges{}, uploadError(http.StatusBadRequest,
				"genomic.gff uploads require a \"geneIDKey\" metadata field")
		}
		if _, err := strconv.Atoi(meta["trimPrefixChars"]); err != nil {
			return tusd.HTTPResponse{}, tusd.FileInfoChanges{}, uploadError(http.StatusBadRequest,
				"genomic.gff \"trimPrefixChars\" metadata field must be an integer")
		}
		if _, err := strconv.Atoi(meta["trimSuffixChars"]); err != nil {
			return tusd.HTTPResponse{}, tusd.FileInfoChanges{}, uploadError(http.StatusBadRequest,
				"genomic.gff \"trimSuffixChars\" metadata field must be an integer")
		}
	}
	if fileType == entity.FileTypeJBrowseTrack {
		if err := uploadspec.ValidateJBrowseTrackMeta(meta); err != nil {
			return tusd.HTTPResponse{}, tusd.FileInfoChanges{}, uploadError(http.StatusBadRequest, err.Error())
		}
	}
	if fileType == entity.FileTypeSpeciesSynonym {
		if strings.TrimSpace(meta["species"]) == "" {
			return tusd.HTTPResponse{}, tusd.FileInfoChanges{}, uploadError(http.StatusBadRequest,
				"species.synonym uploads require a \"species\" metadata field")
		}
	}

	// 5. Every file type requires an "assembly" metadata field (the target
	// Assembly Version's id) except the version-scoped orthology types, which are
	// shared across every species in the Database Version.
	if !isVersionScoped(fileType) && strings.TrimSpace(meta["assembly"]) == "" {
		return tusd.HTTPResponse{}, tusd.FileInfoChanges{}, uploadError(http.StatusBadRequest,
			fmt.Sprintf("%q uploads require an \"assembly\" metadata field", fileType))
	}

	// 6. Check version exists.
	version, err := uc.versionRepo.FindByName(hook.Context, meta["version"])
	if err != nil {
		log.Ctx(hook.Context).Err(err).Msg("version lookup failed in pre-upload hook")
		return tusd.HTTPResponse{}, tusd.FileInfoChanges{}, err
	}
	if version == nil {
		return tusd.HTTPResponse{}, tusd.FileInfoChanges{}, uploadError(http.StatusBadRequest,
			fmt.Sprintf("version %q not found", meta["version"]))
	}
	if version.IsArchived() {
		return tusd.HTTPResponse{}, tusd.FileInfoChanges{}, uploadError(http.StatusConflict, ErrVersionArchived.Error())
	}

	// 7. Resolve the Assembly Version this upload belongs to, unless this is a
	// version-scoped orthology upload. The id is used rather than the species
	// code, because one Database Version can hold several assemblies of a species.
	var assemblyVersion *entity.AssemblyVersion
	if !isVersionScoped(fileType) {
		assemblyVersionID, err := strconv.ParseUint(strings.TrimSpace(meta["assembly"]), 10, 64)
		if err != nil {
			return tusd.HTTPResponse{}, tusd.FileInfoChanges{}, uploadError(http.StatusBadRequest,
				fmt.Sprintf("\"assembly\" metadata must be an assembly id, got %q", meta["assembly"]))
		}
		assemblyVersion, err = uc.assemblyVersionRepo.FindByID(hook.Context, assemblyVersionID)
		if err != nil {
			log.Ctx(hook.Context).Err(err).Msg("assembly version lookup failed in pre-upload hook")
			return tusd.HTTPResponse{}, tusd.FileInfoChanges{}, err
		}
		if assemblyVersion == nil || assemblyVersion.VersionID != version.ID {
			return tusd.HTTPResponse{}, tusd.FileInfoChanges{}, uploadError(http.StatusBadRequest,
				fmt.Sprintf("assembly %q not found in version %q", meta["assembly"], meta["version"]))
		}
	}

	// 8. Reject if a job is still pending or running on one of this assembly's
	// files of this type, whatever the job's type (a genomic.fna upload's jobs
	// are GENOMIC.FNA:SETUP_JBROWSE2 and GENOMIC.FNA:SETUP_BLAST). Types in
	// concurrentFileTypes are exempt (see its doc comment).
	if _, concurrent := concurrentFileTypes[fileType]; !concurrent {
		hasActive, err := uc.jobRepo.HasActiveJobForFileTypeInAssemblyVersion(hook.Context, assemblyVersion.ID, fileType)
		if err != nil {
			log.Ctx(hook.Context).Err(err).Msg("job lookup failed in pre-upload hook")
			return tusd.HTTPResponse{}, tusd.FileInfoChanges{}, err
		}
		if hasActive {
			return tusd.HTTPResponse{}, tusd.FileInfoChanges{}, uploadError(http.StatusConflict,
				fmt.Sprintf("a job for file type %q is already pending or running for this assembly", fileType))
		}
	}

	// Propagate versionID/assemblyVersionID through metadata so the
	// CreatedUploads handler can use them without a second DB roundtrip.
	newMeta := make(tusd.MetaData, len(meta)+3)
	maps.Copy(newMeta, meta)
	newMeta["_versionID"] = strconv.FormatUint(version.ID, 10)
	if assemblyVersion != nil {
		newMeta["_assemblyVersionID"] = strconv.FormatUint(assemblyVersion.ID, 10)
		newMeta["_assemblySpecies"] = assemblyVersion.SpeciesCode
		newMeta["_assemblyDir"] = assemblyVersion.DirName
		// The JBrowse2 label of the assembly and its annotation track, from the
		// stored names (the lookup of meta["version"] ignores case).
		newMeta["_displayLabel"] = version.Name + " — " + assemblyVersion.Name
	}

	// 9. Refuse an upload that a delete job in progress would undo.
	var assemblyVersionID *uint64
	if assemblyVersion != nil {
		assemblyVersionID = &assemblyVersion.ID
	}
	if conflict, err := uc.racingDeleteConflict(hook.Context, fileType, assemblyVersionID); err != nil {
		log.Ctx(hook.Context).Err(err).Msg("delete job lookup failed in pre-upload hook")
		return tusd.HTTPResponse{}, tusd.FileInfoChanges{}, err
	} else if conflict != "" {
		return tusd.HTTPResponse{}, tusd.FileInfoChanges{}, uploadError(http.StatusConflict, conflict)
	}

	// 10. Files are stored under their uploaded name, so refuse one that would
	// take the place of a stored file it doesn't replace (see storedNameConflict)
	// before any data is sent.
	conflict, err := uc.storedNameConflict(hook.Context, fileType, assemblyVersionID, uc.storedPath(newMeta), fileName)
	if err != nil {
		log.Ctx(hook.Context).Err(err).Msg("stored file lookup failed in pre-upload hook")
		return tusd.HTTPResponse{}, tusd.FileInfoChanges{}, err
	}
	if conflict != "" {
		return tusd.HTTPResponse{}, tusd.FileInfoChanges{}, uploadError(http.StatusConflict, conflict)
	}

	return tusd.HTTPResponse{}, tusd.FileInfoChanges{MetaData: newMeta}, nil
}

// storedNameConflict says why an upload of fileType may not be stored at path,
// or returns "" if it may. Only a file of a one-file-per-assembly type
// (entity.SingleFileTypes) replaces a stored file: an earlier file of its own
// type and name, which the move then overwrites. A file of any other type is a
// file of its own (two tracks both named coverage.bw.gz), so taking the path
// would replace the other file's data, and deleting either would delete both.
// A bundle's archive is stored only until its job has finished.
func (uc *UseCase) storedNameConflict(ctx context.Context, fileType string, assemblyVersionID *uint64, path, fileName string) (string, error) {
	if _, err := os.Stat(path); os.IsNotExist(err) {
		return "", nil
	} else if err != nil {
		return "", err
	}
	if _, isBundle := uploadspec.Bundles[fileType]; isBundle {
		return fmt.Sprintf("a bundle named %q is still being processed; wait until its job finishes, or upload it under another name", fileName), nil
	}
	scope := "this assembly"
	if isVersionScoped(fileType) {
		scope = "this version"
	}
	if !entity.IsSingleFileType(fileType) || assemblyVersionID == nil {
		return fmt.Sprintf("%s already has a file named %q; delete it first, or upload it under another name", scope, fileName), nil
	}
	files, err := uc.uploadRepo.ListByAssemblyVersionID(ctx, *assemblyVersionID)
	if err != nil {
		return "", err
	}
	for _, f := range files {
		if f.FilePath == path && f.FileType != fileType && f.UploadStatus == entity.UploadStatusCompleted {
			return fmt.Sprintf("%s already has a %s file named %q; delete it first, or upload it under another name", scope, f.FileType, fileName), nil
		}
	}
	return "", nil
}

func (uc *UseCase) processEvents() {
	for event := range uc.tusHandler.CreatedUploads {
		uc.onCreated(event)
	}
}

func (uc *UseCase) onCreated(event tusd.HookEvent) {
	upload := event.Upload

	versionID, err := strconv.ParseUint(upload.MetaData["_versionID"], 10, 64)
	if err != nil {
		log.Error().Err(err).Str("uploadID", upload.ID).Msg("missing or invalid _versionID in upload metadata")
		uc.removeUploadFiles(upload.ID)
		return
	}

	assemblyVersionID, err := parseOptionalAssemblyVersionID(upload.MetaData)
	if err != nil {
		log.Error().Err(err).Str("uploadID", upload.ID).Msg("invalid _assemblyVersionID in upload metadata")
		uc.removeUploadFiles(upload.ID)
		return
	}

	creator := auth.UsernameFromContext(event.Context)

	f := &entity.UploadFile{
		ID:                upload.ID,
		VersionID:         versionID,
		AssemblyVersionID: assemblyVersionID,
		FilePath:          uc.storedPath(upload.MetaData),
		FileType:          upload.MetaData["fileType"],
		FileSize:          upload.Size,
		UploadStatus:      entity.UploadStatusUploading,
		CreatedBy:         creator,
	}

	if err := uc.uploadRepo.Create(context.Background(), f); err != nil {
		log.Error().Err(err).Str("uploadID", upload.ID).Msg("failed to create upload_file record, cleaning up")
		uc.removeUploadFiles(upload.ID)
		return
	}

	log.Info().
		Str("uploadID", upload.ID).
		Str("fileType", f.FileType).
		Str("filePath", f.FilePath).
		Msg("upload created, record saved")
}

func (uc *UseCase) handlePreFinish(hook tusd.HookEvent) (tusd.HTTPResponse, error) {
	upload := hook.Upload
	ctx := hook.Context

	srcPath := filepath.Join(uc.uploadDir, upload.ID)
	fileName := upload.MetaData["fileName"]

	// Archiving does not wait for uploads in progress, so one may finish after
	// its version was archived: it is refused, before it changes anything.
	version, err := uc.versionRepo.FindByName(ctx, upload.MetaData["version"])
	if err != nil {
		log.Ctx(ctx).Err(err).Str("uploadID", upload.ID).Msg("version lookup failed in pre-finish hook")
		return uc.discardUnstoredUpload(ctx, upload.ID)
	}
	if version != nil && version.IsArchived() {
		log.Ctx(ctx).Warn().Str("uploadID", upload.ID).Msg("version archived during upload, discarding")
		uc.removeUploadFiles(upload.ID)
		_ = uc.uploadRepo.UpdateStatus(ctx, upload.ID, entity.UploadStatusFailed)
		return tusd.HTTPResponse{}, uploadError(http.StatusConflict, ErrVersionArchived.Error())
	}

	if ok, err := hasArchiveMagic(srcPath, fileName); err != nil {
		log.Ctx(ctx).Err(err).Str("uploadID", upload.ID).Msg("failed to read uploaded file for gzip check")
		uc.removeUploadFiles(upload.ID)
		_ = uc.uploadRepo.UpdateStatus(ctx, upload.ID, entity.UploadStatusFailed)
		return tusd.HTTPResponse{}, err
	} else if !ok {
		log.Ctx(ctx).Warn().Str("uploadID", upload.ID).Msg("uploaded file is not gzip, discarding")
		uc.removeUploadFiles(upload.ID)
		_ = uc.uploadRepo.UpdateStatus(ctx, upload.ID, entity.UploadStatusFailed)
		format := "gzip"
		if isZipName(fileName) {
			format = "zip"
		}
		return tusd.HTTPResponse{}, uploadError(http.StatusUnprocessableEntity, fmt.Sprintf("uploaded file is not a valid %s", format))
	}

	// Checked when the upload was created, and again now: a delete may have been
	// requested meanwhile, and its job would remove this file or its data.
	assemblyVersionID, _ := parseOptionalAssemblyVersionID(upload.MetaData)
	if conflict, err := uc.racingDeleteConflict(ctx, upload.MetaData["fileType"], assemblyVersionID); err != nil {
		log.Ctx(ctx).Err(err).Str("uploadID", upload.ID).Msg("failed to check for delete jobs")
		return uc.discardUnstoredUpload(ctx, upload.ID)
	} else if conflict != "" {
		log.Ctx(ctx).Warn().Str("uploadID", upload.ID).Msg("delete requested during upload, discarding")
		uc.removeUploadFiles(upload.ID)
		_ = uc.uploadRepo.UpdateStatus(ctx, upload.ID, entity.UploadStatusFailed)
		return tusd.HTTPResponse{}, uploadError(http.StatusConflict, conflict)
	}

	dstPath := uc.storedPath(upload.MetaData)
	dstDir := filepath.Dir(dstPath)

	if err := os.MkdirAll(dstDir, 0755); err != nil {
		log.Ctx(ctx).Err(err).Str("dir", dstDir).Msg("failed to create version directory")
		return uc.discardUnstoredUpload(ctx, upload.ID)
	}

	// Checked when the upload was created, and again now: another upload may
	// have been stored under this name meanwhile. A file that replaces the
	// stored one overwrites it here.
	if conflict, err := uc.storedNameConflict(ctx, upload.MetaData["fileType"], assemblyVersionID, dstPath, fileName); err != nil {
		log.Ctx(ctx).Err(err).Str("path", dstPath).Msg("failed to check upload destination")
		return uc.discardUnstoredUpload(ctx, upload.ID)
	} else if conflict != "" {
		log.Ctx(ctx).Warn().Str("uploadID", upload.ID).Str("path", dstPath).Msg("stored file name taken meanwhile, discarding upload")
		uc.removeUploadFiles(upload.ID)
		_ = uc.uploadRepo.UpdateStatus(ctx, upload.ID, entity.UploadStatusFailed)
		return tusd.HTTPResponse{}, uploadError(http.StatusConflict, conflict)
	}

	if err := os.Rename(srcPath, dstPath); err != nil {
		log.Ctx(ctx).Err(err).Str("src", srcPath).Str("dst", dstPath).Msg("failed to move upload")
		return uc.discardUnstoredUpload(ctx, upload.ID)
	}

	if err := os.Remove(filepath.Join(uc.uploadDir, upload.ID+".info")); err != nil {
		log.Ctx(ctx).Warn().Err(err).Msg("failed to remove .info file")
	}

	log.Ctx(ctx).Info().Str("uploadID", upload.ID).Str("path", dstPath).Msg("upload complete, file moved")

	jobs, err := uc.enqueueProcessJob(ctx, upload.ID, upload.MetaData, dstPath)
	if err != nil {
		return tusd.HTTPResponse{}, err
	}

	if err := uc.uploadRepo.UpdateStatus(ctx, upload.ID, entity.UploadStatusCompleted); err != nil {
		log.Ctx(ctx).Warn().Err(err).Str("uploadID", upload.ID).Msg("failed to mark upload file as completed")
	}
	uc.removeReplacedFiles(ctx, upload.ID, upload.MetaData, dstPath)

	idStrs := make([]string, len(jobs))
	for i, j := range jobs {
		idStrs[i] = strconv.FormatUint(j.ID, 10)
	}

	jobsJSON, err := json.Marshal(jobs)
	if err != nil {
		return tusd.HTTPResponse{}, fmt.Errorf("failed to marshal jobs response: %w", err)
	}

	return tusd.HTTPResponse{
		Header: tusd.HTTPHeader{
			"X-Job-IDs": strings.Join(idStrs, ","), // deprecated: use X-Jobs instead
			"X-Jobs":    string(jobsJSON),
		},
	}, nil
}

// discardUnstoredUpload fails a complete upload that could not be moved into
// place. Its staging files must go: until they do, tusd reports the upload as
// complete (Upload-Offset equals Upload-Length), so the client's retry ends in
// "success" without sending anything again, and no job is ever created. The
// status is a 4xx on purpose, although the failure is the server's:
// tus-js-client retries any 5xx and resets its retry count whenever bytes went
// through, so a lasting failure here would re-upload the whole file forever.
func (uc *UseCase) discardUnstoredUpload(ctx context.Context, uploadID string) (tusd.HTTPResponse, error) {
	uc.removeUploadFiles(uploadID)
	_ = uc.uploadRepo.UpdateStatus(ctx, uploadID, entity.UploadStatusFailed)
	return tusd.HTTPResponse{}, uploadError(http.StatusUnprocessableEntity,
		"the server could not store the uploaded file; please contact an administrator")
}

// removeReplacedFiles removes the files that a completed upload of a
// single-file type replaces: every other completed file of that type in its
// assembly, whatever its name. Only the latest completed file of such a type
// is ever read (detail, the GFF to JBrowse2 chain), and stored names
// are tagged with the upload ID, so older files would otherwise pile up on
// disk. A removed file is soft-deleted too, so listings and version sizes stop
// counting it. A file with a pending or running job is kept until the next
// upload of its type, since that job still reads it. Failures are logged and
// never fail the upload, which is already done.
func (uc *UseCase) removeReplacedFiles(ctx context.Context, uploadID string, meta tusd.MetaData, storedPath string) {
	fileType := meta["fileType"]
	if !entity.IsSingleFileType(fileType) {
		return
	}
	logger := log.Ctx(ctx).With().Str("uploadID", uploadID).Str("fileType", fileType).Logger()
	assemblyVersionID, err := parseOptionalAssemblyVersionID(meta)
	if err != nil || assemblyVersionID == nil {
		logger.Warn().Err(err).Msg("no assembly in upload metadata; not removing replaced files")
		return
	}

	// If a newer upload of this type has completed meanwhile, this one is
	// already replaced, and that upload removes the older files.
	latest, err := uc.uploadRepo.FindLatestCompletedByAssemblyVersionAndType(ctx, *assemblyVersionID, fileType)
	if err != nil {
		logger.Warn().Err(err).Msg("failed to look up latest file; not removing replaced files")
		return
	}
	if latest == nil || latest.ID != uploadID {
		return
	}

	files, err := uc.uploadRepo.ListByAssemblyVersionID(ctx, *assemblyVersionID)
	if err != nil {
		logger.Warn().Err(err).Msg("failed to list assembly files; not removing replaced files")
		return
	}
	var replaced []entity.UploadFile
	var ids []string
	for _, f := range files {
		if f.ID != uploadID && f.FileType == fileType && f.UploadStatus == entity.UploadStatusCompleted {
			replaced = append(replaced, f)
			ids = append(ids, f.ID)
		}
	}
	if len(replaced) == 0 {
		return
	}

	jobs, err := uc.jobRepo.FindByFileIDs(ctx, ids)
	if err != nil {
		logger.Warn().Err(err).Msg("failed to look up replaced files' jobs; not removing replaced files")
		return
	}
	inUse := make(map[string]bool)
	for _, j := range jobs {
		if j.Status == entity.JobStatusPending || j.Status == entity.JobStatusRunning {
			inUse[*j.FileID] = true
		}
	}

	// Paths whose file stays: the new file's (a replaced file of the same name
	// had that path, and the move overwrote it) and those of files still in use.
	keep := map[string]bool{storedPath: true}
	for _, f := range replaced {
		if inUse[f.ID] {
			keep[f.FilePath] = true
		}
	}

	deletedBy := auth.UsernameFromContext(ctx)
	for _, f := range replaced {
		if inUse[f.ID] {
			logger.Info().Str("replacedID", f.ID).Msg("replaced file has a pending or running job; keeping it until the next upload of its type")
			continue
		}
		if !keep[f.FilePath] {
			if err := os.Remove(f.FilePath); err != nil && !os.IsNotExist(err) {
				logger.Warn().Err(err).Str("replacedID", f.ID).Str("path", f.FilePath).Msg("failed to remove replaced file")
				continue
			}
		}
		if err := uc.uploadRepo.SoftDelete(ctx, f.ID, deletedBy); err != nil {
			logger.Warn().Err(err).Str("replacedID", f.ID).Msg("removed replaced file but failed to soft-delete its record")
			continue
		}
		logger.Info().Str("replacedID", f.ID).Str("path", f.FilePath).Msg("removed replaced file")
	}
}

func (uc *UseCase) enqueueProcessJob(ctx context.Context, uploadID string, meta tusd.MetaData, filePath string) ([]entity.Job, error) {
	versionID, err := strconv.ParseUint(meta["_versionID"], 10, 64)
	if err != nil {
		return nil, fmt.Errorf("failed to parse _versionID for job creation: %w", err)
	}

	assemblyVersionID, err := parseOptionalAssemblyVersionID(meta)
	if err != nil {
		return nil, err
	}
	assemblySpecies := meta["_assemblySpecies"]
	displayLabel := meta["_displayLabel"]
	if displayLabel == "" { // an upload created before _displayLabel existed
		displayLabel = meta["version"] + " — " + meta["_assemblyName"]
	}

	fileType := meta["fileType"]

	// genomic.fna has no parsing step; enqueue the JBrowse2 assembly setup and
	// its BLAST database build.
	if fileType == entity.FileTypeGenomicFNA {
		job, err := uc.enqueueFNASetupJBrowse2Job(ctx, versionID, assemblyVersionID, uploadID, meta["version"], displayLabel, filePath)
		if err != nil {
			return nil, err
		}
		blastJob, err := uc.enqueueSetupBlastJob(ctx, versionID, assemblyVersionID, uploadID, displayLabel, filePath, entity.JobTypeGenomicFNASetupBlast)
		if err != nil {
			return nil, err
		}
		return []entity.Job{job, *blastJob}, nil
	}

	// species_synonym: parse a species-specific FB synonym file.
	if fileType == entity.FileTypeSpeciesSynonym {
		rawPayload, err := json.Marshal(jobpayload.SpeciesSynonymPayload{
			UploadFileID:      uploadID,
			VersionID:         versionID,
			FilePath:          filePath,
			AssemblyVersionID: *assemblyVersionID,
			Species:           strings.TrimSpace(meta["species"]),
		})
		if err != nil {
			return nil, fmt.Errorf("failed to marshal %s payload: %w", entity.JobTypeSpeciesSynonym, err)
		}
		p := json.RawMessage(rawPayload)
		now := time.Now().UTC()
		job := &entity.Job{
			VersionID:         versionID,
			AssemblyVersionID: assemblyVersionID,
			FileID:            &uploadID,
			Type:              entity.JobTypeSpeciesSynonym,
			Description:       entity.JobDescriptions[entity.JobTypeSpeciesSynonym],
			Payload:           &p,
			Status:            entity.JobStatusPending,
			CreatedAt:         now,
			UpdatedAt:         now,
		}
		if err := uc.jobRepo.Create(ctx, job); err != nil {
			return nil, fmt.Errorf("failed to create %s job: %w", entity.JobTypeSpeciesSynonym, err)
		}
		log.Ctx(ctx).Info().
			Str("uploadID", uploadID).
			Uint64("jobID", job.ID).
			Msg("species.synonym job enqueued")
		return []entity.Job{*job}, nil
	}

	// jbrowse.track: run jbrowse add-track with track-specific metadata.
	if fileType == entity.FileTypeJBrowseTrack {
		job, err := uploadspec.NewJBrowseTrackJob(versionID, assemblyVersionID, uploadID, filePath, meta)
		if err != nil {
			return nil, err
		}
		if err := uc.jobRepo.Create(ctx, job); err != nil {
			return nil, fmt.Errorf("failed to create %s job: %w", entity.JobTypeJBrowseTrack, err)
		}
		log.Ctx(ctx).Info().
			Str("uploadID", uploadID).
			Uint64("jobID", job.ID).
			Msg("jbrowse.track job enqueued")
		return []entity.Job{*job}, nil
	}

	// orthology.tsv: index ortholog groups with the file's order/algorithm.
	if fileType == entity.FileTypeOrthologyTSV {
		job, err := uploadspec.NewOrthologyTSVJob(versionID, uploadID, filePath, meta)
		if err != nil {
			return nil, err
		}
		if err := uc.jobRepo.Create(ctx, job); err != nil {
			return nil, fmt.Errorf("failed to create %s job: %w", entity.JobTypeOrthologyTSV, err)
		}
		log.Ctx(ctx).Info().
			Str("uploadID", uploadID).
			Uint64("jobID", job.ID).
			Msg("orthology.tsv job enqueued")
		return []entity.Job{*job}, nil
	}

	var rawPayload []byte
	switch fileType {
	case entity.FileTypeGenomicGFF:
		trimPrefixChars, _ := strconv.Atoi(meta["trimPrefixChars"])
		trimSuffixChars, _ := strconv.Atoi(meta["trimSuffixChars"])
		rawPayload, err = json.Marshal(jobpayload.GenomicGFFPayload{
			UploadFileID:      uploadID,
			VersionID:         versionID,
			FilePath:          filePath,
			AssemblyVersionID: *assemblyVersionID,
			Species:           assemblySpecies,
			DisplayLabel:      displayLabel,
			GeneIDKey:         strings.TrimSpace(meta["geneIDKey"]),
			TrimPrefixChars:   trimPrefixChars,
			TrimSuffixChars:   trimSuffixChars,
			OldGeneIDKeys:     parseCommaSeparated(meta["oldGeneIDKeys"]),
		})
	default:
		// Bundles also reach here. orthology.bundle has no assembly, and the
		// bundle handler takes its assembly from the bundle row, not this payload.
		var assemblyID uint64
		if assemblyVersionID != nil {
			assemblyID = *assemblyVersionID
		}
		rawPayload, err = json.Marshal(jobpayload.ProcessPayload{
			UploadFileID:      uploadID,
			VersionID:         versionID,
			FilePath:          filePath,
			AssemblyVersionID: assemblyID,
			Species:           assemblySpecies,
		})
	}
	if err != nil {
		return nil, fmt.Errorf("failed to marshal job payload: %w", err)
	}

	payload := json.RawMessage(rawPayload)
	jobType := strings.ToUpper(fileType)
	now := time.Now().UTC()
	job := &entity.Job{
		VersionID:         versionID,
		AssemblyVersionID: assemblyVersionID,
		FileID:            &uploadID,
		Type:              jobType,
		Description:       entity.JobDescriptions[jobType],
		Payload:           &payload,
		Status:            entity.JobStatusPending,
		CreatedAt:         now,
		UpdatedAt:         now,
	}

	if err := uc.jobRepo.Create(ctx, job); err != nil {
		return nil, fmt.Errorf("failed to create process job: %w", err)
	}

	log.Ctx(ctx).Info().
		Str("uploadID", uploadID).
		Str("jobType", job.Type).
		Uint64("jobID", job.ID).
		Msg("process job enqueued")

	jobs := []entity.Job{*job}

	if fileType == entity.FileTypeGenomicGFF {
		trimPrefixChars, _ := strconv.Atoi(meta["trimPrefixChars"])
		trimSuffixChars, _ := strconv.Atoi(meta["trimSuffixChars"])
		synonymJob, err := uc.enqueueSpeciesSynonymJob(ctx, versionID, assemblyVersionID, uploadID, filePath,
			assemblySpecies, strings.TrimSpace(meta["geneIDKey"]),
			trimPrefixChars, trimSuffixChars, parseCommaSeparated(meta["oldGeneIDKeys"]))
		if err != nil {
			return nil, err
		}
		jobs = append(jobs, synonymJob)

		// If GENOMIC.FNA:SETUP_JBROWSE2 is already done, enqueue GFF setup immediately.
		if gffSetupJob, err := uc.tryEnqueueGFFSetupJBrowse2(ctx, versionID, assemblyVersionID, displayLabel, uploadID, filePath); err != nil {
			log.Ctx(ctx).Warn().Err(err).Msgf("failed to check/enqueue %s after %s upload", entity.JobTypeGenomicGFFSetupJBrowse2, entity.JobTypeGenomicGFF)
		} else if gffSetupJob != nil {
			jobs = append(jobs, *gffSetupJob)
		}
	}

	if blastJobType, ok := setupBlastJobTypes[fileType]; ok {
		blastJob, err := uc.enqueueSetupBlastJob(ctx, versionID, assemblyVersionID, uploadID, displayLabel, filePath, blastJobType)
		if err != nil {
			return nil, err
		}
		jobs = append(jobs, *blastJob)
	}

	return jobs, nil
}

// setupBlastJobTypes maps each upload type that has a BLAST database to the
// job type that builds it. The job is enqueued as soon as the upload finishes,
// independently of the release status of the version.
var setupBlastJobTypes = map[string]string{
	entity.FileTypeGenomicFNA: entity.JobTypeGenomicFNASetupBlast,
	entity.FileTypeProteinFAA: entity.JobTypeProteinFAASetupBlast,
	entity.FileTypeRNAFNA:     entity.JobTypeRNAFNASetupBlast,
}

func (uc *UseCase) enqueueSetupBlastJob(ctx context.Context, versionID uint64, assemblyVersionID *uint64, uploadID, displayLabel, filePath, jobType string) (*entity.Job, error) {
	if assemblyVersionID == nil {
		return nil, fmt.Errorf("cannot enqueue %s without an assembly", jobType)
	}

	rawPayload, err := json.Marshal(jobpayload.SetupBlastPayload{
		FilePath:          filePath,
		VersionID:         versionID,
		AssemblyVersionID: *assemblyVersionID,
		DisplayLabel:      displayLabel,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to marshal %s payload: %w", jobType, err)
	}

	p := json.RawMessage(rawPayload)
	now := time.Now().UTC()
	job := &entity.Job{
		VersionID:         versionID,
		AssemblyVersionID: assemblyVersionID,
		FileID:            &uploadID,
		Type:              jobType,
		Description:       entity.JobDescriptions[jobType],
		Payload:           &p,
		Status:            entity.JobStatusPending,
		CreatedAt:         now,
		UpdatedAt:         now,
	}

	if err := uc.jobRepo.Create(ctx, job); err != nil {
		return nil, fmt.Errorf("failed to create %s job: %w", jobType, err)
	}

	log.Ctx(ctx).Info().
		Str("uploadID", uploadID).
		Str("jobType", jobType).
		Uint64("jobID", job.ID).
		Msg("BLAST setup job enqueued")

	return job, nil
}

func (uc *UseCase) enqueueSpeciesSynonymJob(ctx context.Context, versionID uint64, assemblyVersionID *uint64, uploadID, filePath, species, geneIDKey string, trimPrefixChars, trimSuffixChars int, oldGeneIDKeys []string) (entity.Job, error) {
	rawPayload, err := json.Marshal(jobpayload.SpeciesSynonymPayload{
		UploadFileID:      uploadID,
		VersionID:         versionID,
		FilePath:          filePath,
		AssemblyVersionID: *assemblyVersionID,
		Species:           species,
		GeneIDKey:         geneIDKey,
		TrimPrefixChars:   trimPrefixChars,
		TrimSuffixChars:   trimSuffixChars,
		OldGeneIDKeys:     oldGeneIDKeys,
	})
	if err != nil {
		return entity.Job{}, fmt.Errorf("failed to marshal %s payload: %w", entity.JobTypeSpeciesSynonym, err)
	}

	p := json.RawMessage(rawPayload)
	now := time.Now().UTC()
	j := &entity.Job{
		VersionID:         versionID,
		AssemblyVersionID: assemblyVersionID,
		FileID:            &uploadID,
		Type:              entity.JobTypeSpeciesSynonym,
		Description:       entity.JobDescriptions[entity.JobTypeSpeciesSynonym],
		Payload:           &p,
		Status:            entity.JobStatusPending,
		CreatedAt:         now,
		UpdatedAt:         now,
	}

	if err := uc.jobRepo.Create(ctx, j); err != nil {
		return entity.Job{}, fmt.Errorf("failed to create %s job: %w", entity.JobTypeSpeciesSynonym, err)
	}

	log.Ctx(ctx).Info().
		Uint64("jobID", j.ID).
		Str("species", species).
		Msgf("%s job enqueued", entity.JobTypeSpeciesSynonym)

	return *j, nil
}

func (uc *UseCase) enqueueFNASetupJBrowse2Job(ctx context.Context, versionID uint64, assemblyVersionID *uint64, uploadID, versionName, displayLabel, filePath string) (entity.Job, error) {
	rawPayload, err := json.Marshal(jobpayload.SetupJBrowse2FNAPayload{
		VersionID:         versionID,
		AssemblyVersionID: *assemblyVersionID,
		GenomicFNAPath:    filePath,
		DisplayLabel:      displayLabel,
	})
	if err != nil {
		return entity.Job{}, fmt.Errorf("failed to marshal %s payload: %w", entity.JobTypeGenomicFNASetupJBrowse2, err)
	}

	p := json.RawMessage(rawPayload)
	now := time.Now().UTC()
	j := &entity.Job{
		VersionID:         versionID,
		AssemblyVersionID: assemblyVersionID,
		FileID:            &uploadID,
		Type:              entity.JobTypeGenomicFNASetupJBrowse2,
		Description:       entity.JobDescriptions[entity.JobTypeGenomicFNASetupJBrowse2],
		Payload:           &p,
		Status:            entity.JobStatusPending,
		CreatedAt:         now,
		UpdatedAt:         now,
	}

	if err := uc.jobRepo.Create(ctx, j); err != nil {
		return entity.Job{}, fmt.Errorf("failed to create %s job: %w", entity.JobTypeGenomicFNASetupJBrowse2, err)
	}

	log.Ctx(ctx).Info().
		Uint64("jobID", j.ID).
		Str("version", versionName).
		Msgf("%s job enqueued", entity.JobTypeGenomicFNASetupJBrowse2)

	return *j, nil
}

// tryEnqueueGFFSetupJBrowse2 creates a GENOMIC.GFF:SETUP_JBROWSE2 job if
// GENOMIC.FNA:SETUP_JBROWSE2 is done and no non-failed job exists for this GFF file.
// GeneIDKey is read from the GENOMIC.GFF job's payload to keep a single source of truth.
func (uc *UseCase) tryEnqueueGFFSetupJBrowse2(ctx context.Context, versionID uint64, assemblyVersionID *uint64, displayLabel, gffFileID, gffFilePath string) (*entity.Job, error) {
	if assemblyVersionID == nil {
		return nil, nil
	}
	fnaFile, err := uc.uploadRepo.FindLatestCompletedByAssemblyVersionAndType(ctx, *assemblyVersionID, entity.FileTypeGenomicFNA)
	if err != nil {
		return nil, fmt.Errorf("failed to find latest %s file: %w", entity.FileTypeGenomicFNA, err)
	}
	if fnaFile == nil {
		return nil, nil
	}
	done, err := uc.jobRepo.HasDoneJobOfTypeForFile(ctx, fnaFile.ID, entity.JobTypeGenomicFNASetupJBrowse2)
	if err != nil {
		return nil, fmt.Errorf("failed to check %s status: %w", entity.JobTypeGenomicFNASetupJBrowse2, err)
	}
	if !done {
		return nil, nil
	}

	exists, err := uc.jobRepo.HasNonFailedJobOfTypeForFile(ctx, gffFileID, entity.JobTypeGenomicGFFSetupJBrowse2)
	if err != nil {
		return nil, fmt.Errorf("failed to check existing %s job: %w", entity.JobTypeGenomicGFFSetupJBrowse2, err)
	}
	if exists {
		return nil, nil
	}

	gffJob, err := uc.jobRepo.FindLatestByFileAndType(ctx, gffFileID, entity.JobTypeGenomicGFF)
	if err != nil {
		return nil, fmt.Errorf("failed to look up %s job for file: %w", entity.JobTypeGenomicGFF, err)
	}
	var geneIDKey string
	var trimPrefixChars, trimSuffixChars int
	if gffJob != nil && gffJob.Payload != nil {
		var p jobpayload.GenomicGFFPayload
		if err := json.Unmarshal(*gffJob.Payload, &p); err == nil {
			geneIDKey = p.GeneIDKey
			trimPrefixChars = p.TrimPrefixChars
			trimSuffixChars = p.TrimSuffixChars
		}
	}

	rawPayload, err := json.Marshal(jobpayload.SetupJBrowse2GFFPayload{
		VersionID:         versionID,
		AssemblyVersionID: *assemblyVersionID,
		DisplayLabel:      displayLabel,
		GenomicGFFPath:    gffFilePath,
		GeneIDKey:         geneIDKey,
		TrimPrefixChars:   trimPrefixChars,
		TrimSuffixChars:   trimSuffixChars,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to marshal %s payload: %w", entity.JobTypeGenomicGFFSetupJBrowse2, err)
	}

	p := json.RawMessage(rawPayload)
	now := time.Now().UTC()
	j := &entity.Job{
		VersionID:         versionID,
		AssemblyVersionID: assemblyVersionID,
		FileID:            &gffFileID,
		Type:              entity.JobTypeGenomicGFFSetupJBrowse2,
		Description:       entity.JobDescriptions[entity.JobTypeGenomicGFFSetupJBrowse2],
		Payload:           &p,
		Status:            entity.JobStatusPending,
		CreatedAt:         now,
		UpdatedAt:         now,
	}

	if err := uc.jobRepo.Create(ctx, j); err != nil {
		return nil, fmt.Errorf("failed to create %s job: %w", entity.JobTypeGenomicGFFSetupJBrowse2, err)
	}

	log.Ctx(ctx).Info().
		Uint64("jobID", j.ID).
		Str("gffFileID", gffFileID).
		Msgf("%s job enqueued", entity.JobTypeGenomicGFFSetupJBrowse2)

	return j, nil
}

var ErrUploadFileNotFound = errors.New("upload file not found")
var ErrUploadFileNotDeletable = errors.New("this file type does not support deletion")
var ErrUploadFileDeletePending = errors.New("a delete job for this file is already pending or running")
var ErrUploadFileBusy = errors.New("a job that uses this file or its data is still pending or running")
var ErrUploadFileNotCurrent = errors.New("only the assembly's current file of this type can be deleted")
var ErrGenomeHasTracks = errors.New("this assembly still has a genomic.gff or jbrowse.track file; delete those first, or upload a new genomic.fna to replace this one")
var ErrVersionNotFound = errors.New("version not found")
var ErrVersionArchived = errors.New("version is archived; unarchive it first")

var ErrNoTemplate = errors.New("this file type has no template")

// TemplateColumns returns the header of a file type's CSV template: the
// manifest.csv of a bundle, or a species.synonym file of user-defined synonyms.
func (uc *UseCase) TemplateColumns(fileType string) ([]string, error) {
	if fileType == entity.FileTypeSpeciesSynonym {
		return slices.Clone(synonymparser.CustomCSVColumns), nil
	}
	spec, ok := uploadspec.Bundles[fileType]
	if _, accepted := allowedFileTypes[fileType]; !ok || !accepted {
		return nil, ErrNoTemplate
	}
	return slices.Clone(spec.Columns), nil
}

// UploadFileSummary is the API-facing representation of an upload file.
type UploadFileSummary struct {
	ID           string              `json:"id"`
	VersionID    uint64              `json:"versionId"`
	FileType     string              `json:"fileType"`
	FileSize     int64               `json:"fileSize"`
	UploadStatus entity.UploadStatus `json:"uploadStatus"`
	CreatedAt    time.Time           `json:"createdAt"`
	CreatedBy    string              `json:"createdBy"`
	CompletedAt  *time.Time          `json:"completedAt,omitempty"`
}

func (uc *UseCase) ListByVersion(ctx context.Context, versionName string) ([]UploadFileSummary, error) {
	v, err := uc.versionRepo.FindByName(ctx, versionName)
	if err != nil {
		return nil, err
	}
	if v == nil {
		return nil, ErrVersionNotFound
	}

	files, err := uc.uploadRepo.ListByVersionID(ctx, v.ID)
	if err != nil {
		return nil, err
	}

	summaries := make([]UploadFileSummary, len(files))
	for i, f := range files {
		summaries[i] = UploadFileSummary{
			ID:           f.ID,
			VersionID:    f.VersionID,
			FileType:     f.FileType,
			FileSize:     f.FileSize,
			UploadStatus: f.UploadStatus,
			CreatedAt:    f.CreatedAt,
			CreatedBy:    f.CreatedBy,
			CompletedAt:  f.CompletedAt,
		}
	}
	return summaries, nil
}

// deletableFileTypes maps each file type that supports deletion to its delete job type.
var deletableFileTypes = map[string]string{
	entity.FileTypeOrthologyTSV:   entity.JobTypeOrthologyTSVDelete,
	entity.FileTypeJBrowseTrack:   entity.JobTypeJBrowseTrackDelete,
	entity.FileTypeSpeciesSynonym: entity.JobTypeSpeciesSynonymDelete,
	entity.FileTypeGenomicFNA:     entity.JobTypeGenomicFNADelete,
	entity.FileTypeGenomicGFF:     entity.JobTypeGenomicGFFDelete,
	entity.FileTypeRNAFNA:         entity.JobTypeRNAFNADelete,
	entity.FileTypeCDSFNA:         entity.JobTypeCDSFNADelete,
	entity.FileTypeProteinFAA:     entity.JobTypeProteinFAADelete,
	entity.FileTypeDsRNACSV:       entity.JobTypeDsRNACSVDelete,
}

// genomeTrackFileTypes are drawn on the JBrowse2 assembly made from the
// assembly's genomic.fna, so they must not outlive it: nothing adds their
// tracks back when a new genomic.fna is uploaded.
var genomeTrackFileTypes = []string{entity.FileTypeGenomicGFF, entity.FileTypeJBrowseTrack}

// checkSingleFileDeletable says why f, of a one-file-per-assembly type, may not
// be deleted now.
func (uc *UseCase) checkSingleFileDeletable(ctx context.Context, f *entity.UploadFile) error {
	if f.AssemblyVersionID == nil {
		return ErrUploadFileNotDeletable
	}
	assemblyVersionID := *f.AssemblyVersionID

	// What was built from an earlier file is the current one's by now.
	current, err := uc.uploadRepo.FindLatestCompletedByAssemblyVersionAndType(ctx, assemblyVersionID, f.FileType)
	if err != nil {
		return err
	}
	if current == nil || current.ID != f.ID {
		return ErrUploadFileNotCurrent
	}

	busyTypes := []string{f.FileType}
	if f.FileType == entity.FileTypeGenomicFNA {
		files, err := uc.uploadRepo.ListByAssemblyVersionID(ctx, assemblyVersionID)
		if err != nil {
			return err
		}
		for _, other := range files {
			if other.UploadStatus == entity.UploadStatusCompleted && slices.Contains(genomeTrackFileTypes, other.FileType) {
				return ErrGenomeHasTracks
			}
		}
		// A bundle's job still has tracks to add, and an upload's job exists
		// shortly before its file counts as completed above.
		busyTypes = append(busyTypes, entity.FileTypeJBrowseTrackBundle)
		busyTypes = append(busyTypes, genomeTrackFileTypes...)
	}
	for _, fileType := range busyTypes {
		busy, err := uc.jobRepo.HasActiveJobForFileTypeInAssemblyVersion(ctx, assemblyVersionID, fileType)
		if err != nil {
			return err
		}
		if busy {
			return fmt.Errorf("%w: %s", ErrUploadFileBusy, fileType)
		}
	}
	return nil
}

// racingDeleteConflict says why an upload of fileType may not be stored now, or
// returns "" if it may: a pending or running delete job would also remove what
// the upload is about to build. That is one of the assembly's file of the same
// type, or for a JBrowse2 track one of its genomic.fna.
func (uc *UseCase) racingDeleteConflict(ctx context.Context, fileType string, assemblyVersionID *uint64) (string, error) {
	if assemblyVersionID == nil {
		return "", nil
	}
	var deleteJobTypes []string
	if entity.IsSingleFileType(fileType) {
		deleteJobTypes = append(deleteJobTypes, deletableFileTypes[fileType])
	}
	if fileType == entity.FileTypeJBrowseTrackBundle || slices.Contains(genomeTrackFileTypes, fileType) {
		deleteJobTypes = append(deleteJobTypes, entity.JobTypeGenomicFNADelete)
	}
	for _, jobType := range deleteJobTypes {
		deleting, err := uc.jobRepo.HasActiveJobOfTypeForAssemblyVersion(ctx, *assemblyVersionID, jobType)
		if err != nil {
			return "", err
		}
		if deleting {
			return fmt.Sprintf("a %s job is pending or running for this assembly; upload again once it is done", jobType), nil
		}
	}
	return "", nil
}

func (uc *UseCase) DeleteFile(ctx context.Context, id string, deletedBy string) (*entity.Job, error) {
	f, err := uc.uploadRepo.FindByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if f == nil {
		return nil, ErrUploadFileNotFound
	}
	deleteJobType, ok := deletableFileTypes[f.FileType]
	if !ok {
		return nil, ErrUploadFileNotDeletable
	}

	v, err := uc.versionRepo.FindByID(ctx, f.VersionID)
	if err != nil {
		return nil, err
	}
	if v != nil && v.IsArchived() {
		return nil, ErrVersionArchived
	}

	hasActive, err := uc.jobRepo.HasActiveJobOfTypeForFile(ctx, id, deleteJobType)
	if err != nil {
		return nil, err
	}
	if hasActive {
		return nil, ErrUploadFileDeletePending
	}
	// A job still loading the file could index its rows after the delete job is
	// done, with no record left to delete them through.
	fileJobs, err := uc.jobRepo.FindByFileIDs(ctx, []string{id})
	if err != nil {
		return nil, err
	}
	for _, j := range fileJobs {
		if j.Status == entity.JobStatusPending || j.Status == entity.JobStatusRunning {
			return nil, ErrUploadFileBusy
		}
	}
	if entity.IsSingleFileType(f.FileType) {
		if err := uc.checkSingleFileDeletable(ctx, f); err != nil {
			return nil, err
		}
	}

	rawPayload, err := json.Marshal(jobpayload.DeleteFilePayload{
		UploadFileID: id,
		DeletedBy:    deletedBy,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to marshal delete file payload: %w", err)
	}

	p := json.RawMessage(rawPayload)
	now := time.Now().UTC()
	job := &entity.Job{
		VersionID:         f.VersionID,
		AssemblyVersionID: f.AssemblyVersionID,
		FileID:            &id,
		Type:              deleteJobType,
		Description:       entity.JobDescriptions[deleteJobType],
		Payload:           &p,
		Status:            entity.JobStatusPending,
		CreatedAt:         now,
		UpdatedAt:         now,
	}

	if err := uc.jobRepo.Create(ctx, job); err != nil {
		return nil, err
	}
	return job, nil
}

func (uc *UseCase) removeUploadFiles(uploadID string) {
	for _, path := range []string{
		filepath.Join(uc.uploadDir, uploadID),
		filepath.Join(uc.uploadDir, uploadID+".info"),
	} {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			log.Error().Err(err).Str("path", path).Msg("failed to remove upload file during cleanup")
		}
	}
}

func (uc *UseCase) runStaleCleanup(maxAge time.Duration) {
	ticker := time.NewTicker(time.Hour)
	defer ticker.Stop()
	for range ticker.C {
		uc.cleanStaleUploads(maxAge)
	}
}

func (uc *UseCase) cleanStaleUploads(maxAge time.Duration) {
	entries, err := os.ReadDir(uc.uploadDir)
	if err != nil {
		log.Error().Err(err).Msg("stale upload cleanup: failed to read upload dir")
		return
	}

	cutoff := time.Now().Add(-maxAge)
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".info") {
			continue
		}

		info, err := entry.Info()
		if err != nil {
			continue
		}
		if info.ModTime().After(cutoff) {
			continue
		}

		uploadID := strings.TrimSuffix(entry.Name(), ".info")
		log.Warn().Str("uploadID", uploadID).Dur("maxAge", maxAge).Msg("removing stale upload")
		uc.removeUploadFiles(uploadID)
		if err := uc.uploadRepo.UpdateStatus(context.Background(), uploadID, entity.UploadStatusFailed); err != nil {
			log.Error().Err(err).Str("uploadID", uploadID).Msg("stale upload cleanup: failed to update status")
		}
	}
}

// uploadDirFor returns the directory an upload's file should live in:
// {uploadDir}/{versionName}/{assemblyDir}, the assembly's DirName, except the
// version-scoped types (assemblyDir == "") which keep the flat
// {uploadDir}/{versionName} path since they are shared across every assembly
// in the Database Version rather than owned by one.
// storedPath is where an upload's file lives once complete: its folder plus the
// file name it was uploaded under. Creating the upload row, checking the name is
// free and moving the finished file must agree, so all of them call this.
func (uc *UseCase) storedPath(meta tusd.MetaData) string {
	assemblyDir := meta["_assemblyDir"]
	if assemblyDir == "" { // an upload created before _assemblyDir existed
		assemblyDir = meta["_assemblyKey"]
	}
	dir := uc.uploadDirFor(meta["version"], assemblyDir)
	return filepath.Join(dir, filepath.Base(meta["fileName"]))
}

func (uc *UseCase) uploadDirFor(versionName, assemblyDir string) string {
	if assemblyDir == "" {
		return filepath.Join(uc.uploadDir, versionName)
	}
	return filepath.Join(uc.uploadDir, versionName, assemblyDir)
}

// parseOptionalAssemblyVersionID reads "_assemblyVersionID" from upload
// metadata, returning nil if absent (the orthology.tsv case, which has no
// owning assembly).
func parseOptionalAssemblyVersionID(meta tusd.MetaData) (*uint64, error) {
	raw, ok := meta["_assemblyVersionID"]
	if !ok || raw == "" {
		return nil, nil
	}
	id, err := strconv.ParseUint(raw, 10, 64)
	if err != nil {
		return nil, fmt.Errorf("failed to parse _assemblyVersionID: %w", err)
	}
	return &id, nil
}

func parseCommaSeparated(s string) []string {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil
	}
	parts := strings.Split(s, ",")
	result := make([]string, 0, len(parts))
	for _, p := range parts {
		if v := strings.TrimSpace(p); v != "" {
			result = append(result, v)
		}
	}
	return result
}

// isZipName reports whether an upload's file name names a zip archive.
func isZipName(fileName string) bool {
	return strings.HasSuffix(strings.ToLower(fileName), ".zip")
}

// hasArchiveMagic reports whether a file starts with the signature of the format
// its name claims: a zip for .zip bundles, gzip for everything else.
func hasArchiveMagic(filePath, fileName string) (bool, error) {
	f, err := os.Open(filePath)
	if err != nil {
		return false, err
	}
	defer func() { _ = f.Close() }()

	want := []byte{0x1f, 0x8b}
	if isZipName(fileName) {
		want = []byte{'P', 'K', 0x03, 0x04}
	}
	magic := make([]byte, len(want))
	if _, err := io.ReadFull(f, magic); err != nil {
		return false, err
	}
	return bytes.Equal(magic, want), nil
}

// uploadError returns a tusd.Error whose HTTPResponse carries the given status
// code and a JSON body. tusd's sendError only honours the status code when the
// error satisfies errors.As(err, &tusd.Error{}), so returning plain errors.New
// always produces a 500 — this helper fixes that.
func uploadError(statusCode int, message string) tusd.Error {
	return tusd.NewError(
		http.StatusText(statusCode),
		message,
		statusCode,
	)
}
