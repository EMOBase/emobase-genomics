package orthology

import (
	"context"
	"strings"
	"testing"

	"github.com/EMOBase/emobase-genomics/internal/pkg/repository/estest"
)

// A failed job deletes the groups it indexed a moment before, which ES can't
// match until the index is refreshed: without that they stay searchable. And a
// file that failed before anything was indexed has no index, which must not
// make the file undeletable.
func TestDeleteByFileID_RefreshesFirstAndAcceptsAMissingIndex(t *testing.T) {
	client, rt := estest.New(t, nil)
	if err := New(client, 10).DeleteByFileID(context.Background(), "idx", "f1"); err != nil {
		t.Fatal(err)
	}
	if len(rt.Requests) != 2 || rt.Requests[0].Path != "/idx/_refresh" || rt.Requests[1].Path != "/idx/_delete_by_query" {
		t.Fatalf("requests %+v, want a refresh of idx, then a delete_by_query on idx", rt.Requests)
	}
	for _, r := range rt.Requests {
		if !strings.Contains(r.Query, "ignore_unavailable=true") {
			t.Errorf("%s params %q, want ignore_unavailable=true", r.Path, r.Query)
		}
	}
	if want := `{"query":{"term":{"file_id":"f1"}}}`; strings.TrimSpace(rt.Requests[1].Body) != want {
		t.Errorf("body %s, want %s", rt.Requests[1].Body, want)
	}
}
