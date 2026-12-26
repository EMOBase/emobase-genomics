// Package jbrowse2 runs JBrowse2 configuration scripts shared by the API and
// worker processes. Scripts mutate the shared config.json under its own lock.
package jbrowse2

import (
	"context"
	"fmt"
	"os/exec"
)

var defaultViewScript = "/app/scripts/set_default_jbrowse2_view.sh"

// ViewPromoter moves one assembly's JBrowse2 view to the front of the shared
// default session and prunes views for assemblies that no longer exist.
type ViewPromoter interface {
	SetDefaultView(ctx context.Context, assemblyID string) error
}

// DefaultViewPromoter is the script-backed ViewPromoter implementation.
type DefaultViewPromoter struct{}

func (DefaultViewPromoter) SetDefaultView(ctx context.Context, assemblyID string) error {
	out, err := exec.CommandContext(ctx, defaultViewScript, assemblyID).CombinedOutput()
	if err != nil {
		return fmt.Errorf("set_default_jbrowse2_view script failed: %w\noutput: %s", err, out)
	}
	return nil
}
