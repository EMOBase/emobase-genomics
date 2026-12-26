package jobpayload

// PublishBlastPayload is the JSON payload for BLAST:PUBLISH jobs.
// DatabaseName is the flat base name under blast.db_path, e.g. "v2a4-genome".
// TriggerJobID/Action are informational context for the job view.
type PublishBlastPayload struct {
	DatabaseName string `json:"database_name"`
	TriggerJobID uint64 `json:"trigger_job_id,omitempty"`
	Action       string `json:"action,omitempty"`
}
