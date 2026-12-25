package handlers

import (
	"context"
	"fmt"
	"os/exec"
)

const setDefaultJBrowse2ViewScript = "/app/scripts/set_default_jbrowse2_view.sh"

// setDefaultJBrowse2View moves one assembly's view to the front of JBrowse2's
// defaultSession.views (so it opens first with no explicit session) and
// prunes any views whose assembly no longer exists.
func setDefaultJBrowse2View(ctx context.Context, assemblyID string) error {
	out, err := exec.CommandContext(ctx, setDefaultJBrowse2ViewScript, assemblyID).CombinedOutput()
	if err != nil {
		return fmt.Errorf("set_default_jbrowse2_view script failed: %w\noutput: %s", err, out)
	}
	return nil
}
