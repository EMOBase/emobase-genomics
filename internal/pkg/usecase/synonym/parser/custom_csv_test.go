package parser

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/EMOBase/emobase-genomics/internal/pkg/entity"
)

func parseCustomCSV(content string) ([]string, error) {
	synCh, errCh := NewCustomCSVParser("Tcas").Parse(context.Background(), strings.NewReader(content))
	var got []string
	for s := range synCh {
		got = append(got, s.Gene+" | "+s.Type+" | "+s.Synonym)
	}
	return got, <-errCh
}

// What a spreadsheet exports loads as the user meant it, and every type gets
// the custom prefix: a user's "SYMBOL" must never pass for the internal type,
// which would make it the gene's symbol.
func TestCustomCSVParser_LoadsSpreadsheetExports(t *testing.T) {
	for _, tc := range []struct {
		name, content string
		want          []string
	}{
		{
			"types keep the user's text behind the prefix",
			"gene_id,type,synonym\nTC1,Lab name,verm-2\nTC1,SYMBOL,v\n",
			[]string{"Tcas:TC1 | CUSTOM:Lab name | verm-2", "Tcas:TC1 | CUSTOM:SYMBOL | v"},
		},
		{
			"BOM, CRLF, spaces around values",
			"\ufeffgene_id,type,synonym\r\n TC1 , Lab name , β-cat \r\n",
			[]string{"Tcas:TC1 | CUSTOM:Lab name | β-cat"},
		},
		{
			"quoted comma, and a colon in the synonym",
			"gene_id,type,synonym\nTC1,Paper,\"kinase, putative\"\nTC1,Paper,EC:2.7\n",
			[]string{"Tcas:TC1 | CUSTOM:Paper | kinase, putative", "Tcas:TC1 | CUSTOM:Paper | EC:2.7"},
		},
		{
			"columns in another order",
			"synonym,gene_id,type\nverm-2,TC1,Lab name\n",
			[]string{"Tcas:TC1 | CUSTOM:Lab name | verm-2"},
		},
		{
			"empty rows",
			"gene_id,type,synonym\nTC1,Lab name,verm-2\n\n,,\n , ,\n",
			[]string{"Tcas:TC1 | CUSTOM:Lab name | verm-2"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parseCustomCSV(tc.content)
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(got, tc.want) {
				t.Errorf("got  %q\nwant %q", got, tc.want)
			}
		})
	}
}

// The uploader sees only the job's error, so it must say what is wrong and,
// for a row, on which line. Each of these would otherwise be indexed wrongly
// (a lossy "β", two synonyms under one document ID) or fail in Elasticsearch
// with an error that names no row.
func TestCustomCSVParser_RefusesBadFilesNamingTheLine(t *testing.T) {
	const header = "gene_id,type,synonym\n"
	for _, tc := range []struct {
		name, content string
		want          []string // parts of the error
	}{
		{"empty file", "", []string{"first line", "gene_id,type,synonym"}},
		{"no header", "TC1,Lab name,verm-2\n", []string{"first line", "TC1,Lab name,verm-2"}},
		{"semicolon-separated", "gene_id;type;synonym\nTC1;Lab name;verm-2\n", []string{"first line", "gene_id;type;synonym"}},
		{"extra column", "gene_id,type,synonym,note\n", []string{"first line", "note"}},
		{"repeated column", "gene_id,type,type\n", []string{"first line"}},
		{"header only", header + ",,\n", []string{"no synonyms"}},
		{"missing gene", header + "TC1,a,b\n,Lab name,verm-2\n", []string{"line 3", "gene_id is required"}},
		{"missing type", header + "TC1,,verm-2\n", []string{"line 2", "type is required"}},
		{"missing synonym", header + "TC1,Lab name, \n", []string{"line 2", "synonym is required"}},
		{"missing field", header + "TC1,Lab name\n", []string{"line 2", "number of fields"}},
		{"colon in the type", header + "TC1,a:b,c\n", []string{"line 2", `must not contain ":"`}},
		{"type too long", header + "TC1," + strings.Repeat("β", 65) + ",c\n", []string{"line 2", "at most 64 characters"}},
		{"ID over Elasticsearch's limit", header + "TC1,a," + strings.Repeat("x", 500) + "\n", []string{"line 2", "too long", "512"}},
		{"not UTF-8", header + "TC1,a,\xdf-cat\n", []string{"line 2", "synonym is not valid UTF-8"}},
		{"line break in a value", header + "TC1,a,\"b\nc\"\n", []string{"line 2", "line break"}},
		{"line number after a blank line", header + "TC1,a,b\n\nTC1,,b\n", []string{"line 4", "type is required"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := parseCustomCSV(tc.content)
			if err == nil {
				t.Fatal("no error")
			}
			for _, part := range tc.want {
				if !strings.Contains(err.Error(), part) {
					t.Errorf("error %q does not contain %q", err, part)
				}
			}
		})
	}
}

// The limits themselves are allowed: a type of 64 characters (not bytes) and
// a document ID of exactly 512 bytes.
func TestCustomCSVParser_AcceptsValuesAtTheLimits(t *testing.T) {
	longType := strings.Repeat("β", maxCustomTypeLength)
	fill := maxDocumentIDBytes - len("Tcas:TC1:custom:a:")
	content := "gene_id,type,synonym\nTC1," + longType + ",x\nTC1,a," + strings.Repeat("x", fill) + "\n"
	got, err := parseCustomCSV(content)
	if err != nil || len(got) != 2 {
		t.Fatalf("got %d synonyms, error %v, want both rows", len(got), err)
	}
}

// Two synonyms of one user-defined type both stay: unlike a gene's one SYMBOL
// or NAME, they must not share a document ID, even for a type of that name.
func TestCustomSynonyms_OfOneTypeHaveTheirOwnIDs(t *testing.T) {
	a := entity.Synonym{Gene: "Tcas:TC1", Type: entity.SYNONYM_TYPE_CUSTOM_PREFIX + "SYMBOL", Synonym: "a"}
	b := entity.Synonym{Gene: "Tcas:TC1", Type: entity.SYNONYM_TYPE_CUSTOM_PREFIX + "SYMBOL", Synonym: "b"}
	internal := entity.Synonym{Gene: "Tcas:TC1", Type: entity.SYNONYM_TYPE_SYMBOL, Synonym: "a"}
	if a.GetID() == b.GetID() || a.GetID() == internal.GetID() {
		t.Errorf("IDs %q, %q and internal %q must all differ", a.GetID(), b.GetID(), internal.GetID())
	}
}
