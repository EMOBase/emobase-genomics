# API changes: single-species → multi-species

A **Version** (Database Version) now holds one or more **Assembly Versions**.
An Assembly Version is addressed by its numeric `id`. Its `speciesName` (e.g. `Homo sapiens`) and the
`speciesCode` derived from it (e.g. `Hsap`) describe the assembly but do not identify it, so one Version
can hold several assemblies of one species.
Orthology is the one exception: `orthology.tsv` and `orthology.bundle` stay shared across the whole Version.

Every `GET` under `/versions` is public (no token): `GET /versions`, `GET /versions/{name}/detail`,
`GET /versions/{name}/orthologies`, `GET /versions/{name}/assemblies`, `GET /versions/{name}/assemblies/{id}`.
Every other new endpoint below is admin-only. Apart from those GETs, endpoints that needed a token before still do.

## New endpoints

| Endpoint | Purpose |
|---|---|
| `GET /versions/{name}/orthologies?page=&page_size=` | Paged `orthology.tsv` uploads of the Version, newest first: `{ files: FileDetail[], total, page, pageSize }` (defaults `page=1`, `page_size=20`, max 100). Same entries as `orthologyTSV` in `GET /versions/{name}/detail`, which still returns them all for now. |
| `GET /jobs/{id}` | One job, e.g. an id from an upload's `X-Jobs` header, for polling: the same fields as a `GET /jobs` item plus `assemblyVersionId` (`null` for orthology), `createdAt`, `updatedAt`, `startedAt`, `completedAt`. `400` non-integer id, `404` unknown id. |
| `GET /versions/{name}/assemblies` | List assemblies; each item has its own `status`. |
| `GET /silencingseqs/{species}?ids=\|geneIds=&version=` | One species' dsRNA silencing sequences; same query params and response as `GET /silencingseqs`. Records and genes of other species are never returned, even when they use the same dsRNA ID. Public. |
| `POST /versions/{name}/assemblies` | Create. Body `{ "name": "Human / GRCh38", "speciesName": "Homo sapiens", "infoUrl"?: "https://…" }` → `201`. `speciesCode` is derived: first letter of the first word (uppercased) + first 3 letters of the second (lowercased), e.g. `Tribolium castaneum` → `Tcas`; `400` if `speciesName` is not at least two such words. Several assemblies may share a species in one Version. The `name` also names the assembly's upload folder (runs of characters other than letters, digits, spaces and `._-()` become `_`) and must give a folder name no other assembly of the version has, ignoring case (`400` otherwise); JBrowse2 shows the assembly as `{versionName} — {name}`. |
| `GET /versions/{name}/assemblies/{id}` | Assembly detail: `status` + per-file-type `files`. `404` if the id is not in this Version. |
| `PATCH /versions/{name}/assemblies/{id}` | Partial update of `infoUrl` (`""` removes the link) → `200` with the assembly. `name`, `speciesName` and `speciesCode` cannot be changed (`400`): the name names the assembly's upload folder and its JBrowse2 label. |
| `PUT /versions/{name}/assemblies/{id}/image` | `multipart/form-data` field `image`: PNG, JPEG or WebP, max 5 MiB → `200` with the assembly. Replaces any previous image. `400` wrong type, `413` too large. |
| `DELETE /versions/{name}/assemblies/{id}/image` | `204`. Removes the image (also when there is none). |
| `DELETE /versions/{name}/assemblies/{id}` | `204`. `422` if the assembly has `PENDING`/`RUNNING` jobs. `404` if the id is not in this Version. Removes that assembly's files, jobs, ES indices and JBrowse2 data; never touches the shared `orthology.tsv`. |

