package sequence

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/EMOBase/emobase-genomics/internal/pkg/entity"
	"github.com/EMOBase/emobase-genomics/internal/pkg/repository/esbulk"
	"github.com/elastic/go-elasticsearch/v8"
)

type ElasticSearchRepository struct {
	esClient  *elasticsearch.Client
	batchSize int
}

func New(esClient *elasticsearch.Client, batchSize int) *ElasticSearchRepository {
	return &ElasticSearchRepository{esClient: esClient, batchSize: batchSize}
}

func (r *ElasticSearchRepository) SaveMany(
	ctx context.Context,
	indexName string,
	sequences []entity.Sequence,
) error {
	for i := 0; i < len(sequences); i += r.batchSize {
		end := min(i+r.batchSize, len(sequences))
		if err := r.bulkIndex(ctx, indexName, sequences[i:end]); err != nil {
			return err
		}
	}
	return nil
}

func (r *ElasticSearchRepository) bulkIndex(
	ctx context.Context,
	indexName string,
	sequences []entity.Sequence,
) error {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)

	for _, sequence := range sequences {
		meta := map[string]map[string]string{
			"index": {"_id": sequence.GetID(), "_index": indexName},
		}
		if err := enc.Encode(meta); err != nil {
			return err
		}
		if err := enc.Encode(sequence); err != nil {
			return err
		}
	}

	res, err := r.esClient.Bulk(
		bytes.NewReader(buf.Bytes()),
		r.esClient.Bulk.WithContext(ctx),
	)
	if err != nil {
		return err
	}
	defer func() { _ = res.Body.Close() }()

	if res.IsError() {
		return fmt.Errorf("elasticsearch bulk request failed: %s", res.String())
	}

	if err := esbulk.DecodeResponse(res.Body, indexName); err != nil {
		return err
	}

	return nil
}

// DeleteReplaced deletes the sequenceType documents of indexName that were
// indexed from one of replacedFileIDs, or that have no file_id at all (indexed
// before documents were tagged with their file). The index is refreshed first,
// and a document rewritten since its match is left alone (conflicts=proceed),
// so sequences the new file just wrote are never deleted. An index that doesn't
// exist has nothing to delete: a file that failed before any sequence was
// indexed must still be deletable.
func (r *ElasticSearchRepository) DeleteReplaced(ctx context.Context, indexName, sequenceType string, replacedFileIDs []string) error {
	if replacedFileIDs == nil {
		replacedFileIDs = []string{}
	}
	body, err := json.Marshal(map[string]any{
		"query": map[string]any{"bool": map[string]any{
			"filter": []any{map[string]any{"term": map[string]any{"type": sequenceType}}},
			"should": []any{
				map[string]any{"terms": map[string]any{"file_id": replacedFileIDs}},
				map[string]any{"bool": map[string]any{"must_not": map[string]any{"exists": map[string]any{"field": "file_id"}}}},
			},
			"minimum_should_match": 1,
		}},
	})
	if err != nil {
		return err
	}

	refreshRes, err := r.esClient.Indices.Refresh(
		r.esClient.Indices.Refresh.WithContext(ctx),
		r.esClient.Indices.Refresh.WithIndex(indexName),
		r.esClient.Indices.Refresh.WithIgnoreUnavailable(true),
	)
	if err != nil {
		return fmt.Errorf("failed to refresh %q: %w", indexName, err)
	}
	defer func() { _ = refreshRes.Body.Close() }()
	if refreshRes.IsError() {
		return fmt.Errorf("elasticsearch refresh failed: %s", refreshRes.String())
	}

	res, err := r.esClient.DeleteByQuery(
		[]string{indexName},
		bytes.NewReader(body),
		r.esClient.DeleteByQuery.WithContext(ctx),
		r.esClient.DeleteByQuery.WithConflicts("proceed"),
		r.esClient.DeleteByQuery.WithIgnoreUnavailable(true),
	)
	if err != nil {
		return fmt.Errorf("failed to delete replaced sequences: %w", err)
	}
	defer func() { _ = res.Body.Close() }()
	if res.IsError() {
		return fmt.Errorf("elasticsearch delete_by_query failed: %s", res.String())
	}
	return nil
}

