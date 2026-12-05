package parser

import (
	"context"
	"errors"
	"sort"
	"strings"
	"testing"

	"github.com/EMOBase/emobase-genomics/internal/pkg/entity"
)

func gff(lines ...string) string {
	return "##gff-version 3\n" + strings.Join(lines, "\n") + "\n"
}

func parseAll(t *testing.T, content string) ([]entity.Synonym, error) {
	t.Helper()
	p := NewGFF3SynonymParser("Lsta", "ID", 0, 0, nil)
	synCh, errCh := p.Parse(context.Background(), strings.NewReader(content))
	var res []entity.Synonym
	for s := range synCh {
		res = append(res, s)
	}
	return res, <-errCh
}

func byGene(synonyms []entity.Synonym) []string {
	res := make([]string, 0, len(synonyms))
	for _, s := range synonyms {
		res = append(res, s.Gene+" "+string(s.Type)+" "+s.Synonym)
	}
	sort.Strings(res)
	return res
}

func assertSynonyms(t *testing.T, got []entity.Synonym, want []string) {
	t.Helper()
	sort.Strings(want)
	g := byGene(got)
	if strings.Join(g, "\n") != strings.Join(want, "\n") {
		t.Fatalf("synonyms:\n got  %q\n want %q", g, want)
	}
}

func TestGFF3SynonymParser_ChildrenAfterOtherGene(t *testing.T) {
	content := gff(
		"s1\tEviAnn\tgene\t1\t100\t.\t+\t.\tID=G1",
		"s1\tEviAnn\tmRNA\t1\t100\t.\t+\t.\tID=G1-mRNA-1;Parent=G1;transcript_id=T1",
		"s1\tEviAnn\tCDS\t1\t100\t.\t+\t0\tID=G1-mRNA-1:CDS:1;Parent=G1-mRNA-1;protein_id=P1",
		"s1\tEviAnn\tgene\t200\t300\t.\t+\t.\tID=G2",
		"s1\tEviAnn\tmRNA\t200\t300\t.\t+\t.\tID=G2-mRNA-1;Parent=G2;transcript_id=T2",
		"s1\tEviAnn\tmRNA\t1\t90\t.\t+\t.\tID=G1-mRNA-2;Parent=G1;transcript_id=T1b",
		"s1\tEviAnn\texon\t1\t90\t.\t+\t.\tID=G1-mRNA-2:exon:1;Parent=G1-mRNA-2",
		"s1\tEviAnn\tCDS\t1\t90\t.\t+\t0\tID=G1-mRNA-2:CDS:1;Parent=G1-mRNA-2;protein_id=P1b",
		"s1\tEviAnn\tCDS\t200\t300\t.\t+\t0\tID=G2-mRNA-1:CDS:1;Parent=G2-mRNA-1;protein_id=P2",
	)
	got, err := parseAll(t, content)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	assertSynonyms(t, got, []string{
		"Lsta:G1 " + string(entity.SYNONYM_TYPE_CURRENT_ID) + " G1",
		"Lsta:G1 " + string(entity.SYNONYM_TYPE_TRANSCRIPT) + " T1",
		"Lsta:G1 " + string(entity.SYNONYM_TYPE_TRANSCRIPT) + " T1b",
		"Lsta:G1 " + string(entity.SYNONYM_TYPE_PROTEIN) + " P1",
		"Lsta:G1 " + string(entity.SYNONYM_TYPE_PROTEIN) + " P1b",
		"Lsta:G2 " + string(entity.SYNONYM_TYPE_CURRENT_ID) + " G2",
		"Lsta:G2 " + string(entity.SYNONYM_TYPE_TRANSCRIPT) + " T2",
		"Lsta:G2 " + string(entity.SYNONYM_TYPE_PROTEIN) + " P2",
	})
}

func TestGFF3SynonymParser_ChildBeforeGene(t *testing.T) {
	content := gff(
		"s1\tsrc\tmRNA\t1\t100\t.\t+\t.\tID=M1;Parent=G1;transcript_id=T1",
		"s1\tsrc\tCDS\t1\t100\t.\t+\t0\tParent=M1;protein_id=P1",
		"s1\tsrc\tgene\t1\t100\t.\t+\t.\tID=G1",
	)
	got, err := parseAll(t, content)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	assertSynonyms(t, got, []string{
		"Lsta:G1 " + string(entity.SYNONYM_TYPE_CURRENT_ID) + " G1",
		"Lsta:G1 " + string(entity.SYNONYM_TYPE_TRANSCRIPT) + " T1",
		"Lsta:G1 " + string(entity.SYNONYM_TYPE_PROTEIN) + " P1",
	})
}

func TestGFF3SynonymParser_CDSUnderGeneAndDuplicateIDs(t *testing.T) {
	content := gff(
		"s1\tsrc\tgene\t1\t100\t.\t+\t.\tID=G1",
		"s1\tsrc\tCDS\t1\t50\t.\t+\t0\tParent=G1;protein_id=P1",
		"s1\tsrc\tCDS\t60\t100\t.\t+\t0\tParent=G1;protein_id=P1",
	)
	got, err := parseAll(t, content)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	assertSynonyms(t, got, []string{
		"Lsta:G1 " + string(entity.SYNONYM_TYPE_CURRENT_ID) + " G1",
		"Lsta:G1 " + string(entity.SYNONYM_TYPE_PROTEIN) + " P1",
	})
}

func TestGFF3SynonymParser_Errors(t *testing.T) {
	tests := []struct {
		name    string
		content string
		want    error
		line    string
	}{
		{
			name: "mRNA without a gene",
			content: gff(
				"s1\tsrc\tgene\t1\t100\t.\t+\t.\tID=G1",
				"s1\tsrc\tmRNA\t1\t100\t.\t+\t.\tID=M1;Parent=MISSING",
			),
			want: ErrMRNAMustHaveGeneParent,
			line: "line 3:",
		},
		{
			name: "mRNA under a non-gene",
			content: gff(
				"s1\tsrc\tpseudogene\t1\t100\t.\t+\t.\tID=PG1",
				"s1\tsrc\tmRNA\t1\t100\t.\t+\t.\tID=M1;Parent=PG1",
			),
			want: ErrMRNAMustHaveGeneParent,
			line: "line 3:",
		},
		{
			name: "CDS without a parent",
			content: gff(
				"s1\tsrc\tgene\t1\t100\t.\t+\t.\tID=G1",
				"s1\tsrc\tCDS\t1\t100\t.\t+\t0\tID=C1",
			),
			want: ErrCDSMustHaveMRNAOrGeneParent,
			line: "line 3:",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := parseAll(t, tt.content)
			if !errors.Is(err, tt.want) {
				t.Fatalf("got error %v, want %v", err, tt.want)
			}
			if !strings.HasPrefix(err.Error(), tt.line) {
				t.Fatalf("error %q does not start with %q", err, tt.line)
			}
		})
	}
}
