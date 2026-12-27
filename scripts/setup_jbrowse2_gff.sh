#!/bin/bash
set -e

GENOMIC_GFF_GZ="$1"
ASSEMBLY_ID="$2"
DISPLAY_LABEL="$3"
GENE_ID_KEY="${4:-}"
LINK_BASE="${5:-}"
TRIM_PREFIX="${6:-0}"
TRIM_SUFFIX="${7:-0}"

if [ -z "$GENOMIC_GFF_GZ" ] || [ -z "$ASSEMBLY_ID" ] || [ -z "$DISPLAY_LABEL" ]; then
  echo "Usage: $0 <genomic_gff.gz> <assembly_id> <display_label> [gene_id_key] [link_base] [trim_prefix_chars] [trim_suffix_chars]" >&2
  exit 1
fi

TMPDIR=$(mktemp -d -p /jbrowse2-tmp)
trap "rm -rf $TMPDIR" EXIT

echo "Decompressing genomic GFF..."
gunzip -c "$GENOMIC_GFF_GZ" > "$TMPDIR/${ASSEMBLY_ID}.genomic.gff"

echo "Sorting and compressing GFF..."
jbrowse sort-gff "$TMPDIR/${ASSEMBLY_ID}.genomic.gff" | bgzip > "$TMPDIR/${ASSEMBLY_ID}.genomic.sorted.gff.gz"
tabix "$TMPDIR/${ASSEMBLY_ID}.genomic.sorted.gff.gz"

# Serialize access to the shared config.json from here on: multiple JBrowse2
# setup/track/delete scripts can run concurrently (see docker-compose worker
# replicas), and each does a non-atomic read-modify-write of that file. Held
# through every config.json mutation below (add-track, text-index, both jq
# patches) so this version's setup lands as one atomic unit relative to
# other scripts.
exec 200>/web/data/.jbrowse-config.lock
flock -x 200

echo "Adding JBrowse2 annotation track and rebuilding text index for assembly ${ASSEMBLY_ID}..."
jbrowse add-track "$TMPDIR/${ASSEMBLY_ID}.genomic.sorted.gff.gz" --name "${DISPLAY_LABEL} Annotations" --assemblyNames "$ASSEMBLY_ID" --load copy --out /web/data --force

# Run text-index before the jq patches below: text-index rewrites config.json
# and would overwrite anything we inject before it runs.
# --force, since text-index skips an assembly that already has an index, and a
# replaced GFF's genes would stay in it. Only this assembly's annotation track:
# other tracks are indexed on their own, if asked (see add_jbrowse_track.sh).
jbrowse text-index --assemblies "$ASSEMBLY_ID" --tracks "${ASSEMBLY_ID}.genomic.sorted.gff" --force --out /web/data

echo "Selecting annotation track by default for assembly ${ASSEMBLY_ID}..."

# Default the view initial location to the assembly first contig (full
# length), read from the .fai index written by setup_jbrowse2_fna.sh (that
# job always completes before this one is enqueued, so the file is present).
FAI_FILE="/web/data/${ASSEMBLY_ID}.genomic.fna.fai"
LOC=""
if [ -f "$FAI_FILE" ]; then
  LOC=$(awk -F'\t' 'NR==1{print $1":1-"$2}' "$FAI_FILE")
fi

