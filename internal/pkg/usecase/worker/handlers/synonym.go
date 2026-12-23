package handlers

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/EMOBase/emobase-genomics/internal/pkg/entity"
	"github.com/EMOBase/emobase-genomics/internal/pkg/indexname"
	"github.com/EMOBase/emobase-genomics/internal/pkg/jobpayload"
	synonymparser "github.com/EMOBase/emobase-genomics/internal/pkg/usecase/synonym/parser"
	"github.com/rs/zerolog/log"
)

type ISynonymUseCase interface {
	Load(ctx context.Context, f io.Reader, indexName, fileID string, p synonymparser.ISynonymParser) error
}

type ISynonymRepository interface {
	SetAlias(ctx context.Context, indexName, aliasName, assemblyKey string) error
	DeleteByFileIDs(ctx context.Context, indexName string, fileIDs []string) error
}

type SynonymHandler struct {
	versionRepo    IVersionRepository
	synonymUC      ISynonymUseCase
	synonymRepo    ISynonymRepository
	uploadFileRepo IReplacedFileRepository
	indexPrefix    string
}

func NewSynonymHandler(
	versionRepo IVersionRepository,
	synonymUC ISynonymUseCase,
	synonymRepo ISynonymRepository,
	uploadFileRepo IReplacedFileRepository,
	indexPrefix string,
) *SynonymHandler {
	return &SynonymHandler{
		versionRepo:    versionRepo,
		synonymUC:      synonymUC,
		synonymRepo:    synonymRepo,
		uploadFileRepo: uploadFileRepo,
		indexPrefix:    indexPrefix,
	}
}

func (h *SynonymHandler) Handle(ctx context.Context, job entity.Job) (json.RawMessage, error) {
	var payload jobpayload.SpeciesSynonymPayload
	if err := json.Unmarshal(*job.Payload, &payload); err != nil {
		return nil, fmt.Errorf("failed to unmarshal %s payload: %w", entity.JobTypeSpeciesSynonym, err)
	}

	version, err := h.versionRepo.FindByID(ctx, payload.VersionID)
	if err != nil {
		return nil, fmt.Errorf("failed to look up version: %w", err)
	}
	if version == nil {
		return nil, fmt.Errorf("version %d not found", payload.VersionID)
	}

	aliasName := fmt.Sprintf("%s-synonym-%s", h.indexPrefix, indexname.FromVersionName(version.Name))
	if payload.AssemblyVersionID == 0 {
		return nil, fmt.Errorf("job payload has no assembly_version_id")
	}
	assemblyKey := entity.FormatAssemblyID(payload.VersionID, payload.AssemblyVersionID)
	// Use version.CreatedAt.Unix() instead of time.Now().Unix() to fix the index name,
	// so multiple synonym files uploaded for the same assembly will be indexed into the same ES index.
	indexName := fmt.Sprintf("%s-%s-%d", aliasName, assemblyKey, version.CreatedAt.Unix())

	parser := h.parserForFile(payload)
	if parser == nil {
		return nil, fmt.Errorf("unrecognised synonym file: %q", filepath.Base(payload.FilePath))
	}

	if err := h.loadGzip(ctx, payload.FilePath, indexName, payload.UploadFileID, parser); err != nil {
		return nil, err
	}

	if err := h.synonymRepo.SetAlias(ctx, indexName, aliasName, assemblyKey); err != nil {
		return nil, err
	}

	return nil, nil
}

// parserForFile selects the appropriate parser based on filename prefix/extension.
// *.gff.gz / *.gff3.gz  → GFF3SynonymParser             (any species)
// fb_synonym_*           → FlyBaseSynonymParser          (Dmel fb_synonym files)
// fbgn_fbtr_fbpp_*       → FlyBaseGeneRNAProteinMapParser (Dmel gene/RNA/protein map)
// ib_tc*, dsrna_gene*    → IBTCParser                    (dsRNA-to-gene mapping, any species)
// any other *.csv.gz     → CustomCSVParser               (user-defined synonyms, any species)
func (h *SynonymHandler) parserForFile(payload jobpayload.SpeciesSynonymPayload) synonymparser.ISynonymParser {
	base := strings.ToLower(filepath.Base(payload.FilePath))
	switch {
	case strings.HasSuffix(base, ".gff.gz") || strings.HasSuffix(base, ".gff3.gz"):
		return synonymparser.NewGFF3SynonymParser(payload.Species, payload.GeneIDKey, payload.TrimPrefixChars, payload.TrimSuffixChars, payload.OldGeneIDKeys)
	case strings.HasPrefix(base, "fb_synonym_"):
		return synonymparser.NewFlyBaseSynonymParser(payload.Species)
	case strings.HasPrefix(base, "fbgn_fbtr_fbpp_"):
		return synonymparser.NewFlyBaseGeneRNAProteinMapParser(payload.Species)
	case strings.HasPrefix(base, "ib_tc"), strings.HasPrefix(base, "dsrna_gene"):
		return synonymparser.NewIBTCParser(payload.Species)
	case strings.HasSuffix(base, ".csv.gz"), strings.HasSuffix(base, ".csv.gzip"):
		return synonymparser.NewCustomCSVParser(payload.Species)
	default:
		return nil
	}
}

