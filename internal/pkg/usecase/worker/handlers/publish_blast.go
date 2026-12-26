package handlers

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/EMOBase/emobase-genomics/internal/pkg/entity"
	"github.com/EMOBase/emobase-genomics/internal/pkg/jobpayload"
	"github.com/rs/zerolog/log"
)

// PublishBlastHandler updates SequenceServer's in-memory database list for one
// built database, without restarting the BLAST container.
type PublishBlastHandler struct {
	blastClient IBlastDatabaseClient
}

func NewPublishBlastHandler(blastClient IBlastDatabaseClient) *PublishBlastHandler {
	return &PublishBlastHandler{blastClient: blastClient}
}

func (h *PublishBlastHandler) Handle(ctx context.Context, job entity.Job) (json.RawMessage, error) {
	var payload jobpayload.PublishBlastPayload
	if err := json.Unmarshal(*job.Payload, &payload); err != nil {
		return nil, fmt.Errorf("failed to unmarshal %s payload: %w", entity.JobTypeBlastPublish, err)
	}
	if payload.DatabaseName == "" {
		return nil, fmt.Errorf("%s payload has no database_name", entity.JobTypeBlastPublish)
	}
	if h.blastClient == nil {
		return nil, fmt.Errorf("%s has no BLAST database client configured", entity.JobTypeBlastPublish)
	}

	if err := h.blastClient.Publish(ctx, payload.DatabaseName); err != nil {
		return nil, fmt.Errorf("failed to publish BLAST database %s: %w", payload.DatabaseName, err)
	}

	result, _ := json.Marshal(map[string]string{"database_name": payload.DatabaseName})
	log.Ctx(ctx).Info().
		Uint64("jobID", job.ID).
		Str("database", payload.DatabaseName).
		Msgf("%s completed successfully", entity.JobTypeBlastPublish)
	return result, nil
}
