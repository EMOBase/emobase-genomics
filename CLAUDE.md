# CLAUDE.md

This file provides guidance to Claude Code (claude.ai/code) when working with code in this repository.

## What this is

EMOBase Genomics is a Go backend that ingests, indexes, and serves genomic data (genome
annotations, sequences, orthology, synonyms, dsRNA silencing sequences) for multiple
species within a single release, backed by MySQL (structured/relational data: versions,
assembly versions, jobs, upload files, app settings) and Elasticsearch (search/indexed
biological data). It also drives a JBrowse2 genome browser instance and BLAST databases
(via SequenceServer) as side effects of file uploads. See
`docs/design/multi-species-assembly-versions.md` for the full design behind the
Database Version / Assembly Version model described below.

## Commands

There is no Makefile; everything runs through `go build`/`go run` or Docker Compose.
Unit tests are sparse (the bundle extraction/validation logic in
`usecase/worker/handlers/bundle_test.go` and the GFF3 synonym parser in
`usecase/synonym/parser/gff3_test.go`); run them with `go test ./...`.

```bash
# Build the single binary (all subcommands are wired into one CLI, see cmd/main.go)
go build -o server ./cmd

# Run a subcommand directly
go run ./cmd api -c internal/pkg/config/config.yaml
go run ./cmd worker -c internal/pkg/config/config.yaml
go run ./cmd db:migrate -c internal/pkg/config/config.yaml --direction up
go run ./cmd db:migrate -c internal/pkg/config/config.yaml --direction down  # last migration only
go run ./cmd es:migrate -c internal/pkg/config/config.yaml

# Vet / format
go vet ./...
gofmt -l .
```

Full local stack (recommended way to actually run/test the app end-to-end):

```bash
cp .env.example .env   # set KEYCLOAK__DEV_BYPASS_AUTH=true for local dev (no Keycloak service in compose)

docker compose --profile migrate run --rm --build db-migrate && \
docker compose --profile migrate run --rm --build es-migrate && \
docker compose --profile migrate run --rm --build setup-jbrowse2-web && \
docker compose up --build -d
```

Services: `api`, two `worker-N` instances, `mysql`, `elasticsearch`, `nginx` (public
entrypoint on :8000), `blast` (SequenceServer, BLAST database UI). `api` and `worker`
share bind-mounted volumes for uploads (`./data/public/uploads`) and the JBrowse2 web
root (`./data/jbrowse2`); workers additionally mount the Docker socket to restart the
`blast` container after rebuilding BLAST databases.

Config is YAML (`internal/pkg/config/config.yaml`) with env var overrides via Viper:
`SECTION__FIELD` (double underscore), prefixed with `EMOBASE_GENOMICS` by default
(override via `EMOBASE_GENOMICS_ENV_PREFIX`). See `.env.example` for the full set.

## Architecture

### CLI entrypoint

`cmd/main.go` defines one `urfave/cli` binary with four subcommands, each in its own
package: `cmd/api`, `cmd/worker`, `cmd/dbmigrate`, `cmd/esmigrate`. Each subcommand's
`Action` loads config, opens MySQL + ES connections, wires repositories → use cases →
handlers/router or job handlers, and runs. There is no DI framework — wiring is manual
and explicit in each `Action` function.

### Layering

`internal/pkg/` follows repository → usecase → handler:

- `repository/*` — one package per aggregate (`version`, `assemblyversion`, `job`,
  `uploadfile`, `appsettings`, `genomic`, `sequence`, `orthology`, `synonym`, `dsrna`,
  `esindex`). MySQL-backed repos hold structured metadata; the ES-backed repos
  (genomic/sequence/orthology/synonym/dsrna) hold the actual searchable biological data.
  Four of the five (genomic/sequence/synonym/dsrna) key their concrete index names as
  `{prefix}-{type}-{versionSlug}-{assemblyKey}-...` (`assemblyKey` is `AssemblyID()`, e.g. `v4a6`), with multiple assemblies' indices sharing
  one `{prefix}-{type}-{versionSlug}` alias; `orthology` has no assembly segment (see
  Assembly Versions below). `esindex` is special: it only manages cross-cutting index
  lifecycle (delete-by-version or delete-by-assembly-version), not documents.