// OnComplete removes the synonyms of the GFF files this one replaced, now that
// its own are indexed. All of an assembly's synonym files share one index, and
// a re-uploaded GFF rewrites only the synonyms it still has, so the replaced
// GFF's other synonyms (removed genes, dropped names) would otherwise stay
// searchable. A species.synonym file replaces nothing: every one stays.
func (h *SynonymHandler) OnComplete(ctx context.Context, job entity.Job, _ json.RawMessage) error {
	var payload jobpayload.SpeciesSynonymPayload
	if err := json.Unmarshal(*job.Payload, &payload); err != nil {
		return fmt.Errorf("failed to unmarshal %s payload: %w", entity.JobTypeSpeciesSynonym, err)
	}
	f, err := h.uploadFileRepo.FindByID(ctx, payload.UploadFileID)
	if err != nil {
		return fmt.Errorf("failed to look up upload file: %w", err)
	}
	if f == nil || !entity.IsSingleFileType(f.FileType) {
		return nil
	}
	replaced, err := h.uploadFileRepo.ListIDsReplacedBy(ctx, payload.UploadFileID)
	if err != nil {
		return fmt.Errorf("failed to list replaced files: %w", err)
	}
	if len(replaced) == 0 {
		return nil
	}

	version, err := h.versionRepo.FindByID(ctx, payload.VersionID)
	if err != nil || version == nil {
		return fmt.Errorf("failed to look up version %d: %v", payload.VersionID, err)
	}
	aliasName := fmt.Sprintf("%s-synonym-%s", h.indexPrefix, indexname.FromVersionName(version.Name))
	indexName := fmt.Sprintf("%s-%s-%d", aliasName, entity.FormatAssemblyID(payload.VersionID, payload.AssemblyVersionID), version.CreatedAt.Unix())
	if err := h.synonymRepo.DeleteByFileIDs(ctx, indexName, replaced); err != nil {
		return fmt.Errorf("failed to delete replaced synonyms from %s: %w", indexName, err)
	}
	return nil
}

// OnFailure removes any partially-inserted ES records for the file so the index
// is not left in a dirty state. The last ones were indexed just before the
// failure, so it needs DeleteByFileIDs, which refreshes the index to see them.
func (h *SynonymHandler) OnFailure(ctx context.Context, job entity.Job, _ error) error {
	var payload jobpayload.SpeciesSynonymPayload
	if err := json.Unmarshal(*job.Payload, &payload); err != nil {
		log.Ctx(ctx).Warn().Err(err).Msg("failed to unmarshal synonym payload in OnFailure; skipping cleanup")
		return nil
	}

	version, err := h.versionRepo.FindByID(ctx, payload.VersionID)
	if err != nil || version == nil {
		log.Ctx(ctx).Warn().Err(err).Uint64("versionID", payload.VersionID).Msg("failed to look up version in OnFailure; skipping cleanup")
		return nil
	}

	aliasName := fmt.Sprintf("%s-synonym-%s", h.indexPrefix, indexname.FromVersionName(version.Name))
	indexName := fmt.Sprintf("%s-%s-%d", aliasName, entity.FormatAssemblyID(payload.VersionID, payload.AssemblyVersionID), version.CreatedAt.Unix())

	if err := h.synonymRepo.DeleteByFileIDs(ctx, indexName, []string{payload.UploadFileID}); err != nil {
		log.Ctx(ctx).Warn().Err(err).
			Str("indexName", indexName).
			Str("fileID", payload.UploadFileID).
			Msg("failed to clean up synonym records after job failure")
	}
	return nil
}

func (h *SynonymHandler) loadGzip(ctx context.Context, path, indexName, fileID string, parser synonymparser.ISynonymParser) error {
	f, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("failed to open file %q: %w", path, err)
	}
	defer func() { _ = f.Close() }()

	gr, err := gzip.NewReader(f)
	if err != nil {
		return fmt.Errorf("failed to create gzip reader for %q: %w", path, err)
	}
	defer func() { _ = gr.Close() }()

	return h.synonymUC.Load(ctx, gr, indexName, fileID, parser)
}
