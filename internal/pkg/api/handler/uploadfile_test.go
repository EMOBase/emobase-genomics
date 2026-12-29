package handler

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/EMOBase/emobase-genomics/internal/pkg/usecase/upload"
	"github.com/gin-gonic/gin"
)

// The synonym template is the data file itself, so it must not be named a
// manifest. A bundle's keeps the name clients already get.
func TestTemplate(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.GET("/upload-files/templates/:fileType", NewUploadFileHandler(&upload.UseCase{}).Template)

	for _, tc := range []struct {
		fileType    string
		code        int
		disposition string
		body        string
	}{
		{"species.synonym", http.StatusOK, `attachment; filename="species.synonym.csv"`, "gene_id,type,synonym\n"},
		{"orthology.bundle", http.StatusOK, `attachment; filename="orthology.bundle.manifest.csv"`, "fileName,order,algorithm\n"},
		{"genomic.gff", http.StatusBadRequest, "", ""},
	} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/upload-files/templates/"+tc.fileType, nil))
		if w.Code != tc.code || w.Header().Get("Content-Disposition") != tc.disposition {
			t.Errorf("%s: %d, %q, want %d, %q", tc.fileType, w.Code, w.Header().Get("Content-Disposition"), tc.code, tc.disposition)
		}
		if tc.code == http.StatusOK && w.Body.String() != tc.body {
			t.Errorf("%s: body %q, want %q", tc.fileType, w.Body.String(), tc.body)
		}
	}
}
