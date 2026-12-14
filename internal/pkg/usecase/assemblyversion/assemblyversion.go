package assemblyversion

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/EMOBase/emobase-genomics/internal/pkg/auth"
	"github.com/EMOBase/emobase-genomics/internal/pkg/blastdb"
	"github.com/EMOBase/emobase-genomics/internal/pkg/entity"
	"github.com/EMOBase/emobase-genomics/internal/pkg/jobpayload"
	ucversion "github.com/EMOBase/emobase-genomics/internal/pkg/usecase/version"
	"github.com/rs/zerolog/log"
)

// deleteJBrowseVersionScript removes one assembly's JBrowse2 assembly,
// tracks, text-search entries, and default-session views, keyed by its
// opaque AssemblyID — despite the "version" in its name (shared with
// usecase/version, which loops it once per assembly for a whole-Database-
// Version delete), it always operates on exactly one assembly identifier.
const deleteJBrowseVersionScript = "/app/scripts/delete_jbrowse_version.sh"

var (
	ErrVersionNotFound              = ucversion.ErrVersionNotFound
	ErrVersionArchived              = ucversion.ErrVersionArchived
	ErrAssemblyVersionNotFound      = errors.New("assembly version not found")
	ErrAssemblyVersionHasActiveJobs = errors.New("assembly version has active jobs")
	ErrNameNoFolder                 = errors.New("name must contain a character other than spaces and dots, since it names the assembly's upload folder")
	ErrDirNameTaken                 = errors.New("another assembly in this version already has this name (or one giving the same folder name)")
	ErrInvalidSpeciesName           = errors.New(`speciesName must be at least two words, the first starting with a letter and the second with 3 letters (e.g. "Tribolium castaneum")`)
	ErrInvalidInfoURL               = fmt.Errorf("infoUrl must be an absolute http or https URL of at most %d characters", maxInfoURLLength)
	ErrImageTooLarge                = fmt.Errorf("image must be at most %d MiB", MaxImageSize>>20)
	ErrUnsupportedImageType         = errors.New("image must be a PNG, JPEG or WebP file")
)

// maxInfoURLLength matches the info_url column.
const maxInfoURLLength = 2048

// MaxImageSize caps an uploaded assembly image.
const MaxImageSize = 5 << 20

// imageExtensions maps each accepted image type, sniffed from the file's own
// bytes, to the extension it is stored with. SVG is left out on purpose: it
// can carry scripts, and nginx serves the image from the site's own origin.
var imageExtensions = map[string]string{
	"image/png":  ".png",
	"image/jpeg": ".jpg",
	"image/webp": ".webp",
}

// validateInfoURL accepts only absolute http(s) URLs. The link is shown on the
// public site, where a javascript: or data: URL would run script when clicked.
func validateInfoURL(raw string) error {
	if len(raw) > maxInfoURLLength {
		return ErrInvalidInfoURL
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return ErrInvalidInfoURL
	}
	return nil
}

// SpeciesCodeFromName derives the 4-letter species code from a scientific
// name: the first letter of the genus, uppercased, and the first 3 letters of
// the species epithet, lowercased ("tribolium castaneum" -> "Tcas"). Words
// after the second (subspecies, strain) are ignored. Only ASCII letters are
// accepted, since the code prefixes gene IDs ("Tcas:TC000001") in search
// results and URLs.
func SpeciesCodeFromName(name string) (string, error) {
	words := strings.Fields(name)
	if len(words) < 2 || len(words[1]) < 3 {
		return "", ErrInvalidSpeciesName
	}
	code := words[0][:1] + words[1][:3]
	for _, r := range code {
		if (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') {
			return "", ErrInvalidSpeciesName
		}
	}
	return strings.ToUpper(code[:1]) + strings.ToLower(code[1:]), nil
}

// AssemblyVersionItem is the list-view representation of an Assembly Version.
type AssemblyVersionItem struct {
	entity.AssemblyVersion
	Status string `json:"status"`
}

