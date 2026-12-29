package middleware

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-contrib/requestid"
	"github.com/gin-gonic/gin"
	"github.com/rs/zerolog/log"
)

// /uploads is skipped to keep file contents out of the log, not to silence the
// upload code: a failed upload is only explained by the lines that code logs.
func TestRequestResponseLogger_SkippedPathKeepsItsOwnLogs(t *testing.T) {
	var buf bytes.Buffer
	original := log.Logger
	log.Logger = log.Output(&buf)
	defer func() { log.Logger = original }()

	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(requestid.New(), NewRequestResponseLogger(map[string]struct{}{"/uploads": {}}))
	r.PATCH("/uploads/*any", func(c *gin.Context) {
		log.Ctx(c.Request.Context()).Error().Msg("failed to move upload")
	})

	req := httptest.NewRequest(http.MethodPatch, "/uploads/abc", strings.NewReader("file contents"))
	req.Header.Set("X-Request-ID", "req-1")
	r.ServeHTTP(httptest.NewRecorder(), req)

	if got := buf.String(); !strings.Contains(got, "failed to move upload") || !strings.Contains(got, `"req.id":"req-1"`) {
		t.Errorf("log = %q, want the handler's line with its request ID", got)
	}
	if got := buf.String(); strings.Contains(got, "file contents") || strings.Contains(got, "handled request") {
		t.Errorf("log = %q, want no request line or body for a skipped path", got)
	}
}
