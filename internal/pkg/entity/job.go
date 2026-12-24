package entity

import (
	"encoding/json"
	"time"
)

type JobStatus string

const (
	JobStatusPending JobStatus = "PENDING"
	JobStatusRunning JobStatus = "RUNNING"
	JobStatusDone    JobStatus = "DONE"
	JobStatusFailed  JobStatus = "FAILED"
)

// Job type constants — must match the values stored in jobs.type.
const (
	JobTypeGenomicGFF         = "GENOMIC.GFF"
	JobTypeRNAFNA             = "RNA.FNA"
	JobTypeCDSFNA             = "CDS.FNA"
	JobTypeProteinFAA         = "PROTEIN.FAA"
	JobTypeOrthologyTSV       = "ORTHOLOGY.TSV"
	JobTypeOrthologyTSVDelete = "ORTHOLOGY.TSV:DELETE"

	JobTypeDsRNACSV = "DSRNA.CSV"

	JobTypeSpeciesSynonym       = "SPECIES.SYNONYM"
	JobTypeSpeciesSynonymDelete = "SPECIES.SYNONYM:DELETE"

	JobTypeJBrowseTrack       = "JBROWSE.TRACK"
	JobTypeJBrowseTrackDelete = "JBROWSE.TRACK:DELETE"

	// DELETE jobs of the one-file-per-assembly types (SingleFileTypes).
	JobTypeGenomicFNADelete = "GENOMIC.FNA:DELETE"
	JobTypeGenomicGFFDelete = "GENOMIC.GFF:DELETE"
	JobTypeRNAFNADelete     = "RNA.FNA:DELETE"
	JobTypeCDSFNADelete     = "CDS.FNA:DELETE"
	JobTypeProteinFAADelete = "PROTEIN.FAA:DELETE"
	JobTypeDsRNACSVDelete   = "DSRNA.CSV:DELETE"

	// BUNDLE jobs extract a bundle archive into child upload files and enqueue
	// one ORTHOLOGY.TSV / JBROWSE.TRACK job per child.
	JobTypeOrthologyBundle    = "ORTHOLOGY.BUNDLE"
	JobTypeJBrowseTrackBundle = "JBROWSE.TRACK.BUNDLE"

	// SETUP_BLAST jobs run makeblastdb to build a SequenceServer-compatible
	// BLAST database from the processed file.
	JobTypeGenomicFNASetupBlast = "GENOMIC.FNA:SETUP_BLAST"
	JobTypeProteinFAASetupBlast = "PROTEIN.FAA:SETUP_BLAST"
	JobTypeRNAFNASetupBlast     = "RNA.FNA:SETUP_BLAST"

	// REMOVE_BLAST jobs delete a stale BLAST database when a released version
	// has no file of the corresponding (optional) type, so the blast server
	// never keeps serving data from an older, superseded version.
	JobTypeGenomicFNARemoveBlast = "GENOMIC.FNA:REMOVE_BLAST"
	JobTypeProteinFAARemoveBlast = "PROTEIN.FAA:REMOVE_BLAST"
	JobTypeRNAFNARemoveBlast     = "RNA.FNA:REMOVE_BLAST"

	// BLAST:RESTART restarts the BLAST server so it stops serving databases
	// removed outside a release: an assembly deleted from the default version.
	// The API cannot restart it (only workers mount the Docker socket).
	JobTypeBlastRestart = "BLAST:RESTART"

	// SETUP_JBROWSE2 jobs build JBrowse2 genome browser tracks.
	// FNA job runs first (add-assembly). GFF job runs after FNA:SETUP_JBROWSE2 is done.
	JobTypeGenomicFNASetupJBrowse2 = "GENOMIC.FNA:SETUP_JBROWSE2"
	JobTypeGenomicGFFSetupJBrowse2 = "GENOMIC.GFF:SETUP_JBROWSE2"
)

// JobDescriptions maps each job type to a human-readable title shown in the UI.
var JobDescriptions = map[string]string{
	JobTypeGenomicGFF:              "Parse genomic GFF file",
	JobTypeRNAFNA:                  "Parse RNA FASTA file",
	JobTypeCDSFNA:                  "Parse CDS FASTA file",
	JobTypeProteinFAA:              "Parse protein FASTA file",
	JobTypeOrthologyTSV:            "Parse orthology TSV file",
	JobTypeOrthologyTSVDelete:      "Delete orthology TSV file",
	JobTypeSpeciesSynonym:          "Parse species synonym file",
	JobTypeSpeciesSynonymDelete:    "Delete species synonym file",
	JobTypeDsRNACSV:                "Parse dsRNA CSV file",
	JobTypeJBrowseTrack:            "Add JBrowse2 track",
	JobTypeJBrowseTrackDelete:      "Remove JBrowse2 track",
	JobTypeGenomicFNADelete:        "Delete genomic FASTA file",
	JobTypeGenomicGFFDelete:        "Delete genomic GFF file",
	JobTypeRNAFNADelete:            "Delete RNA FASTA file",
	JobTypeCDSFNADelete:            "Delete CDS FASTA file",
	JobTypeProteinFAADelete:        "Delete protein FASTA file",
	JobTypeDsRNACSVDelete:          "Delete dsRNA CSV file",
	JobTypeOrthologyBundle:         "Extract orthology bundle",
	JobTypeJBrowseTrackBundle:      "Extract JBrowse2 track bundle",
	JobTypeGenomicFNASetupBlast:    "Setup genome BLAST database",
	JobTypeProteinFAASetupBlast:    "Setup protein BLAST database",
	JobTypeRNAFNASetupBlast:        "Setup RNA BLAST database",
	JobTypeGenomicFNARemoveBlast:   "Remove stale genome BLAST database",
	JobTypeProteinFAARemoveBlast:   "Remove stale protein BLAST database",
	JobTypeRNAFNARemoveBlast:       "Remove stale RNA BLAST database",
	JobTypeBlastRestart:            "Restart BLAST server",
	JobTypeGenomicFNASetupJBrowse2: "Setup JBrowse2 assembly",
	JobTypeGenomicGFFSetupJBrowse2: "Setup JBrowse2 annotation track",
}

type Job struct {
	ID uint64 `db:"id"`
	// VersionID scopes the job to a Database Version and is always set.
	VersionID uint64 `db:"version_id"`
	// AssemblyVersionID scopes the job to one species within that Database
	// Version. It is nil for job types that are shared across every species
	// in the version rather than owned by one assembly (currently only
	// ORTHOLOGY.TSV and its delete variant).
	AssemblyVersionID *uint64          `db:"assembly_version_id"`
	FileID            *string          `db:"file_id"`
	Type              string           `db:"type"`
	Description       string           `db:"description"`
	Payload           *json.RawMessage `db:"payload"`
	Status            JobStatus        `db:"status"`
	ResultMetadata    *json.RawMessage `db:"result_metadata"`
	CreatedAt         time.Time        `db:"created_at"`
	UpdatedAt         time.Time        `db:"updated_at"`
	StartedAt         *time.Time       `db:"started_at"`
	CompletedAt       *time.Time       `db:"completed_at"`
}