type UseCase struct {
	versionRepo         IVersionRepository
	assemblyVersionRepo IAssemblyVersionRepository
	jobRepo             IJobRepository
	uploadFileRepo      IUploadFileRepository
	esRepo              IESRepository
	appSettingsRepo     IAppSettingsRepository
	uploadDir           string
	blastDBPath         string
}

func New(versionRepo IVersionRepository, assemblyVersionRepo IAssemblyVersionRepository, jobRepo IJobRepository, uploadFileRepo IUploadFileRepository, esRepo IESRepository, appSettingsRepo IAppSettingsRepository, uploadDir, blastDBPath string) *UseCase {
	return &UseCase{
		versionRepo:         versionRepo,
		assemblyVersionRepo: assemblyVersionRepo,
		jobRepo:             jobRepo,
		uploadFileRepo:      uploadFileRepo,
		esRepo:              esRepo,
		appSettingsRepo:     appSettingsRepo,
		uploadDir:           uploadDir,
		blastDBPath:         blastDBPath,
	}
}

// CreateAssemblyVersion creates an assembly for a species within a Database Version.
// Every Assembly Version is created identically — there is no auto-assigned
// "primary"/"default" one (§2 of the design doc).
// The species code is derived from speciesName (see SpeciesCodeFromName).
// infoURL is optional; "" leaves it unset.
// unsafeInDirName matches each run of characters an upload folder name does
// not keep: anything but letters, digits, spaces and "._-()". That rules out
// path separators, and characters that would need escaping in a URL.
var unsafeInDirName = regexp.MustCompile(`[^A-Za-z0-9 ._()-]+`)

// AssemblyDirName turns an assembly name into its upload folder name: each run
// of unsafe characters becomes "_", and leading and trailing spaces and dots
// are trimmed ("Tribolium castaneum / Tcas5.2" -> "Tribolium castaneum _
// Tcas5.2"), so it is one folder, never "." or "..", and never hidden.
func AssemblyDirName(name string) (string, error) {
	dir := strings.Trim(unsafeInDirName.ReplaceAllString(name, "_"), " .")
	if dir == "" {
		return "", ErrNameNoFolder
	}
	return dir, nil
}

func (uc *UseCase) CreateAssemblyVersion(ctx context.Context, versionName, name, speciesName, infoURL string) (*entity.AssemblyVersion, error) {
	speciesCode, err := SpeciesCodeFromName(speciesName)
	if err != nil {
		return nil, err
	}
	dirName, err := AssemblyDirName(name)
	if err != nil {
		return nil, err
	}

	var info *string
	if infoURL != "" {
		if err := validateInfoURL(infoURL); err != nil {
			return nil, err
		}
		info = &infoURL
	}

	v, err := uc.versionRepo.FindByName(ctx, versionName)
	if err != nil {
		return nil, err
	}
	if v == nil {
		return nil, ErrVersionNotFound
	}
	if v.IsArchived() {
		return nil, ErrVersionArchived
	}

	// Two assemblies sharing a folder would mix their files, and deleting one
	// would remove the other's. Compared ignoring case, as the database's
	// unique key does, and as a case-insensitive file system would.
	existing, err := uc.assemblyVersionRepo.ListByVersionID(ctx, v.ID)
	if err != nil {
		return nil, err
	}
	for _, e := range existing {
		if strings.EqualFold(e.DirName, dirName) {
			return nil, ErrDirNameTaken
		}
	}

	a := &entity.AssemblyVersion{
		VersionID:   v.ID,
		Name:        name,
		DirName:     dirName,
		SpeciesName: strings.TrimSpace(speciesName),
		SpeciesCode: speciesCode,
		InfoURL:     info,
		CreatedBy:   auth.UsernameFromContext(ctx),
		UpdatedBy:   auth.UsernameFromContext(ctx),
	}

	if err := uc.assemblyVersionRepo.Create(ctx, a); err != nil {
		return nil, err
	}

	return a, nil
}