- `usecase/*` — business logic per domain, each usually takes its repo(s) as
  interfaces defined in a local `iface.go` in the same package (constructor-injected,
  no interface satisfaction checked at the repo layer). `usecase/versionresolver`
  centralizes "resolve a version name, or fall back to the app's configured default
  version" — used anywhere an empty/omitted version should mean "the default".
  `usecase/assemblyversion` is the per-species CRUD/status/delete counterpart to
  `usecase/version`, reusing several of its exported helpers (`ComputeVersionStatus`,
  `BuildAssemblyVersionDetail`). `usecase/search` aggregates across the ES-backed repos
  for the public search/suggest/orthology/genes/silencingseqs endpoints.
- `api/handler/*` — thin Gin handlers calling into use cases; `api/router.go` wires
  routes and marks the admin-only route group behind `middleware.RequireAdmin`.
  Public (unauthenticated) routes: `/health`, `/docs`, `/docs/openapi.yaml`, `/search`,
  `/search/_suggest`, `/orthology/:species`, `/genes/:species`, `/silencingseqs/:species` (and the deprecated `/silencingseqs`),
  `/public/versions`, and every `GET` under `/versions` (`/versions`,
  `/versions/:name/detail`, `/versions/:name/orthologies`, `/versions/:name/assemblies`,
  `/versions/:name/assemblies/:id`). Everything else (`/uploads`, non-GET `/versions/*`,
  `/jobs`, `/upload-files`) requires Keycloak auth (or dev bypass).

### Versions and Assembly Versions

A `Version` (MySQL, `entity.Version`) is a named snapshot of the whole dataset (e.g. a
release) — a "Database Version" in the design doc's terms. Each Version holds one or
more `AssemblyVersion` rows (MySQL, `entity.AssemblyVersion`), one per assembly: the admin
enters `species_name` (e.g. `"Homo sapiens"`), and `species_code` is derived from it at creation
(`SpeciesCodeFromName`: first letter of word 1 + first 3 of word 2, e.g. `"Hsap"`); neither is unique within the Version or addresses an assembly, since the API and upload metadata use the numeric `id`. `name` is a
free-text human label (e.g. `"Human / GRCh38"`), read-only after creation: it names the
assembly's upload folder `dir_name` (`AssemblyDirName`: runs of characters other than
letters, digits, spaces and `._-()` become `_`, e.g. `"Human _ GRCh38"`; unique within the
Version ignoring case, enforced at create and by a unique key), and its JBrowse2 label.
Assemblies created before `dir_name` existed keep `v{versionID}a{id}` as their folder. Every Assembly Version is fully
symmetric — there is no "primary"/"default" one. `upload_files` and `jobs` both keep
their original `version_id` column (unchanged) and additionally carry a nullable
`assembly_version_id`: populated for every per-species file type, left `NULL` only for
`orthology.tsv`, which is shared across every species in a Version rather than owned by
one (its own uploads/jobs/ES index stay Version-scoped only, exactly as before this
model existed). `entity.AssemblyVersion.AssemblyID()` returns an opaque
`"v{versionID}a{assemblyID}"` key used wherever JBrowse2/BLAST need a stable,
shell/filename-safe identifier instead of free-text `name`/species fields.
Both species fields are read-only after creation (`PATCH` rejects them): the code is copied
into indexed ES documents at upload time, so changing it would leave them under the old species. An
assembly's optional image is stored in its own upload directory (`imagePath`, served by
nginx under `/public/uploads/`), so the assembly/Version directory delete also removes it.

A Version's `name` is validated at create (`CreateVersion` in `usecase/version`): it must
match `versionNamePattern` (letters of any case, digits, spaces, `.`, `_`, `-`, starting with
a letter or digit, not ending with a space, at most 64), since it is used raw as the upload
folder (`{uploadDir}/{name}`, removed recursively on delete). And its ES index slug
(`indexname.FromVersionName`: lowercased, runs of spaces as `_`) must differ from every
existing version's, since versions sharing a slug share every index and alias. This slug
check replaces a plain name-uniqueness check; it runs in the app (no DB constraint on the slug).

