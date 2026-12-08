#!/bin/bash
# Reorder one assembly's tracks in /web/data/config.json from a JSON array of
# track IDs on stdin. Used at release time to restore the manifest/upload
# order: JBrowse2 defaults to no category/name sorting, so the order tracks
# were appended in (job completion order) is the order the track selector
# shows. The release worker rebuilds that order from the job rows and calls
# this script.
#
# Only config.json.tracks is touched, under the shared .jbrowse-config.lock;
# track data, indexes, the default session and other assemblies are unchanged.
set -euo pipefail

ASSEMBLY_NAME="${1:-}"
if [ -z "$ASSEMBLY_NAME" ]; then
  echo "Usage: $0 <assembly_name>" >&2
  exit 1
fi

ORDER_JSON=$(cat)
if [ -z "$ORDER_JSON" ]; then
  echo "No track order supplied for ${ASSEMBLY_NAME}; nothing to do."
  exit 0
fi

DATA_DIR=/web/data
CONFIG="$DATA_DIR/config.json"

# Same lock every script that writes config.json takes. Release has no track
# jobs in flight for this version, but another version could be editing; give
# it a bounded wait and skip (not fail the release) if it is stuck.
exec 200>"$DATA_DIR/.jbrowse-config.lock"
if ! flock -w 10 -x 200; then
  echo "Could not lock ${DATA_DIR}/.jbrowse-config.lock within 10s; skipping reorder for ${ASSEMBLY_NAME}." >&2
  exit 0
fi

TRACK_COUNT=$(jq '.tracks | length' "$CONFIG")

# Replace this assembly's track slots with the same tracks sorted by the
# supplied rank. Unknown tracks get a rank after every known one and keep
# their current relative order. Other assemblies' positions are untouched.
jq --arg asm "$ASSEMBLY_NAME" --argjson order "$ORDER_JSON" '
  def ismine($a): ((.assemblyNames // []) | index($a)) != null;
  .tracks as $tracks
  | ([ $tracks | to_entries[] | select(.value | ismine($asm)) | .key ]) as $pos
  | ([ $tracks[] | select(ismine($asm)) ]) as $mine
  | ($order | to_entries | map({key: .value, value: .key}) | from_entries) as $rank
  | ($mine | to_entries
       | sort_by([ ($rank[.value.trackId] // 1000000), .key ])
       | map(.value)) as $sorted
  | reduce range(0; ($pos|length)) as $i (
      .;
      .tracks[$pos[$i]] = $sorted[$i]
    )
' "$CONFIG" > "$CONFIG.reorder.tmp"

# Refuse to install a malformed rewrite: same track count, every entry an object.
jq -e --argjson expected "$TRACK_COUNT" \
  '.tracks | (length == $expected) and (([.[] | type] | unique) == ["object"])' \
  "$CONFIG.reorder.tmp" >/dev/null

cp "$CONFIG" "$CONFIG.pre-reorder"
mv "$CONFIG.reorder.tmp" "$CONFIG"

echo "Reordered JBrowse2 tracks for assembly ${ASSEMBLY_NAME}."