// ListAssemblyVersions lists every species within a Database Version, along
// with each one's own status.
func (uc *UseCase) ListAssemblyVersions(ctx context.Context, versionName string) ([]AssemblyVersionItem, error) {
	v, err := uc.versionRepo.FindByName(ctx, versionName)
	if err != nil {
		return nil, err
	}
	if v == nil {
		return nil, ErrVersionNotFound
	}

	assemblies, err := uc.assemblyVersionRepo.ListByVersionID(ctx, v.ID)
	if err != nil {
		return nil, err
	}

	items := make([]AssemblyVersionItem, len(assemblies))
	for i, asm := range assemblies {
		counts, err := uc.jobRepo.StatusCountsByAssemblyVersionID(ctx, asm.ID)
		if err != nil {
			return nil, err
		}
		items[i] = AssemblyVersionItem{
			AssemblyVersion: asm,
			Status:          ucversion.ComputeVersionStatus(counts),
		}
	}

	return items, nil
}

// GetAssemblyVersionDetail returns one Assembly Version's detail: its own
// status plus its per-file-type file/job buckets — mirroring
// usecase/version.GetVersionDetail one level down, and reusing the exact same
// builder so both stay consistent.
func (uc *UseCase) GetAssemblyVersionDetail(ctx context.Context, versionName string, assemblyVersionID uint64) (*ucversion.AssemblyVersionDetail, error) {
	_, asm, err := uc.findAssemblyVersion(ctx, versionName, assemblyVersionID)
	if err != nil {
		return nil, err
	}

	return ucversion.BuildAssemblyVersionDetail(ctx, uc.jobRepo, uc.uploadFileRepo, *asm)
}

// findAssemblyVersion loads a Database Version and one of its assemblies. An
// id from another Database Version is not found here, so the URL cannot reach
// across versions.
func (uc *UseCase) findAssemblyVersion(ctx context.Context, versionName string, assemblyVersionID uint64) (*entity.Version, *entity.AssemblyVersion, error) {
	v, err := uc.versionRepo.FindByName(ctx, versionName)
	if err != nil {
		return nil, nil, err
	}
	if v == nil {
		return nil, nil, ErrVersionNotFound
	}

	asm, err := uc.assemblyVersionRepo.FindByID(ctx, assemblyVersionID)
	if err != nil {
		return nil, nil, err
	}
	if asm == nil || asm.VersionID != v.ID {
		return nil, nil, ErrAssemblyVersionNotFound
	}
	return v, asm, nil
}

// findWritableAssemblyVersion is findAssemblyVersion for a change, which an
// archived version takes none of.
func (uc *UseCase) findWritableAssemblyVersion(ctx context.Context, versionName string, assemblyVersionID uint64) (*entity.Version, *entity.AssemblyVersion, error) {
	v, asm, err := uc.findAssemblyVersion(ctx, versionName, assemblyVersionID)
	if err != nil {
		return nil, nil, err
	}
	if v.IsArchived() {
		return nil, nil, ErrVersionArchived
	}
	return v, asm, nil
}

// AssemblyVersionUpdate holds the fields PATCH may change; a nil field is left
// as is. The species fields are not here: the code is copied into every
// indexed document at upload time, so changing it (or the name it is derived
// from) would leave those documents under the old one. Nor is the name: it
// names the assembly's upload folder and its JBrowse2 label.
type AssemblyVersionUpdate struct {
	// InfoURL set to "" clears the link.
	InfoURL *string
}

// UpdateAssemblyVersion applies a partial update to one assembly.
func (uc *UseCase) UpdateAssemblyVersion(ctx context.Context, versionName string, assemblyVersionID uint64, upd AssemblyVersionUpdate) (*entity.AssemblyVersion, error) {
	if upd.InfoURL != nil && *upd.InfoURL != "" {
		if err := validateInfoURL(*upd.InfoURL); err != nil {
			return nil, err
		}
	}

	_, asm, err := uc.findWritableAssemblyVersion(ctx, versionName, assemblyVersionID)
	if err != nil {
		return nil, err
	}

	if upd.InfoURL != nil {
		asm.InfoURL = upd.InfoURL
		if *upd.InfoURL == "" {
			asm.InfoURL = nil
		}
	}
	asm.UpdatedBy = auth.UsernameFromContext(ctx)

	if err := uc.assemblyVersionRepo.Update(ctx, asm); err != nil {
		return nil, err
	}
	return uc.assemblyVersionRepo.FindByID(ctx, asm.ID)
}