One Version can be marked the "default" via `appsettings` (`GetDefaultVersionID`) — the
public API and `versionresolver` fall back to it when no version name is given; this is
unchanged by the Assembly Version model — once a Version is default, *every* one of its
assemblies becomes servable (see JBrowse2/BLAST below). Deleting a Version must clean up
its assembly rows, both the whole-Version and per-assembly-scoped MySQL rows, ES indices
(`esindex.DeleteIndexesByVersion` for the whole Version; `DeleteIndexesByAssemblyVersion`
for one assembly), JBrowse2 data, and BLAST databases (`blastdb.RemoveVersion` /
`RemoveAssembly`). An assembly may be deleted from the default Version: its databases are
being served, so `DeleteAssemblyVersion` also enqueues a `BLAST:RESTART` job (Version-scoped,
no assembly or file), since only workers can restart the `blast` container.

A Version can be **archived** (`POST /versions/:name/archive`, undone by `/unarchive`):
`archived_at`/`archived_by` on `versions`, a flag kept apart from the computed status below.
An archived Version takes no change until unarchived: tus upload creation, upload finish (an
upload in progress is not waited for, it is refused when it finishes), `DeleteFile`, every
assembly create/update/image/delete (`findWritableAssemblyVersion`), `ReleaseVersion` and
`DeleteVersion` each return `ErrVersionArchived` (409). Archiving is refused while any of the
Version's jobs is pending or running, so no job (or job it chains) changes it afterwards.
Nothing else changes: it stays listed, searchable and served, and may be the default. Guard any
new admin write to a Version the same way. The check is not locked (ISSUES.md A2).

Status (`ComputeVersionStatus` over `StatusCountsByAssemblyVersionID` /
`StatusCountsForSharedJobs`) counts only jobs that still describe the Version, so a failure
can be cleared: the latest attempt per file and job type, the latest file-less job per type,
no jobs of deleted files, the latest file of each `entity.LatestFileTypes` type (single-file
types and bundles) but every file of the other types (`jbrowse.track`, `species.synonym`,
`orthology.tsv`: one failing must not hide behind a newer one, and deleting it clears it), and
only the latest `orthology.bundle`. `ReleaseVersion` requires the jobs of those same completed
files to be `DONE` (`ListCurrentCompletedByAssemblyVersionID`,
`ListCurrentCompletedSharedByVersionID`). Keep that rule when adding job
types, or a failure nobody can clear keeps the status at `ERROR` for good.

### Upload → job pipeline (the core async workflow)

Uploads use `tus` (resumable uploads) via `usecase/upload`, mounted at `/uploads`. Flow:

1. `PreUploadCreateCallback` (`handlePreUploadCreate`) validates `fileType`,
   `fileName`, per-type required metadata (e.g. `geneIDKey`/`trimPrefixChars` for
   `genomic.gff`, `order`/`algorithm` for `orthology.tsv`), rejects non-gzip files by
   extension, resolves the target `Version`, then — for every file type except
   `orthology.tsv`, which is shared across the whole Version — resolves a required
   `assembly` metadata field (the target Assembly Version's numeric `id`, not its
   species code) to a concrete `AssemblyVersion` via `assemblyVersionRepo.FindByID`,
   rejecting ids that belong to another Version. Rejects with 409 while any
   pending/running job (of any job type) works on one of that assembly's files of the
   same file type (`HasActiveJobForFileTypeInAssemblyVersion`, joining jobs to
   upload_files) — except `concurrentFileTypes` (`jbrowse.track`, `orthology.tsv`,
   `species.synonym`, bundles), which may upload concurrently. Don't compare a file type to `jobs.type`:
   `genomic.fna`'s only upload job is `GENOMIC.FNA:SETUP_JBROWSE2`.
