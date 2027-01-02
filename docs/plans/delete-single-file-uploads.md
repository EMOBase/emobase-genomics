# Plan: Delete uploaded files of the one-file-per-assembly types

Status: implemented on 2026-12-24.

## Goal

`DELETE /upload-files/{id}` also accepts `genomic.fna`, `genomic.gff`, `rna.fna`, `cds.fna`,
`protein.faa` and `dsrna.csv`. Once its job is done, nothing of the file is left: not on disk, in
search, in BLAST or in JBrowse2. The admin may then upload a new file or leave the slot empty.

Uploading over an existing file still replaces it, unchanged.

Out of scope: `species.synonym`, `orthology.tsv` and `jbrowse.track` (already deletable), bundles,
bulk deletion, and the frontend.

## Agreed decisions

| Topic | Decision | Why |
|---|---|---|
| `genomic.fna` while the assembly has a `genomic.gff` or `jbrowse.track` file | Refused with 409: delete those first, or replace the `genomic.fna`. | They are drawn on its JBrowse2 assembly. Nothing would add them back after a re-upload. |
| Files of the default or a released version | Allowed. | An assembly of the default version can already be deleted. |
| BLAST | The database is removed and unpublished from SequenceServer at once. A re-uploaded file is rebuilt and published immediately during upload processing. | A deleted file must not stay searchable. BLAST databases are now built and published at upload time. |
| Archived version | Refused with 409, as for every other delete. | Existing rule. |

## What each delete job removes

Every job then removes the file from disk and soft-deletes its record, last, so that a job requeued
after a worker crash can run again from the start.

| Job | Elasticsearch | BLAST | JBrowse2 |
|---|---|---|---|
| `DSRNA.CSV:DELETE` | the assembly's dsRNA indexes | | |
| `CDS.FNA:DELETE` | its `CDS` sequences | | |
| `RNA.FNA:DELETE` | its `TRANSCRIPT` sequences | `-rna` | |
| `PROTEIN.FAA:DELETE` | its `PROTEIN` sequences | `-protein` | |
| `GENOMIC.GFF:DELETE` | the assembly's genomic location indexes, the GFF's synonyms | | annotation track, its aggregate text index |
| `GENOMIC.FNA:DELETE` | | `-genome` | the assembly and its view |

Documents of the *earlier* files of the type go too. A replaced file's documents are only removed
once the new file's job succeeds, so after a failed replacement the old ones are still searchable.

## Rules that keep it safe

1. **Only the current file** (the latest completed one of its type) can be deleted, else 409. An
   older record's delete would take the current file's index with it.
2. **No delete while a job works on a file of that type**, and for `genomic.fna` none while a
   `jbrowse.track.bundle` is being extracted, else 409.
3. **No upload is stored while a delete it would race with is pending or running**, else 409. That
   is a delete of its own type, and for `genomic.gff`, tracks and track bundles a delete of the
   `genomic.fna`. Checked when the upload is created and again when it finishes, since an upload can
   start before the delete.
4. **A deleted GFF never comes back.** When a `genomic.fna` job is done, it queues the JBrowse2 setup
   of the assembly's last GFF. That lookup must skip deleted files and a GFF being deleted.
5. **Delete jobs unpublish BLAST databases directly** through the registry (`DELETE /_emobase/databases`, best-effort); no container restart or release job is involved.

## Steps

1. `entity/job.go`: six `:DELETE` job types and descriptions.
2. `blastdb`: `RemoveDatabase`, for one database of one assembly.
3. `repository/sequence`: `DeleteReplaced` accepts a missing index, or a file that failed before
   anything was indexed could never be deleted.
4. `repository/job`: `FindDoneByAssemblyVersionAndTypes` skips deleted files (rule 4).
5. `scripts/delete_jbrowse_gff.sh`: the annotation track and aggregate text index. The
   `genomic.fna` job uses the existing `delete_jbrowse_version.sh`.
   `setup_jbrowse2_gff.sh` rebuilds that index from the new GFF every time: `text-index` skips an
   assembly that has one, and another assembly's GFF used to index this one's other tracks.
6. `handlers/delete_single_file.go`: one handler with a list of cleanup steps per type, registered
   in `cmd/worker/worker.go`. `DeleteBlastDatabase` removes the database files and calls
   `blastClient.Unpublish`.
7. `usecase/upload`: `deletableFileTypes`, and rules 1 to 3. `api/handler`: the new errors as 409.
8. Docs: `openapi.yaml`, `CLAUDE.md`, `docs/api-changes-multi-species.md`.

## How it is verified

- Unit tests for every rule above, and for what each step deletes and leaves alone.
- The JBrowse2 scripts run on a real JBrowse2 config with two assemblies: only the deleted one's
  data may change, and re-uploading must restore it.
- End to end on real MySQL and Elasticsearch: upload, delete, check, re-upload.

## Known limits

- **A shared synonym can go with the GFF.** A synonym found in both the GFF and a
  `species.synonym` file is one document, owned by the file indexed last. If that was the GFF,
  deleting the GFF removes it until the other file is uploaded again.
- **The 409 checks are not locked**, like the archive check (ISSUES.md A2): a delete and an upload
  requested in the same instant can still pass each other.
- **An assembly with many tracks takes many deletes** before its `genomic.fna` can go. There is no
  bulk delete.