// FindByIDs returns sequence documents whose ES document ID matches any of the given IDs.
func (r *ElasticSearchRepository) FindByIDs(ctx context.Context, indexName string, ids []string) ([]entity.Sequence, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	body, err := json.Marshal(map[string]any{
		"query": map[string]any{"ids": map[string]any{"values": ids}},
		"size":  1000,
	})
	if err != nil {
		return nil, err
	}

	res, err := r.esClient.Search(
		r.esClient.Search.WithContext(ctx),
		r.esClient.Search.WithIndex(indexName),
		r.esClient.Search.WithBody(bytes.NewReader(body)),
	)
	if err != nil {
		return nil, fmt.Errorf("elasticsearch search failed: %w", err)
	}
	defer func() { _ = res.Body.Close() }()

	if res.StatusCode == http.StatusNotFound {
		return nil, nil
	}
	if res.IsError() {
		return nil, fmt.Errorf("elasticsearch search failed: %s", res.String())
	}

	var result struct {
		Hits struct {
			Hits []struct {
				Index  string          `json:"_index"`
				Source entity.Sequence `json:"_source"`
			} `json:"hits"`
		} `json:"hits"`
	}
	if err := json.NewDecoder(res.Body).Decode(&result); err != nil {
		return nil, fmt.Errorf("failed to decode search response: %w", err)
	}

	sequences := make([]entity.Sequence, len(result.Hits.Hits))
	for i, h := range result.Hits.Hits {
		sequences[i] = h.Source
		sequences[i].Index = h.Index
	}
	return sequences, nil
}

// SetAlias atomically points aliasName to indexName, removing only this
// assembly's previous index (if any) from the alias — sibling assemblies'
// indexes already attached to aliasName are left untouched.
func (r *ElasticSearchRepository) SetAlias(ctx context.Context, indexName, aliasName, assemblyKey string) error {
	actions := []map[string]any{}
	assemblyPrefix := aliasName + "-" + assemblyKey + "-"

	getRes, err := r.esClient.Indices.GetAlias(
		r.esClient.Indices.GetAlias.WithContext(ctx),
		r.esClient.Indices.GetAlias.WithName(aliasName),
	)
	if err != nil {
		return fmt.Errorf("failed to query alias %q: %w", aliasName, err)
	}
	defer func() { _ = getRes.Body.Close() }()

	if getRes.StatusCode == http.StatusNotFound {
		// Alias does not exist yet — nothing to remove.
	} else if getRes.IsError() {
		return fmt.Errorf("elasticsearch get alias failed: %s", getRes.String())
	} else {
		var current map[string]json.RawMessage
		if err := json.NewDecoder(getRes.Body).Decode(&current); err != nil {
			return fmt.Errorf("failed to decode alias response: %w", err)
		}
		for index := range current {
			if !strings.HasPrefix(index, assemblyPrefix) {
				continue
			}
			actions = append(actions, map[string]any{
				"remove": map[string]string{"index": index, "alias": aliasName},
			})
		}
	}

	actions = append(actions, map[string]any{
		"add": map[string]string{"index": indexName, "alias": aliasName},
	})

	var buf bytes.Buffer
	if err := json.NewEncoder(&buf).Encode(map[string]any{"actions": actions}); err != nil {
		return fmt.Errorf("failed to encode alias actions: %w", err)
	}

	updateRes, err := r.esClient.Indices.UpdateAliases(
		bytes.NewReader(buf.Bytes()),
		r.esClient.Indices.UpdateAliases.WithContext(ctx),
	)
	if err != nil {
		return fmt.Errorf("failed to update aliases: %w", err)
	}
	defer func() { _ = updateRes.Body.Close() }()

	if updateRes.IsError() {
		return fmt.Errorf("elasticsearch update aliases failed: %s", updateRes.String())
	}

	return nil
}
