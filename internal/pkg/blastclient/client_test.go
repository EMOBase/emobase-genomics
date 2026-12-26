package blastclient

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestClient_Publish(t *testing.T) {
	var method, path string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		method, path = r.Method, r.URL.Path
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"name":"v2a4-genome"}`))
	}))
	defer server.Close()

	client := New(server.URL + "/")
	if err := client.Publish(context.Background(), "v2a4-genome"); err != nil {
		t.Fatalf("Publish: %v", err)
	}
	if method != http.MethodPut || path != "/v2a4-genome" {
		t.Errorf("request = %s %s, want PUT /v2a4-genome", method, path)
	}
}

func TestClient_PublishError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "blastdbcmd failed", http.StatusInternalServerError)
	}))
	defer server.Close()

	err := New(server.URL).Publish(context.Background(), "v2a4-genome")
	if err == nil || !strings.Contains(err.Error(), "blastdbcmd failed") {
		t.Fatalf("error = %v, want endpoint error body", err)
	}
}

func TestClient_Unpublish(t *testing.T) {
	var method string
	var gotNames []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		method = r.Method
		var body struct {
			Names []string `json:"names"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode body: %v", err)
		}
		gotNames = body.Names
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()

	names := []string{"v1a1-genome", "v1a1-protein", "v1a1-rna"}
	if err := New(server.URL).Unpublish(context.Background(), names...); err != nil {
		t.Fatalf("Unpublish: %v", err)
	}
	if method != http.MethodDelete {
		t.Errorf("method = %s, want DELETE", method)
	}
	if len(gotNames) != len(names) {
		t.Fatalf("names = %v, want %v", gotNames, names)
	}
	for i := range names {
		if gotNames[i] != names[i] {
			t.Errorf("names = %v, want %v", gotNames, names)
		}
	}
}

func TestClient_UnpublishEmptyIsNoop(t *testing.T) {
	if err := New("http://unused.invalid").Unpublish(context.Background()); err != nil {
		t.Fatalf("Unpublish() error = %v", err)
	}
}