// SetAssemblyVersionImage stores an uploaded image for one assembly, replacing
// any previous one. The file goes into the assembly's own upload directory, so
// deleting the assembly or its Database Version removes it too.
func (uc *UseCase) SetAssemblyVersionImage(ctx context.Context, versionName string, assemblyVersionID uint64, image io.ReadSeeker, size int64) (*entity.AssemblyVersion, error) {
	if size > MaxImageSize {
		return nil, ErrImageTooLarge
	}

	v, asm, err := uc.findWritableAssemblyVersion(ctx, versionName, assemblyVersionID)
	if err != nil {
		return nil, err
	}

	head := make([]byte, 512)
	n, err := io.ReadFull(image, head)
	if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) && !errors.Is(err, io.EOF) {
		return nil, err
	}
	ext, ok := imageExtensions[http.DetectContentType(head[:n])]
	if !ok {
		return nil, ErrUnsupportedImageType
	}
	if _, err := image.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}

	dir := filepath.Join(uc.uploadDir, v.Name, asm.DirName)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return nil, err
	}
	// A new name per upload, so a replaced image never reuses a cached URL.
	path := filepath.Join(dir, fmt.Sprintf("image-%d%s", time.Now().UnixNano(), ext))
	if err := writeFile(path, image); err != nil {
		return nil, err
	}

	if err := uc.assemblyVersionRepo.UpdateImagePath(ctx, asm.ID, &path, auth.UsernameFromContext(ctx)); err != nil {
		_ = os.Remove(path)
		return nil, err
	}

	if asm.ImagePath != nil {
		if err := os.Remove(*asm.ImagePath); err != nil && !os.IsNotExist(err) {
			log.Ctx(ctx).Warn().Err(err).Str("path", *asm.ImagePath).Msg("failed to remove replaced assembly image")
		}
	}

	return uc.assemblyVersionRepo.FindByID(ctx, asm.ID)
}

// DeleteAssemblyVersionImage removes one assembly's image. Deleting when there
// is no image succeeds, so the call is safe to repeat.
func (uc *UseCase) DeleteAssemblyVersionImage(ctx context.Context, versionName string, assemblyVersionID uint64) error {
	_, asm, err := uc.findWritableAssemblyVersion(ctx, versionName, assemblyVersionID)
	if err != nil {
		return err
	}
	if asm.ImagePath == nil {
		return nil
	}

	if err := uc.assemblyVersionRepo.UpdateImagePath(ctx, asm.ID, nil, auth.UsernameFromContext(ctx)); err != nil {
		return err
	}
	if err := os.Remove(*asm.ImagePath); err != nil && !os.IsNotExist(err) {
		log.Ctx(ctx).Warn().Err(err).Str("path", *asm.ImagePath).Msg("failed to remove assembly image")
	}
	return nil
}

func writeFile(path string, r io.Reader) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	if _, err := io.Copy(f, r); err != nil {
		_ = f.Close()
		_ = os.Remove(path)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(path)
		return err
	}
	return nil
}