Every assembly object (list, detail, version detail's `assemblies[]`, create/update responses) also has
`imagePath` (served by nginx at `/{imagePath}`, like `filePath`; new path on each upload) and `infoUrl`,
both `null` when unset.

## Breaking changes

### `POST /uploads` (tus) — new required metadata `assembly`
- `assembly` = the target assembly's numeric `id` (from `GET /versions/{name}/assemblies`), not its species code. Required for every `fileType` **except `orthology.tsv` and `orthology.bundle`** (which take none).
- `jbrowse.track.bundle` covers exactly one assembly, named by `assembly`; every track in it is filed under that assembly. Its `manifest.csv` columns are unchanged.
- New `400`s: `"<fileType>" uploads require an "assembly" metadata field`; `"assembly" metadata must be an assembly id, got "X"` (for example a species code); `assembly "X" not found in version "Y"` (unknown id, or an id from another Version).
- The `409` "job already pending or running" check is now per assembly, so two species can upload the same file type concurrently. It now blocks while any job works on one of the assembly's files of that type (before: only a job whose type equals the file type, which never matched `genomic.fna`). `jbrowse.track`, `orthology.tsv`, `species.synonym` and the bundle types are exempt. Message ends `for this assembly` (was `for this version`).
- `dsrna.csv` is accepted for an assembly of any species (was: only when the global `main_species` was `Tcas`); the `dsrna.csv uploads are only supported…` `400` is gone.
- `species.synonym` also accepts dsRNA-to-gene mappings named `dsrna_gene*` (as well as `ib_tc*`), 2 columns: dsRNA ID, gene ID. They fill `geneIds` in `GET /silencingseqs/{species}`.
- `species.synonym` keeps its own `species` field (which species the file describes) and now also needs `assembly`.
- Jobs in the `X-Jobs` response header gain `AssemblyVersionID` (`null` for `orthology.tsv` and `orthology.bundle`).

### `POST /uploads` (tus) — bundles may also be `.zip`
- `orthology.bundle` and `jbrowse.track.bundle` accept a `.zip` archive as well as `.tar.gz`, with the same `manifest.csv` inside.
- The `400` for a wrong extension now reads `<fileType> uploads must be a .tar.gz or .zip archive`.
- A `.zip` whose content is not a zip is refused with `422` `uploaded file is not a valid zip`.

### `GET /versions/{name}/detail` — response reshaped
| Before | After |
|---|---|
| `files: { genomic.fna, …, orthology.tsv[], jbrowse.track[] }` | `files` removed |
| — | `orthologyTSV: FileDetail[]` (top level, shared). Unpaged; `GET /versions/{name}/orthologies` returns the same entries, paged |
| — | `assemblies: [{ id, versionId, name, speciesName, speciesCode, …, status, files }]` — `files` has the same per-type buckets minus `orthology.tsv`, plus `species.synonym[]` and `jbrowse.track.bundle[]` (bundle archives with their `JBROWSE.TRACK.BUNDLE` job; the extracted tracks stay in `jbrowse.track[]`) |
| — | `orthologyBundle: FileDetail[]` (top level, shared): orthology bundle archives with their `ORTHOLOGY.BUNDLE` job; the extracted files stay in `orthologyTSV`. A failed bundle extracts nothing, so its job's `error` is the only place the failure shows |
| `status` from the whole Version's jobs | `status` rolled up across every assembly + orthology: `PROCESSING` > `ERROR` > `READY` > `DRAFT`. No file is required, so `MISSING_REQUIRED_FILE` now only means zero assemblies |

### `POST /versions/{name}/release` — same request, per-assembly behavior
- Still no body. Validates that the current files' jobs are all DONE, then sets this Version as the app's default, writes `.default-version`, and best-effort promotes every assembly's JBrowse2 view in the default session; it no longer enqueues BLAST/JBrowse2 jobs or deletes previous versions' databases. All BLAST DB builds/publishes and JBrowse2 setup happen per uploaded file (upload jobs promote their own view only when their version is currently default).
- Preconditions remain: at least one Assembly Version; all jobs of every assembly's current completed files and of the shared orthology files must be `DONE` (`422` otherwise).
- The response's `jobs` list is always empty.

## Same shape, changed behavior

| Endpoint | Change |
|---|---|
| `POST /versions` | `name` must be 1-64 characters of letters (any case), digits, spaces, `.`, `_` or `-`, starting with a letter or digit and not ending with a space; otherwise `400` with that rule as the message. A name that matches an existing version's ignoring letter case and counting spaces as `_` (`tcas_5.2` when `Tcas 5.2` exists) is `400 version already exists: …`, naming that version. Before, any name was accepted, including `.` or `..` (unsafe as the version's upload folder) and names that shared another version's Elasticsearch indexes. Existing versions are unaffected. |
| `GET /versions`, `GET /public/versions` | `status` (and the `?status=` filter) uses the rolled-up status above. |
| Every `status` (version, assembly) | Counts only the jobs that still describe the version, so a failure can be cleared: the latest attempt per file and job type, any file-less job only if latest of its type, no jobs of deleted files, and only the latest `orthology.bundle`. Before, any failed job ever (of a deleted `orthology.tsv`, a failed bundle, an old file-less job) kept `ERROR` for good. |
| `DELETE /versions/{name}/assemblies/{id}` | Also removes the assembly's BLAST databases and unpublishes their entries from the BLAST container's in-memory list (best-effort); no BLAST job is enqueued. |
| `DELETE /versions/{name}` | Also removes its assemblies' BLAST databases. |
| `DELETE /upload-files/{id}` | Also accepts `genomic.fna`, `genomic.gff`, `rna.fna`, `cds.fna`, `protein.faa` and `dsrna.csv` (was: `422`), with new job types `GENOMIC.FNA:DELETE`, `GENOMIC.GFF:DELETE`, etc. Wait for the job to be `DONE` before uploading a new file of the type: until then `POST /uploads` answers `409`. New `409`s: another job works on that type's file, the file was replaced by a newer one, or a `genomic.fna` whose assembly still has a `genomic.gff` or `jbrowse.track` file. BLAST databases are removed and unpublished from SequenceServer's in-memory list (best-effort); re-uploading the file rebuilds and publishes it immediately. |
| `DELETE /upload-files/{id}` | `409` while a job of the file is still pending or running (was: only while another delete job was). A file deleted while it was being loaded could leave its data searchable for good. |
| `DELETE /upload-files/{id}` (`jbrowse.track`) | Also removes the track's copied data files from JBrowse2 (before: they stayed publicly served under `/jbrowse2/`) and its default-session entry. |
| `GET /versions`, `GET /versions/{name}/detail` | No longer need a token (were admin-only). Responses are unchanged, so they include `createdBy`/`updatedBy`, file paths and job errors. |
| `GET /search` | New optional `species` param: that species' matches come back as `genes`. Without it the search covers every species and prefers none, so `genes` is never returned (was: matches of the configured `main_species` always came back as `genes`); send `species=Tcas` for the old behaviour. Every other match comes back as `orthologies` when it is in an orthology file, else as `otherGenes` with its `species` (e.g. `{ "species": "Lyst", "gene": "GSLYS_00000001001" }`). `orthologs` groups are sorted alphabetically by species (was: main species first). |
| `DELETE /versions/{name}` | Also cascades to all assemblies and their JBrowse2 data. |
| Every response with a `filePath` | Files are stored under the name they were uploaded with again (between 2026-10-24 and 2026-11-01 the name carried an 8-character tag from the upload ID, `genomic-3fa85f64.gff.gz`; those files keep it). Bundle files are extracted into `{archive name}-{8 characters of the bundle's upload ID}/` (was: the bundle's full upload ID) and keep their own names. |
| `POST /uploads` (tus) | A file of a one-file-per-assembly type (below) uploaded under its predecessor's name replaces it in place. Any other upload whose name is already stored in its assembly's folder (the version's folder for orthology) is refused with 409 at creation: delete the stored file, or rename. A bundle name is refused while a bundle of that name is still being processed. If two same-named uploads were both in progress, the second is refused with 409 when it completes. |
| `POST /uploads` (tus) | When an upload of `genomic.fna`, `genomic.gff`, `rna.fna`, `cds.fna`, `protein.faa` or `dsrna.csv` completes, the assembly's previous files of that type are removed from disk and soft-deleted (gone from `GET /upload-files`, no longer in `totalFileSize`), whatever their name. A previous file with a `PENDING`/`RUNNING` job is kept until the next upload of its type. |
| `GET /search`, `GET /search/_suggest`, `GET /genes/{species}` | After a `genomic.gff`, `rna.fna`, `cds.fna` or `protein.faa` is replaced and the new file's jobs are done, genes, synonyms and sequences that only the replaced file had are no longer returned (before: they stayed searchable). |
| `GET /genes/{species}` | Each entry gains `assemblyVersionId` and `assemblyKey` (e.g. `6`, `"v4a6"`), the assembly its data comes from. A gene that several assemblies of the species have comes back once per assembly, each with that assembly's data only (was: one merged entry). |
| `GET /orthology/{species}` | No request/response change; reads now span every species' index in the Version. |
| `GET /search/_suggest` | New optional `species` param: suggests only that species' synonyms, ranked the same way. Without it, unchanged (every species). Needs `es:migrate` on deploy, which adds the field it reads to existing synonym indexes. |
| `POST /uploads` (tus) | `species.synonym` also accepts user-defined synonyms: a `*.csv.gz` with the columns `gene_id`, `type` (free text) and `synonym`, whose name does not start with `fb_synonym_`, `fbgn_fbtr_fbpp_`, `ib_tc` or `dsrna_gene`. Before, the job of such a file failed with `unrecognised synonym file`. |
| `GET /upload-files/templates/{fileType}` | Also serves `species.synonym`: a header-only `species.synonym.csv` for user-defined synonyms. The `400` for a type without a template now reads `no template for fileType "…"`. |
| `GET /genes/{species}` | New `synonyms: [{ type, synonym }]`: the gene's user-defined synonyms in that assembly, omitted when it has none. |
| `GET /search`, `GET /search/_suggest` | Also match user-defined synonyms; suggestions rank them last. No shape change. A species search that matches one returns that species' `genes` instead of falling back to other species. |
| `GET /jobs` | New optional `type` filter: one job type, exact match (e.g. `?version=v1&type=GENOMIC.FNA:SETUP_BLAST`). An unknown type is `400 invalid type filter`. Without `type`, every job is listed as before. |

## Deprecated

| Endpoint | Use instead |
|---|---|
| `GET /public/versions` | `GET /versions` (now public, paged, same `status`). Kept until the frontend has migrated, then removed. |
| `GET /silencingseqs` | `GET /silencingseqs/{species}`. The old route now always means `Tcas` (was: the configured `main_species`, `400` unless it was `Tcas`). Kept until the frontend has migrated, then removed. |

## Unchanged

`GET/DELETE /upload-files`, `/uploads/{id}` (PATCH/HEAD/DELETE), `/health`, `/docs`.

## Not available yet
- `GET /upload-files` does not report which assembly a file belongs to, and has no `assembly=` filter.
