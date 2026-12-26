package handlers

import (
	"fmt"
	"testing"

	"github.com/EMOBase/emobase-genomics/internal/pkg/jobpayload"
)

// User-defined synonym files may have any name, so they are what is left once
// the known names are taken: a dsRNA mapping is a .csv.gz too and must keep its
// own parser, or its uploads would start failing on the missing header.
func TestParserForFile_UserCSVOnlyWhenNoKnownNameMatches(t *testing.T) {
	h := NewSynonymHandler(nil, nil, nil, nil, "p")
	for name, want := range map[string]string{
		"genes.gff3.gz":                    "*parser.GFF3SynonymParser",
		"fb_synonym_fb_2024_01.tsv.gz":     "*parser.FlyBaseSynonymParser",
		"fbgn_fbtr_fbpp_fb_2024_01.tsv.gz": "*parser.FlyBaseGeneRNAProteinMapParser",
		"ib_tc_mapping.csv.gz":             "*parser.IBTCParser",
		"dsrna_gene_map.csv.gz":            "*parser.IBTCParser",
		"My Synonyms.CSV.gz":               "*parser.CustomCSVParser",
		"synonyms.csv.gzip":                "*parser.CustomCSVParser",
		"synonyms.tsv.gz":                  "<nil>",
	} {
		got := h.parserForFile(jobpayload.SpeciesSynonymPayload{FilePath: "/up/v1/a/" + name, Species: "Tcas"})
		if s := fmt.Sprintf("%T", got); s != want {
			t.Errorf("%s: parser %s, want %s", name, s, want)
		}
	}
}
