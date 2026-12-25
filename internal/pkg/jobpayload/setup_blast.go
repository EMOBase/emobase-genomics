package jobpayload

// SetupBlastPayload is the JSON payload for SETUP_BLAST jobs.
// FilePath points to the (gzip-compressed) input file for makeblastdb.
// VersionID/AssemblyVersionID identify the assembly (entity.AssemblyVersion)
// whose BLAST database this is; the handler formats them into the opaque
// per-assembly output path (entity.FormatAssemblyID) at build time.
// DisplayLabel is the "{version} — {assembly}" label; SETUP_BLAST appends the
// type label to build the SequenceServer-facing -title.
type SetupBlastPayload struct {
	FilePath          string `json:"file_path"`
	VersionID         uint64 `json:"version_id"`
	AssemblyVersionID uint64 `json:"assembly_version_id"`
	DisplayLabel      string `json:"display_label"`
}
