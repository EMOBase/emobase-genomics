# Plan: User-defined synonyms

Status: implemented on 2026-12-23.

## Goal

An admin uploads a CSV of their own gene synonyms, with three columns: `gene_id`, `type`,
`synonym`. They choose the `type` freely. Then:

1. `GET /genes/{species}` returns them in a new `synonyms` field.
2. Searching for one of these synonyms finds its gene.
3. No user type can be mistaken for one of ours (`SYMBOL`, `NAME`, `OLD_ID`, …).

Out of scope: editing synonyms one by one through the API, uploads by non-admins (`/uploads`
stays admin-only), and the frontend changes.

## Design in short

- The CSV is uploaded as the existing `species.synonym` file type. A new parser handles it.
- Each row becomes a normal synonym document whose type is `CUSTOM:` + the user's type
  (`Lab name` is stored as `CUSTOM:Lab name`).
- `GET /search` then finds them with no change, because it matches the `synonym` field of every
  document whatever its type.
- `GET /genes/{species}` and `GET /search/_suggest` need small changes.
- There is no MySQL migration, no new Elasticsearch field and no `es:migrate` run.

## Agreed decisions

| Topic | Decision | Why |
|---|---|---|
| Content of `synonyms` | Only user-defined synonyms. | Ours already have their own fields (`symbol`, `fullname`, `previousIds`, `mRNAs`, …). |
| File type | Extend `species.synonym`. | Upload, delete, archive checks, status, release and version detail already work for it. |
| `gene_id` not in the assembly | Accepted, not reported. | The CSV may be uploaded before the GFF, so a check at that point would reject valid files. |
| Autocomplete | Suggests them, at the lowest rank (boost 1, like `OTHER`). | Current suggestions keep their order. |
| Bad files | No check of the whole file before indexing. The job stops at the first bad row, and the admin deletes or replaces the file. | Every document carries its file's `file_id`, so a file's rows can be removed. The remaining gap is under [Known limits](#known-limits). |

## File format

```csv
gene_id,type,synonym
TC016177,Lab name,vermilion-2
TC016177,Publication,"kinase, putative"
TC000291,Lab name,wg-like
```

- **Upload:** gzipped, like every other single-file upload (`my_synonyms.csv.gz`), with the
  `species` and `assembly` metadata that `species.synonym` already requires.
- **File name:** any `*.csv.gz` or `*.csv.gzip` that does not start with a prefix already in use
  (`fb_synonym_`, `fbgn_fbtr_fbpp_`, `ib_tc`, `dsrna_gene`). Those keep their current parsers.
- **Template:** `GET /upload-files/templates/species.synonym` returns a file with only the header,
  from the same endpoint as the bundle manifests. It has no example rows, which could be uploaded
  by mistake.
- **`gene_id`:** without the species prefix, as in the dsRNA mapping files. The stored gene is
  `{species}:{gene_id}`.

Validation rules:

| Rule | Why |
|---|---|
| The header must be exactly the three columns, in any order. | Catches a misnamed file, or a `;`-separated export from Excel, with a clear message. |
| All three values are required. They are trimmed, and fully blank rows are skipped. | Spreadsheet exports often end with empty rows. |
| `type` is at most 64 characters and contains no `:`. | `:` separates the parts of the document ID, so `a` + `b:c` and `a:b` + `c` would overwrite each other. |
| The document ID is at most 512 bytes. | Elasticsearch's limit. One longer ID makes it refuse the whole batch. |
| Valid UTF-8, no control characters. A leading BOM is removed. | Go's JSON encoder silently replaces invalid bytes, so `β` in a non-UTF-8 export would be corrupted. |
| At least one data row. | With no document there is no index, and setting the alias would fail with an unclear error. |

Rows are checked as they are read, like in the other synonym parsers. The job fails at the first
bad row, naming its line, and the existing `OnFailure` removes the rows already indexed from that
file.

## API changes

### `GET /genes/{species}`

```json
{
  "id": "TC016177",
  "symbol": "vermilion",
  "synonyms": [
    { "type": "Lab name", "synonym": "vermilion-2" },
    { "type": "Publication", "synonym": "kinase, putative" }
  ]
}
```

- `type` is returned as the user wrote it, without `CUSTOM:`.
- Sorted by type, then synonym. Omitted when the gene has none, like `previousIds`.
- Each entry lists only its own assembly's synonyms. If a version has two assemblies of one
  species, upload the file to each.
- The query parameters are unchanged: `symbol=` still matches only real `SYMBOL` synonyms. To
  find a gene by a user-defined synonym, use `GET /search`, then `ids=`.

### `GET /search`

The response shape does not change. A user-defined synonym returns its gene in `genes`,
`matchedGenes`, `orthologies` or `otherGenes`, like any other synonym. In `orthologies`, the
matched value also appears in the existing `synonyms: string[]` of that gene.

One effect to expect: a species search that used to find nothing, and fell back to other
species' orthologs, now returns that species' gene if a user-defined synonym matches.

### `GET /search/_suggest`

Also suggests user-defined synonyms, ranked last.

## Implementation steps

1. **Type prefix**, in [synonym.go](../../internal/pkg/entity/synonym.go): add the constant
   `SYNONYM_TYPE_CUSTOM_PREFIX = "CUSTOM:"`. `GetID` needs no change: these types fall into the
   branch that includes the synonym, so a gene can have several of one type.

2. **Parser**, in a new `usecase/synonym/parser/custom_csv.go`, implementing `ISynonymParser`:
   - Use `encoding/csv`. The other parsers split on `,`, which breaks on quoted commas.
   - Check and emit row by row, and stop at the first error, like the other parsers.

3. **Parser selection**, in `parserForFile`
   ([synonym.go:98](../../internal/pkg/usecase/worker/handlers/synonym.go#L98)): add the
   `.csv.gz` / `.csv.gzip` case last, after the existing prefixes.

4. **Gene details**, in [genes.go](../../internal/pkg/usecase/search/genes.go#L109):
   - Add `Synonyms []GeneSynonym` (`json:"synonyms,omitempty"`) to `GeneDetail`, with a new
     `GeneSynonym{Type, Synonym}` struct. Do not return `entity.Synonym`: it would expose `file_id`.
   - In the loop over `geneSynonyms`, collect user-defined ones separately and `continue` before
     `geneAssemblies` is filled. Otherwise a row for a gene that this assembly does not have
     would add an entry with nothing but an ID.

5. **Result limit**, in `FindByGenes`
   ([es.go:271](../../internal/pkg/repository/synonym/es.go#L271)): raise `size` from 1000 to
   10000, Elasticsearch's default maximum. The limit covers all requested genes together, and
   anything beyond it is dropped silently and in no fixed order. More synonyms per gene make it
   easier to lose a symbol or transcript when many `ids` are requested.

6. **Suggestions**, in `Suggest`
   ([es.go:289](../../internal/pkg/repository/synonym/es.go#L289)): add one context with
   `"prefix": true`, so it matches every user type: `CUSTOM:` without a species,
   `{species}|CUSTOM:` with one.

7. **Failure cleanup**, in `OnFailure` of the synonym handler: use `DeleteByFileIDs`, which
   refreshes the index first. Found while testing: the plain delete by file ID could not see the
   rows indexed just before the failure, so they stayed searchable. This applied to every
   `species.synonym` file. Deleting a file that failed before anything was indexed also failed,
   because its index did not exist: a missing index now counts as nothing to delete.

8. **Docs:** `docs/openapi.yaml` (accepted `species.synonym` files, `GeneDetail.synonyms`,
   suggestion ranking), `docs/api-changes-multi-species.md`, and the synonym notes in
   `CLAUDE.md`. In OpenAPI, name the new schema `GeneSynonym`: an unused `Synonym` schema with
   our internal types already exists there.

Deploy the workers and the API together. An older worker fails a user CSV with
`unrecognised synonym file`.

## Tests

| Test | What it protects |
|---|---|
| A CSV type `SYMBOL` is stored as `CUSTOM:SYMBOL`; `symbol=` does not match it and `GeneDetail.symbol` does not change. | User types never pass for ours. |
| A bad row stops the parser with an error naming its line. | The admin can find and fix it. |
| Quoted comma, BOM, blank last rows, reordered columns. | Real spreadsheet exports load. |
| `;` separator, wrong header, header only, `:` in the type, ID over 512 bytes, invalid UTF-8. | Each is refused with a clear message. |
| `ib_tc*.csv.gz` and `dsrna_gene*.csv.gz` still use the dsRNA parser. | No change for existing files. |
| Two assemblies: each entry has only its own synonyms, and a gene known only from a CSV row adds no entry. | No mixing between assemblies, no empty entries. |
| `/search` on a user-defined synonym returns its gene. | The main request. |
| The `Suggest` request body, with and without a species (extends the existing test). | Existing types keep their boosts. |

Verified end to end on 2026-12-23, with the real API and worker on throwaway MySQL 8.0 and
Elasticsearch 8.17.4 containers:

- A CSV uploaded before the GFF is found by `/search` and `/search/_suggest` (with and without
  `species`), and returned by `/genes` for its own assembly only.
- The user-defined synonyms are still there after the GFF is re-uploaded.
- A file whose bad row comes after 1,200 good ones fails naming that line, keeps none of its rows,
  and leaves another file's rows alone.
- Deleting the CSV removes its synonyms from all three endpoints.
- The `prefix` option of step 6 works on our index template: it matches every user type, ranks them
  last and respects the species filter.

## Known limits

- **Updating a file.** As for every `species.synonym` file, a second upload under the same name is
  refused with 409. Upload the new file under another name and, once its job is done, delete the
  old one.
- **Overlapping files.** If two files contain the same row, the last one indexed owns it, and
  deleting that file removes the row although the other file still has it. This is L3 in
  `ISSUES.md`. Document IDs stay content-based, as decided for A1.
- **Letter case in types.** `Lab name` and `lab name` give the same document ID, so for the same
  gene and synonym only the last one is kept.
- **A bad file can take rows from an earlier one.** Follows from the previous limits: the rows a
  failing file indexed before its bad row include any it shares with an earlier file, and
  `OnFailure` removes them. They come back when a corrected file containing them is loaded, or when
  the earlier file is deleted and uploaded again. This is the same gap already accepted for GFF
  files (A1 in `ISSUES.md`).
- **Unknown genes.** A row whose `gene_id` is not in the assembly can still be found by
  `/search`, but `GET /genes/{species}` returns nothing for it. The same happens when a later GFF
  drops the gene.
- **Failed file.** It sets the assembly's status to `ERROR` until it is deleted, like any
  `species.synonym` file.
