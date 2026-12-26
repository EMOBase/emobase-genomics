#!/bin/bash
# Undoes setup_jbrowse2_gff.sh for one assembly: removes its annotation track
# (config entry, default-session entry and data files) and its aggregate text
# index. The index must go too: `jbrowse text-index` skips an assembly that has
# one, so the next genomic.gff would keep the deleted file's index.
#
# Usage: delete_jbrowse_gff.sh <assembly_id>
set -euo pipefail

ASSEMBLY_ID="${1:-}"
if [ -z "$ASSEMBLY_ID" ]; then
  echo "Usage: $0 <assembly_id>" >&2
  exit 1
fi

DATA_DIR="/web/data"
CONFIG="$DATA_DIR/config.json"
GFF_FILE="${ASSEMBLY_ID}.genomic.sorted.gff.gz"

if [ ! -f "$CONFIG" ]; then
  echo "No JBrowse2 config.json found at $CONFIG — nothing to clean up."
  exit 0
fi

# Serialize access to the shared config.json, like every other script that
# writes it (see add_jbrowse_track.sh).
exec 200>"$DATA_DIR/.jbrowse-config.lock"
flock -x 200

# The annotation track is found by its data file: its name is a display label.
jq --arg assembly "$ASSEMBLY_ID" --arg gff "$GFF_FILE" '
  [.tracks[]? | select([.adapter | .. | .uri? // empty] | index($gff)) | .trackId] as $removed
  | .tracks |= ((. // []) | map(select(.trackId as $id | $removed | index($id) | not)))
  | .aggregateTextSearchAdapters |= ((. // []) | map(select((.assemblyNames // []) != [$assembly])))
  | if .defaultSession.views then
      .defaultSession.views |= map(
        if .init.tracks then .init.tracks |= map(select(. as $id | $removed | index($id) | not)) else . end
      )
    else . end
' "$CONFIG" > /tmp/_jbrowse_config.json && mv /tmp/_jbrowse_config.json "$CONFIG"

rm -f -- "$DATA_DIR/$GFF_FILE" "$DATA_DIR/$GFF_FILE.tbi" \
  "$DATA_DIR/trix/$ASSEMBLY_ID.ix" "$DATA_DIR/trix/$ASSEMBLY_ID.ixx" "$DATA_DIR/trix/${ASSEMBLY_ID}_meta.json"

echo "JBrowse2 annotation track of assembly ${ASSEMBLY_ID} deleted."
