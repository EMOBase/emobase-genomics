// Package blastclient talks to the BLAST container's internal database
// registry extension, which updates SequenceServer's in-memory database list
// without restarting the container.
package blastclient

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Client publishes and unpublishes one database entry in the BLAST container.
type Client struct {
	baseURL    string
	httpClient *http.Client
}

func New(baseURL string) *Client {
	return &Client{
		baseURL: strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		httpClient: &http.Client{
			Timeout: 30 * time.Second,
		},
	}
}

// Publish tells SequenceServer to load (or replace) one database from its
// files on disk: PUT {baseURL}/{name}.
func (c *Client) Publish(ctx context.Context, name string) error {
	if c == nil || c.baseURL == "" {
		return fmt.Errorf("BLAST database registry URL is not configured")
	}
	if strings.TrimSpace(name) == "" {
		return fmt.Errorf("BLAST database name is required")
	}

	endpoint := c.baseURL + "/" + url.PathEscape(name)
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, endpoint, nil)
	if err != nil {
		return fmt.Errorf("build publish request for %s: %w", name, err)
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("publish BLAST database %s: %w", name, err)
	}
	defer func() { _, _ = io.Copy(io.Discard, resp.Body); resp.Body.Close() }()

	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("publish BLAST database %s: status %d: %s", name, resp.StatusCode, strings.TrimSpace(string(body)))
	}
	return nil
}

// Unpublish removes database entries from SequenceServer's in-memory list:
// DELETE {baseURL} with a JSON body {"names":[...]}.
func (c *Client) Unpublish(ctx context.Context, names ...string) error {
	if len(names) == 0 {
		return nil
	}
	if c == nil || c.baseURL == "" {
		return fmt.Errorf("BLAST database registry URL is not configured")
	}

	body, err := json.Marshal(struct {
		Names []string `json:"names"`
	}{Names: names})
	if err != nil {
		return fmt.Errorf("marshal unpublish request: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, c.baseURL, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("build unpublish request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("unpublish BLAST databases: %w", err)
	}
	defer func() { _, _ = io.Copy(io.Discard, resp.Body); resp.Body.Close() }()

	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("unpublish BLAST databases: status %d: %s", resp.StatusCode, strings.TrimSpace(string(respBody)))
	}
	return nil
}