2. On upload completion (`PreFinishResponseCallback` / `handlePreFinish`), the file is
   signature verified (gzip, or zip for `.zip` bundles), moved from the tus staging dir into
   `{uploadDir}/{version}/{dirName}/{storedName}` (the assembly's `dir_name`; flat `{uploadDir}/{version}/{storedName}`
   for `orthology.tsv`), and one or more `entity.Job` rows are enqueued in MySQL
   (status `PENDING`) via `enqueueProcessJob`, each with `AssemblyVersionID` set
   (`nil` only for `orthology.tsv`). `storedName` is the upload's own `fileName`
   (`storedPath`; files from 2026-10-24 to 2026-11-01 carry an 8-character upload-ID tag).
   `storedNameConflict`, checked at upload creation (409 before any data is sent) and
   again before the move, decides who may take a stored name: only a file of a
   one-file-per-assembly type (`entity.SingleFileTypes`), over its own type's file, which
   the move then overwrites. Any other type's file is a file of its own (two tracks both
   named `coverage.bw.gz`), and a bundle's name is taken while its archive is stored
   (until its job ends, done or failed). For the single-file types, `removeReplacedFiles`
   removes the assembly's other completed files of that type from disk and soft-deletes
   them once the new upload completes (only if it is the latest, and keeping any file a
   `PENDING`/`RUNNING` job still reads); a replaced file at the new file's own path is
   only soft-deleted, since that path now holds the new file. Job payloads are typed
   structs in `internal/pkg/jobpayload/*`, JSON-marshaled into `Job.Payload`.
3. `cmd/worker` polls MySQL for pending jobs (`ClaimNextPending`), dispatches to a
   `map[jobType]Handler` in `internal/pkg/usecase/worker/handlers/`, marks the job
   `DONE`/`FAILED`, and calls optional `OnCompleteHook`/`OnFailureHook` on the handler.
   A panic in a handler or hook is caught (`catchPanic`) and counts as its error. A goroutine it
   starts must defer `panics.Catch` itself, as every parser's does, or a panic in it stops the worker.
   A separate ticker (`runStuckJobRecovery`) requeues jobs stuck in `RUNNING` past a
   configured timeout back to `PENDING`.
4. Some uploads implicitly enqueue **multiple** jobs / chain later jobs based on other
   jobs' state — this cross-job logic lives in `usecase/upload/upload.go`, not in the
   worker: e.g. uploading `genomic.gff` also enqueues a `SPECIES.SYNONYM` job tagged
   with the *uploading assembly's own* species (not a global config value);
   `GENOMIC.GFF:SETUP_JBROWSE2` is only enqueued once the corresponding
   `GENOMIC.FNA:SETUP_JBROWSE2` job for that *same assembly* is confirmed `DONE`
   (checked via `tryEnqueueGFFSetupJBrowse2`, both the upload-time copy in
   `usecase/upload` and the FNA-completion-triggered copy in
   `usecase/worker/handlers/setup_jbrowse2.go`), since the FNA (assembly) track must
   exist in JBrowse2 before the GFF (annotation) track can be added.
5. Job types are all constants in `entity/job.go` (`JobType*`), each with a
   human-readable entry in `JobDescriptions`. `:DELETE` and `:SETUP_BLAST` /
   `:SETUP_JBROWSE2` suffixes denote job variants derived from a base file type, not
   separate upload types. `BLAST:RESTART` belongs to no file type.
6. `DeleteFile` (`DELETE /upload-files/:id`) enqueues the type's `:DELETE` job. For the
   single-file types that is `DeleteSingleFileHandler`, given one `DeleteStep` per thing the type
   builds (registered in `cmd/worker/worker.go`); it removes the file and then its record last, so
   a requeued job can run again. If you make such a type build something new, add its step. Never
   use a `*:REMOVE_BLAST` job to delete a file: it ends by making the version the default.
   Only the current file can be deleted, and not while a job works on its type
   (`checkSingleFileDeletable`); a `genomic.fna` not while the assembly has a GFF or tracks, since
   nothing adds them back to a new JBrowse2 assembly. `racingDeleteConflict` refuses uploads that
   a pending delete would undo, at creation and again at finish.

