package upload

import (
	"regexp"

	"github.com/EMOBase/emobase-genomics/internal/pkg/entity"
)

// allowedFileTypes is the set of accepted values for the fileType metadata field.
var allowedFileTypes = map[string]struct{}{
	entity.FileTypeGenomicFNA:     {},
	entity.FileTypeGenomicGFF:     {},
	entity.FileTypeRNAFNA:         {},
	entity.FileTypeCDSFNA:         {},
	entity.FileTypeProteinFAA:     {},
	entity.FileTypeOrthologyTSV:   {},
	entity.FileTypeSpeciesSynonym: {},
	entity.FileTypeDsRNACSV:       {},
	entity.FileTypeJBrowseTrack:   {},

	entity.FileTypeOrthologyBundle:    {},
	entity.FileTypeJBrowseTrackBundle: {},
}

// concurrentFileTypes may have several jobs pending/running for the same assembly
// (or version, for orthology), so uploading one is not rejected while another of
// its type is in flight. Each file is processed independently: jbrowse tracks get
// their own track ID, and orthology documents are keyed by file ID inside the
// version's shared index. Bundles only fan out into those two types.
// species.synonym files share the assembly's synonym index under content-based
// document IDs, so where two files hold one gene's ID, name or symbol, whichever
// writes it last keeps it; a GFF's synonym job already runs alongside them so.
var concurrentFileTypes = map[string]struct{}{
	entity.FileTypeJBrowseTrack:       {},
	entity.FileTypeOrthologyTSV:       {},
	entity.FileTypeSpeciesSynonym:     {},
	entity.FileTypeOrthologyBundle:    {},
	entity.FileTypeJBrowseTrackBundle: {},
}

// isVersionScoped reports whether a file type belongs to the whole Database Version
// rather than to one Assembly Version. Such uploads take no "assembly" metadata.
func isVersionScoped(fileType string) bool {
	return fileType == entity.FileTypeOrthologyTSV || fileType == entity.FileTypeOrthologyBundle
}

// fileNamePattern blocks path separators and control characters. Path traversal
// (names starting with "..") is checked separately in the upload handler.
var fileNamePattern = regexp.MustCompile(`^[^\x00-\x1f/\\]{1,255}$`)
