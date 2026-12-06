// Package uploadspec holds per-file-type metadata validation and job
// construction shared by single-file uploads (usecase/upload) and bundle
// extraction (worker BundleHandler), so both paths accept the same metadata and
// enqueue identical jobs.
package uploadspec

import (
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/EMOBase/emobase-genomics/internal/pkg/entity"
	"github.com/EMOBase/emobase-genomics/internal/pkg/jobpayload"
)

// ValidateOrthologyMeta validates the metadata required by orthology.tsv files.
func ValidateOrthologyMeta(meta map[string]string) error {
	if strings.TrimSpace(meta["order"]) == "" {
		return errors.New("orthology.tsv uploads require an \"order\" metadata field")
	}
	if _, err := strconv.Atoi(meta["order"]); err != nil {
		return errors.New("orthology.tsv \"order\" metadata field must be an integer")
	}
	if strings.TrimSpace(meta["algorithm"]) == "" {
		return errors.New("orthology.tsv uploads require an \"algorithm\" metadata field")
	}
	return nil
}

// ValidateJBrowseTrackMeta validates the metadata required by jbrowse.track files.
func ValidateJBrowseTrackMeta(meta map[string]string) error {
	if strings.TrimSpace(meta["trackName"]) == "" {
		return errors.New("jbrowse.track uploads require a \"trackName\" metadata field")
	}
	if _, err := parseTrackBool(meta, "selectInDefaultSession"); err != nil {
		return err
	}
	textIndex, err := parseTrackBool(meta, "textIndex")
	if err != nil {
		return err
	}
	if textIndex && !textIndexable(meta["fileName"]) {
		return errors.New("jbrowse.track \"textIndex\" is only supported for GFF3 (.gff, .gff3) and VCF (.vcf) tracks")
	}
	return nil
}

// textIndexable reports whether `jbrowse text-index` can index a track stored
// under fileName. It reads GFF3 and VCF tracks only, and fails on any other,
// after add_jbrowse_track.sh has already added the track. The .gzip and .gz
// suffixes come off first, as in that script; JBrowse2 reads the extension in
// any case (U.GFF is a GFF3 track).
func textIndexable(fileName string) bool {
	name := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(fileName)), ".gzip")
	switch path.Ext(strings.TrimSuffix(name, ".gz")) {
	case ".gff", ".gff3", ".vcf":
		return true
	}
	return false
}

// parseTrackBool reads an optional jbrowse.track boolean field (selectInDefaultSession,
// textIndex), trimmed. Empty means false. A value strconv.ParseBool cannot read is an
// error, not false: a "yes", or a checkbox's "on", would otherwise leave the track out
// of the default session, or out of text search, with nothing telling the uploader why.
func parseTrackBool(meta map[string]string, field string) (bool, error) {
	v := strings.TrimSpace(meta[field])
	if v == "" {
		return false, nil
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		return false, fmt.Errorf("jbrowse.track %q metadata field must be \"true\" or \"false\"", field)
	}
	return b, nil
}

// NewOrthologyTSVJob builds (but does not persist) an ORTHOLOGY.TSV job. Orthology
// files belong to the whole version, so the job has no assembly.
// meta must already have passed ValidateOrthologyMeta.
func NewOrthologyTSVJob(versionID uint64, fileID, filePath string, meta map[string]string) (*entity.Job, error) {
	order, _ := strconv.Atoi(meta["order"])
	return newJob(versionID, nil, fileID, entity.JobTypeOrthologyTSV, jobpayload.OrthologyTSVPayload{
		UploadFileID: fileID,
		VersionID:    versionID,
		FilePath:     filePath,
		Order:        order,
		Algorithm:    strings.TrimSpace(meta["algorithm"]),
	})
}

// NewJBrowseTrackJob builds (but does not persist) a JBROWSE.TRACK job for the
// given assembly. meta must already have passed ValidateJBrowseTrackMeta.
func NewJBrowseTrackJob(versionID uint64, assemblyVersionID *uint64, fileID, filePath string, meta map[string]string) (*entity.Job, error) {
	if assemblyVersionID == nil {
		return nil, errors.New("jbrowse.track files must belong to an assembly")
	}
	selectInDefaultSession, err := parseTrackBool(meta, "selectInDefaultSession")
	if err != nil {
		return nil, err
	}
	textIndex, err := parseTrackBool(meta, "textIndex")
	if err != nil {
		return nil, err
	}
	return newJob(versionID, assemblyVersionID, fileID, entity.JobTypeJBrowseTrack, jobpayload.JBrowseTrackPayload{
		VersionID:              versionID,
		AssemblyVersionID:      *assemblyVersionID,
		FilePath:               filePath,
		TrackName:              strings.TrimSpace(meta["trackName"]),
		FileID:                 fileID,
		Category:               strings.TrimSpace(meta["category"]),
		SelectInDefaultSession: selectInDefaultSession,
		TextIndex:              textIndex,
	})
}

func newJob(versionID uint64, assemblyVersionID *uint64, fileID, jobType string, payload any) (*entity.Job, error) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal %s payload: %w", jobType, err)
	}
	p := json.RawMessage(raw)
	now := time.Now().UTC()
	return &entity.Job{
		VersionID:         versionID,
		AssemblyVersionID: assemblyVersionID,
		FileID:            &fileID,
		Type:              jobType,
		Description:       entity.JobDescriptions[jobType],
		Payload:           &p,
		Status:            entity.JobStatusPending,
		CreatedAt:         now,
		UpdatedAt:         now,
	}, nil
}

// BundleSpec describes how one bundle file type is extracted into child files.
type BundleSpec struct {
	ChildFileType string
	ChildJobType  string
	// Columns is the manifest.csv header; "fileName" names the archive entry.
	Columns []string
	// OptionalColumns may also appear in the header, but need not: a manifest
	// written before one was added still loads, reading it as empty.
	OptionalColumns []string
	// UniqueColumn, if set, must not repeat across rows of one bundle.
	UniqueColumn string
	Validate     func(meta map[string]string) error
	NewJob       func(versionID uint64, assemblyVersionID *uint64, fileID, filePath string, meta map[string]string) (*entity.Job, error)
}

// ManifestFileName is the archive entry that describes every other entry.
const ManifestFileName = "manifest.csv"

// Bundles maps each bundle file type to its spec.
var Bundles = map[string]BundleSpec{
	entity.FileTypeOrthologyBundle: {
		ChildFileType: entity.FileTypeOrthologyTSV,
		ChildJobType:  entity.JobTypeOrthologyTSV,
		Columns:       []string{"fileName", "order", "algorithm"},
		// No UniqueColumn: order+algorithm form a shared source label
		// ("{order}.{algorithm}"), so several files may legitimately share one.
		Validate: ValidateOrthologyMeta,
		NewJob: func(versionID uint64, _ *uint64, fileID, filePath string, meta map[string]string) (*entity.Job, error) {
			return NewOrthologyTSVJob(versionID, fileID, filePath, meta)
		},
	},
	entity.FileTypeJBrowseTrackBundle: {
		ChildFileType:   entity.FileTypeJBrowseTrack,
		ChildJobType:    entity.JobTypeJBrowseTrack,
		Columns:         []string{"fileName", "trackName", "category", "selectInDefaultSession"},
		OptionalColumns: []string{"textIndex"},
		UniqueColumn:    "trackName",
		Validate:        ValidateJBrowseTrackMeta,
		NewJob:          NewJBrowseTrackJob,
	},
}