`ReleaseVersion` (`usecase/version/version.go`) is the other job-enqueuing entrypoint
(besides upload completion): once per Assembly Version under the released Version, it
builds BLAST databases for `genomic.fna`/`protein.faa`/`rna.fna` via `*_SETUP_BLAST`
jobs. BLAST DB paths are **per-assembly, flat filenames** under one shared
`blast.db_path` (`{blast.db_path}/{AssemblyID}-{genome,protein,rna}`, where `AssemblyID`
is `entity.AssemblyVersion.AssemblyID()`) — every assembly under the default Version is
simultaneously BLASTable, with no "chosen species" concept. No file type is required to
release; an assembly that omits one (`genomic.fna`/`protein.faa`/`rna.fna`) enqueues a `*_REMOVE_BLAST` job for that
assembly instead of silently leaving a previous release's database in place — see
`handlers/blast_shared.go` for the shared `finalizeBlastRelease` logic (used by both
`SetupBlastHandler` and `RemoveBlastHandler`) that waits for every setup/remove job of
the Version to finish, then promotes it to default, removes the *previous* default
Version's now-stale `{blast.db_path}/v{oldVersionID}a*` files (paths are no longer 3
shared slots a re-release overwrites for free), restarts the `blast` container, and
promotes every one of its assemblies' JBrowse2 views to the front (see below).

**Bundles** upload many files of one child type at once: a `.tar.gz` or `.zip` archive holding the data
files plus a `manifest.csv` (one row per file, one column per metadata field; header
template served at `GET /upload-files/templates/:fileType`). `orthology.bundle` is
version-scoped and takes no `assembly`, since orthology belongs to the whole version.
`jbrowse.track.bundle` covers exactly one assembly, named by the tus `assembly` metadata
and checked at upload; its tracks are stored under that assembly's folder. The upload
enqueues a single `*.BUNDLE` job; `handlers/bundle.go` validates the whole archive and manifest before
writing anything, then extracts into a folder next to the archive, `{archive name}-{8 characters of the bundle ID}`
(`bundleDirName`, e.g. `tracks-1a2b3c4d`; gzipping plain files, which keep their names) and creates one independent child `upload_files` row + child job per file.
The archive is removed once the job ends, done (`OnComplete`) or failed (`OnFailure`). `add_jbrowse_track.sh`
names each track's copy in the shared JBrowse2 data folder `{AssemblyID}.{trackId}.{ext}`, never by file name, since
tracks from different bundles (or a bundle and a single upload) can have files of one name.
Children inherit the bundle row's assembly, which is nil for orthology.
Child IDs are derived from bundle ID + file name, so a requeued bundle job reuses
what it already created. Per-type metadata validation and child job construction
live in `internal/pkg/uploadspec`, shared by single uploads and bundles. The bundle
row is kept as an audit record but excluded from version-level file queries
(`notBundleSQL` in the uploadfile repo). Version/assembly detail still lists it, with its
bundle job, in its own bucket (`orthologyBundle`, `files["jbrowse.track.bundle"]`), since a
bundle that fails validation extracts nothing and its job is the only place the error
shows. To support bundles for another type, add an `uploadspec.Bundles` entry, its
file/job type constants, a detail bucket in `usecase/version`, and register
`handlers.NewBundleHandler` in `cmd/worker/worker.go`.

When adding a new upload-driven file type: add validation in `handlePreUploadCreate`,
a payload struct in `jobpayload/`, a job-creation branch in `enqueueProcessJob`, a
handler in `usecase/worker/handlers/` registered in `cmd/worker/worker.go`'s
`jobHandlers` map, and (if deletable) an entry in `upload.deletableFileTypes`. If an
assembly keeps only one file of the type, add it to `entity.SingleFileTypes` (otherwise
every file of it counts toward status and release, so make it deletable), and if its
documents share a fixed index with other files, remove a replaced file's documents in
its handler's `OnComplete` (see Elasticsearch conventions).

### JBrowse2 and BLAST integration