// DeleteAssemblyVersion deletes one assembly from a Database Version: its
// jobs, upload file rows and on-disk files, ES indexes, its JBrowse2
// assembly/tracks, and the assembly_versions row itself. There is no
// orthology-related guard — deleting an assembly never touches the Database
// Version's shared orthology.tsv data, since orthology belongs to no single
// assembly (§2 of the design doc).
func (uc *UseCase) DeleteAssemblyVersion(ctx context.Context, versionName string, assemblyVersionID uint64) error {
	v, asm, err := uc.findWritableAssemblyVersion(ctx, versionName, assemblyVersionID)
	if err != nil {
		return err
	}

	hasActive, err := uc.jobRepo.HasActiveJobsByAssemblyVersionID(ctx, asm.ID)
	if err != nil {
		return err
	}
	if hasActive {
		return ErrAssemblyVersionHasActiveJobs
	}

	// Collect file paths before deleting records so we can remove them from disk.
	files, err := uc.uploadFileRepo.ListByAssemblyVersionID(ctx, asm.ID)
	if err != nil {
		return err
	}

	if err := uc.jobRepo.DeleteByAssemblyVersionID(ctx, asm.ID); err != nil {
		return err
	}

	if err := uc.uploadFileRepo.HardDeleteByAssemblyVersionID(ctx, asm.ID); err != nil {
		return err
	}

	if err := uc.assemblyVersionRepo.Delete(ctx, asm.ID); err != nil {
		return err
	}

	if err := uc.esRepo.DeleteIndexesByAssemblyVersion(ctx, v.Name, asm.AssemblyID()); err != nil {
		log.Ctx(ctx).Warn().Err(err).Str("version", v.Name).Str("assemblyID", asm.AssemblyID()).Msg("failed to delete ES indexes during assembly version delete")
	}

	if out, err := exec.CommandContext(ctx, deleteJBrowseVersionScript, asm.AssemblyID()).CombinedOutput(); err != nil {
		log.Ctx(ctx).Warn().Err(err).Str("assemblyID", asm.AssemblyID()).Str("scriptOutput", string(out)).
			Msg("failed to clean up JBrowse2 data during assembly version delete")
	}

	for _, f := range files {
		if err := os.Remove(f.FilePath); err != nil && !os.IsNotExist(err) {
			log.Ctx(ctx).Warn().Err(err).Str("path", f.FilePath).Msg("failed to remove upload file from disk during assembly version delete")
		}
	}

	assemblyDir := filepath.Join(uc.uploadDir, v.Name, asm.DirName)
	if err := os.RemoveAll(assemblyDir); err != nil {
		log.Ctx(ctx).Warn().Err(err).Str("path", assemblyDir).Msg("failed to remove assembly version directory during delete")
	}

	uc.removeBlastDatabases(ctx, v, asm)
	return nil
}

// removeBlastDatabases removes a deleted assembly's BLAST databases. The blast
// container's version_filter.rb drops databases whose files are gone, so the
// picker stops offering them without a restart. For the default version we
// still enqueue a BLAST:RESTART job (only a worker has the Docker socket) as a
// belt-and-braces measure, since that is the version most searches run
// against. Failures are logged: the assembly is already deleted.
func (uc *UseCase) removeBlastDatabases(ctx context.Context, v *entity.Version, asm *entity.AssemblyVersion) {
	logger := log.Ctx(ctx).With().Str("assemblyID", asm.AssemblyID()).Logger()
	removed, err := blastdb.RemoveAssembly(uc.blastDBPath, asm.AssemblyID())
	if err != nil {
		logger.Warn().Err(err).Msg("failed to remove BLAST databases during assembly version delete")
	}
	if removed == 0 {
		return
	}

	defaultID, err := uc.appSettingsRepo.GetDefaultVersionID(ctx)
	if err != nil {
		logger.Warn().Err(err).Msg("failed to read default version; BLAST not restarted after removing databases")
		return
	}
	if defaultID == nil || *defaultID != v.ID {
		return
	}

	raw, err := json.Marshal(jobpayload.RestartBlastPayload{RemovedAssemblyID: asm.AssemblyID()})
	if err != nil {
		logger.Warn().Err(err).Msg("failed to marshal BLAST restart payload")
		return
	}
	payload := json.RawMessage(raw)
	now := time.Now().UTC()
	job := &entity.Job{
		VersionID:   v.ID,
		Type:        entity.JobTypeBlastRestart,
		Description: entity.JobDescriptions[entity.JobTypeBlastRestart],
		Payload:     &payload,
		Status:      entity.JobStatusPending,
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	if err := uc.jobRepo.Create(ctx, job); err != nil {
		logger.Warn().Err(err).Msg("failed to enqueue BLAST restart; it keeps serving the deleted assembly until its next restart")
	}
}
