#!/bin/bash
# Reorder one assembly's tracks in /web/data/config.json from a JSON array of
# track IDs on stdin. Called after a JBrowse2 annotation/track upload job
# completes to restore the manifest/upload order: JBrowse2 defaults to no
# category/name sorting, so the order tracks were appended in (job completion
# order) is the order the track selector shows. The worker rebuilds that order
# from the job rows and calls this script.
#
# Both config.json.tracks (track-selector order) and the matching
# .defaultSession.views[].init.tracks (linear-view order) are rewritten, under
# the shared .jbrowse-config.lock. Track data, indexes, default-session
# membership and other assemblies are unchanged.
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

# Same lock every script that writes config.json takes. The worker reorders
# only once no other track/annotation job for this assembly is active, but
# other assemblies or versions could be editing; give it a bounded wait and
# skip (not fail the upload job) if it is stuck.
exec 200>"$DATA_DIR/.jbrowse-config.lock"
if ! flock -w 10 -x 200; then
  echo "Could not lock ${DATA_DIR}/.jbrowse-config.lock within 10s; skipping reorder for ${ASSEMBLY_NAME}." >&2
  exit 0
fi

TRACK_COUNT=$(jq '.tracks | length' "$CONFIG")

# Track IDs selected in this assembly's default-session view(s), normalised to
# plain strings. Used after the rewrite to prove the sort kept every selected
# track and added none.
viewTrackRefs() {
  jq -c --arg asm "$ASSEMBLY_NAME" '
    [ .defaultSession.views[]?
      | select((.init.assembly // "") == $asm)
      | (.init.tracks // [])[]
      | if type == "object" then (.configuration // .trackId // "") elif type == "string" then . else "" end
    ] | sort
  ' "$1"
}
BEFORE_VIEW_TRACKS=$(viewTrackRefs "$CONFIG")

# Replace this assembly's track slots with the same tracks sorted by the
# supplied rank. Unknown tracks get a rank after every known one and keep
# their current relative order. Other assemblies' positions are untouched.
jq --arg asm "$ASSEMBLY_NAME" --argjson order "$ORDER_JSON" '
  def ismine($a): ((.assemblyNames // []) | index($a)) != null;
  # Default-session entries are track IDs in the configs this repo writes, but
  # JBrowse2 also accepts { configuration: <trackId> } objects. Rank both.
  def trackRefId: if type == "object" then (.configuration // .trackId // "") elif type == "string" then . else "" end;
  ($order | to_entries | map({key: .value, value: .key}) | from_entries) as $rank
  | .tracks as $tracks
  | ([ $tracks | to_entries[] | select(.value | ismine($asm)) | .key ]) as $pos
  | ([ $tracks[] | select(ismine($asm)) ]) as $mine
  | ($mine | to_entries
       | sort_by([ ($rank[.value.trackId] // 1000000), .key ])
       | map(.value)) as $sorted
  | reduce range(0; ($pos|length)) as $i (
      .;
      .tracks[$pos[$i]] = $sorted[$i]
    )
  # The linear view reads .defaultSession.views[].init.tracks, not .tracks, so
  # apply the same rank there. Only reorder the tracks that are already
  # selected; membership is untouched.
  | if .defaultSession then
      .defaultSession.views |= (
        (. // [])
        | map(
            if (.init.assembly // "") == $asm
            then .init.tracks |= (
              (. // [])
              | to_entries
              | sort_by([ ($rank[(.value | trackRefId)] // 1000000), .key ])
              | map(.value)
            )
            else . end
          )
      )
    else . end
' "$CONFIG" > "$CONFIG.reorder.tmp"

# Refuse to install a malformed rewrite: same track count, every entry an object.
jq -e --argjson expected "$TRACK_COUNT" \
  '.tracks | (length == $expected) and (([.[] | type] | unique) == ["object"])' \
  "$CONFIG.reorder.tmp" >/dev/null

AFTER_VIEW_TRACKS=$(viewTrackRefs "$CONFIG.reorder.tmp")
if [ "$BEFORE_VIEW_TRACKS" != "$AFTER_VIEW_TRACKS" ]; then
  echo "Refusing to install reorder: default-session track membership changed for ${ASSEMBLY_NAME}." >&2
  rm -f "$CONFIG.reorder.tmp"
  exit 1
fi

cp "$CONFIG" "$CONFIG.pre-reorder"
mv "$CONFIG.reorder.tmp" "$CONFIG"

echo "Reordered JBrowse2 tracks for assembly ${ASSEMBLY_NAME}."