Workers shell out to the `jbrowse` CLI and scripts in `scripts/` (`setup_jbrowse2_fna.sh`,
`setup_jbrowse2_gff.sh`, `add_jbrowse_track.sh`, `delete_jbrowse_track.sh`,
`delete_jbrowse_version.sh`, `set_default_jbrowse2_view.sh`, `setup_blast.sh`,
`remove_blast.sh`) to mutate the
JBrowse2 web root (`/web`, bind-mounted from `./data/jbrowse2`) and BLAST databases
(`/db`, via `makeblastdb`, then restarting the `blast` container over the Docker
socket). `config.json` under the JBrowse2 web root is mutated concurrently by
multiple workers/scripts — **all writers must flock `/web/data/.jbrowse-config.lock`**
before touching it (a previously-fixed data-loss bug; see any script that writes
`config.json` for the pattern). `jbrowse remove-track` only edits `config.json`: it leaves
the track's copied data files in the public web root and its id in the default session, so
`delete_jbrowse_track.sh` removes both (files only if no other track uses them). A track uploaded
with `textIndex` gets its own text index (`text-index --perTrack`: `trix/{trackId}.*`, named in
the track's `textSearching`), never the assembly's aggregate one, which holds the annotation
track and which `text-index` skips once built (or, with `--force`, rebuilds from the listed tracks
only); both delete scripts remove those files. Only GFF3/VCF tracks are indexed: on any other
adapter type the script ignores `textIndex` (`text-index` would exit 1 on it, failing a track that is
already added), so uploads accept the flag on any track.

JBrowse2 assembly/track creation (`*_SETUP_JBROWSE2` jobs) happens at **upload**
completion, independent of whether/when a version is released — every Assembly Version
that ever uploads `genomic.fna` gets its own JBrowse2 assembly (keyed by its opaque
`AssemblyID`, not by Version or species name — those aren't guaranteed unique across
different Versions and aren't safe as shell/jq matching keys) and `defaultSession.views`
entry, regardless of release status. `setup_jbrowse2_fna.sh` and `setup_jbrowse2_gff.sh`
additionally take a `DISPLAY_LABEL` argument (`"{versionName} — {assembly.name}"`, built from
the stored names at upload) purely for what people see: the assembly's JBrowse2
`displayName` and the annotation track title, since `AssemblyID` itself isn't presentable.
Never use the label as the JBrowse2 `name`: scripts prefix and match data files by it. The
annotation track's gene links are the assembly's `info_url` + `/details/` + gene ID: there is no
global link config, since each species links to its own site. `info_url` is the site root, and a
trailing slash on it is dropped. `SetupGFFJBrowse2Handler` reads `info_url` when the job runs
(percent-encoding what the script's JEXL/HTML can't hold); with none, the track gets no links, and
editing `info_url` later doesn't touch an existing track. Nothing about a
view entry reflects "this is the currently active version" by itself, and old entries
are never removed just because a newer version is released (only explicit
Version/Assembly-Version deletion, via `delete_jbrowse_version.sh` keyed by
`AssemblyID`, removes one — deleting a whole Version loops that same single-assembly
script once per assembly it had). To keep the app's default assemblies findable,
`finalizeBlastRelease` (see above) calls `set_default_jbrowse2_view.sh` once per
assembly under a newly-promoted-to-default version (in descending-`AssemblyID` order, so
the final front-to-back order ends up ascending): each call moves that one assembly's
view to the front of `defaultSession.views` (so JBrowse2 opens the lowest-`AssemblyID`
one first with no explicit session — the raw JBrowse2 app served at `/jbrowse2/` via
nginx has no query params to select a view otherwise) and prunes any views whose
assembly no longer exists in `.assemblies`. It does not delete history — older
versions'/assemblies' tracks remain and are still manually selectable via JBrowse2's own
UI.

### Elasticsearch conventions

- Index templates (mappings/analyzers) are created once via `es:migrate`
  (`cmd/esmigrate/esmigrate.go`), applied as composable index templates matching
  `{prefix}-{type}-*` so any dynamically created index inherits them.
- Actual indices are per-version, created at ingest time by the relevant repo; for
  `genomic`/`sequence`/`synonym`/`dsrna` (not `orthology`, which stays Version-only)
  they're additionally per-assembly, with multiple assemblies' concrete indices coexisting
  behind one shared `{prefix}-{type}-{versionSlug}` alias. `SetAlias`/`DeleteStaleIndexes`
  on these 4 repos take an `assemblyKey` argument (the assembly's `AssemblyID()`, already lowercase and safe in index names) and scope their remove/delete actions to that assembly's own indices, so uploading one assembly never evicts or deletes another's, even when they share a species.
- ES 8 rejects wildcard patterns in `Indices.Delete` by default
  (`action.destructive_requires_name`). Always resolve wildcards with `Indices.Get`
  first, then delete by explicit resolved names — see `esindex.DeleteIndexesByVersion`
  (whole Version, all 5 types) and `esindex.DeleteIndexesByAssemblyVersion` (one assembly, the 4 assembly-scoped types only) for the reference pattern. Never call
  `Indices.Delete` with a wildcard string directly. And delete only the resolved names
  that `indexname.IsVersionIndex` / `IsAssemblyIndex` accept: version names may contain
  `-`, so `{alias}-*` for `v1` also matches version `v1-test`'s indexes, and
  `{alias}-v1a7-*` a version named `v1-v1a7-x`.
- `sequence` and `synonym` use one fixed index per assembly (`version.CreatedAt`, not
  `time.Now()`), shared by all of the assembly's files of those types, so a re-upload
  only rewrites the documents it still has. Every document carries its upload's
  `file_id`. Once a single-file type's job is `DONE`, its handler's `OnComplete` deletes
  the documents of the files it replaced (`uploadfile.ListIDsReplacedBy`: same assembly
  and type, created earlier, soft-deleted rows included): the sequence handlers
  (`sequence_fasta.go`) those of their sequence type plus untagged legacy ones, `SynonymHandler` only for `genomic.gff`
  (a `species.synonym` file replaces nothing). Both refresh the index first and run
  `delete_by_query` with `conflicts=proceed`, so a document the new file just rewrote is
  never deleted. The sequence template maps `file_id` as `keyword`; re-run `es:migrate`
  after changing a template (existing indices keep their mapping).
- User-defined synonyms (a `species.synonym` `*.csv.gz` with the columns `gene_id,type,synonym`,
  parsed by `CustomCSVParser` when no known file name matches in `parserForFile`) are stored with the
  type `CUSTOM:` + the user's own (`entity.SYNONYM_TYPE_CUSTOM_PREFIX`), so a user's `SYMBOL` never
  passes for the internal type; never start an internal type with it. `/genes` returns them,
  without the prefix, in `synonyms` only, and they never make an assembly have a gene: the file may
  name any gene ID. `Suggest` matches them all through one context with `"prefix": true`.
- Synonym suggestions filter by species through one combined completion context,
  `species_type` = `"{species}|{type}"` on `synonym.suggest_species`, because ES matches a
  suggestion having *any one* of the query's contexts (separate species and type contexts
  would let every species through). The synonym repo writes `species_type` on every document;
  `es:migrate` adds the field to existing synonym indexes (a completion field's contexts can't
  change in place, so it is a second field beside `synonym.suggest`) and fills it on documents
  missing it. The template and that put share `synonymProperties`, since ES rejects a put
  that changes an existing field.

### Auth

`internal/pkg/auth` validates Keycloak-issued JWTs (via `lestrrat-go/jwx`) and enforces
a required realm role. `KEYCLOAK__DEV_BYPASS_AUTH=true` skips signature verification
entirely for local development — never rely on it being enabled in any deployed
environment.

### API docs

`docs/openapi.yaml` is the OpenAPI spec, embedded via `docs/embed.go` and served at
`/docs` (Swagger UI) and `/docs/openapi.yaml`. Update this spec when adding/changing
routes in `api/router.go`. Its `servers` entry is relative (`..`) so it resolves to
whichever proxy prefix serves the document; set `openapi.server_url` (env
`EMOBASE_GENOMICS_OPENAPI__SERVER_URL`, e.g.
`https://host/api/genomicsservice/v1`) only to advertise an absolute public base
instead.