jq --arg assembly "$ASSEMBLY_ID" --arg trackName "${DISPLAY_LABEL} Annotations" --arg loc "$LOC" '
  (first(.tracks[] | select(.name == $trackName) | .trackId)) as $trackId |
  .defaultSession.views |= (. // []) |
  if (.defaultSession.views | any(.init.assembly == $assembly))
  then
    .defaultSession.views |= map(
      if .init.assembly == $assembly
      then .init.tracks = (
        (.init.tracks // []) as $existing
        | if ($existing | index($trackId)) then $existing else $existing + [$trackId] end
      )
      else .
      end
    )
  else
    .defaultSession.views += [{
      id: ("view-" + $assembly),
      type: "LinearGenomeView",
      init: (if $loc == "" then {assembly: $assembly, tracks: [$trackId]}
             else {assembly: $assembly, loc: $loc, tracks: [$trackId]} end)
    }]
  end
  # Open the "Available Tracks" panel (the JBrowse2 hierarchical track
  # selector) by default, pointed at the view for this assembly. Look up
  # the view id just created/updated rather than assuming a naming
  # convention, since hand-authored views may not follow "view-<assembly>".
  | (first(.defaultSession.views[] | select(.init.assembly == $assembly) | .id) // ("view-" + $assembly)) as $viewId
  | .defaultSession.widgets.hierarchicalTrackSelector = {
      id: "hierarchicalTrackSelector",
      type: "HierarchicalTrackSelectorWidget",
      view: $viewId,
      filterText: ""
    }
  | .defaultSession.activeWidgets.hierarchicalTrackSelector = "hierarchicalTrackSelector"
' /web/data/config.json > /tmp/_jbrowse_config.json && mv /tmp/_jbrowse_config.json /web/data/config.json

echo "Annotation track added to default session."

if [ -n "$GENE_ID_KEY" ] && [ -n "$LINK_BASE" ]; then
  echo "Patching config.json with formatDetails for track '${DISPLAY_LABEL} Annotations'..."

  # @gmod/gff's parseAttributes always wraps GFF3 attribute values in an
  # array, even single-valued ones — slice() on the raw array truncates by
  # index, not by character, silently producing an empty result. So every
  # VALUE_EXPR below coerces to a string ('' + feature.x) before any
  # split()/slice(). GUARD is deliberately left uncoerced: '' + undefined is
  # the truthy string "undefined", which would break the missing-attribute
  # check. JBrowse2 lowercases feature attribute names, hence ${KEY,,}.
  if echo "$GENE_ID_KEY" | grep -q '\.'; then
    ATTR_KEY="${GENE_ID_KEY%%.*}"
    DB_NAME="${GENE_ID_KEY#*.}"
    # DB_NAME stays as-is (not lowercased): it matches against the string
    # content of the attribute value, not a feature attribute key.
    STR_EXPR="('' + feature.${ATTR_KEY,,})"
    # GUARD: short-circuits when the attribute is absent (non-gene features)
    # or when DB_NAME prefix is not found (split()[1] would be undefined).
    # VALUE_EXPR: safe to evaluate when GUARD is truthy. One clean ternary
    # avoids nested-ternary precedence pitfalls (see JEXL_EXPR below).
    GUARD="feature.${ATTR_KEY,,} && split(${STR_EXPR},'${DB_NAME}:')[1]"
    VALUE_EXPR="split(split(${STR_EXPR},'${DB_NAME}:')[1],',')[0]"
  else
    GUARD="feature.${GENE_ID_KEY,,}"
    VALUE_EXPR="('' + feature.${GENE_ID_KEY,,})"
  fi

  # Apply trim via slice(str, start, end), JBrowse2's JEXL wrapper around
  # String.slice(). -0 == 0 in JS so omit end entirely when suffix trim is 0.
  # The negative end argument must be parenthesized: JEXL's grammar rejects
  # a bare "-N" as a function argument right after a comma (parse error),
  # so slice(x,3,-2) fails outright but slice(x,3,(-2)) parses and works.
  if [ "$TRIM_SUFFIX" -gt 0 ]; then
    TRIMMED="slice(${VALUE_EXPR},${TRIM_PREFIX},(-${TRIM_SUFFIX}))"
  else
    TRIMMED="slice(${VALUE_EXPR},${TRIM_PREFIX})"
  fi
  JEXL_EXPR="jexl:{emobase_link:${GUARD} ? '<a href=${LINK_BASE}'+${TRIMMED}+'>'+${TRIMMED}+'</a>' : ''}"

  MATCHED=$(jq --arg name "${DISPLAY_LABEL} Annotations" '[.tracks[] | select(.name == $name)] | length' /web/data/config.json)
  if [ "$MATCHED" -eq 0 ]; then
    echo "WARNING: no track named '${DISPLAY_LABEL} Annotations' found in config.json — formatDetails not injected" >&2
  else
    jq --arg name "${DISPLAY_LABEL} Annotations" \
       --arg jexl "$JEXL_EXPR" \
       '(.tracks[] | select(.name == $name)) |= . + {formatDetails: {feature: $jexl}}' \
       /web/data/config.json > /tmp/_jbrowse_config.json && mv /tmp/_jbrowse_config.json /web/data/config.json
    echo "formatDetails injected for track '${DISPLAY_LABEL} Annotations'."
  fi
else
  if [ -z "$GENE_ID_KEY" ]; then
    echo "WARNING: GENE_ID_KEY is empty — skipping formatDetails patch" >&2
  fi
  if [ -z "$LINK_BASE" ]; then
    echo "WARNING: LINK_BASE is empty — skipping formatDetails patch" >&2
  fi
fi

echo "JBrowse2 GFF setup complete."
