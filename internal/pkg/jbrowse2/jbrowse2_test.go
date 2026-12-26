package jbrowse2

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The test script writes its argument to a path baked in below.
func TestDefaultViewPromoter_RunsScriptWithAssemblyID(t *testing.T) {
	dir := t.TempDir()
	outPath := filepath.Join(dir, "arg")
	script := filepath.Join(dir, "set_default.sh")
	if err := os.WriteFile(script, []byte("#!/bin/sh\nprintf '%s' \"$1\" > \""+outPath+"\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	old := defaultViewScript
	defaultViewScript = script
	defer func() { defaultViewScript = old }()

	if err := (DefaultViewPromoter{}).SetDefaultView(context.Background(), "v2a4"); err != nil {
		t.Fatalf("SetDefaultView: %v", err)
	}
	got, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "v2a4" {
		t.Errorf("script arg = %q, want v2a4", got)
	}
}

func TestDefaultViewPromoter_ReturnsScriptError(t *testing.T) {
	dir := t.TempDir()
	script := filepath.Join(dir, "fail.sh")
	if err := os.WriteFile(script, []byte("#!/bin/sh\necho no-lock\nexit 3\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	old := defaultViewScript
	defaultViewScript = script
	defer func() { defaultViewScript = old }()

	err := (DefaultViewPromoter{}).SetDefaultView(context.Background(), "v2a4")
	if err == nil || !strings.Contains(err.Error(), "no-lock") {
		t.Fatalf("error = %v, want script output", err)
	}
}
