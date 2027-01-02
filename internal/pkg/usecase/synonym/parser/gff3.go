package parser

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/EMOBase/emobase-genomics/internal/pkg/entity"
	"github.com/EMOBase/emobase-genomics/internal/pkg/panics"
	"github.com/EMOBase/emobase-genomics/internal/pkg/parser/gff3"
)

var (
	ErrMRNAMustHaveGeneParent      = errors.New("mRNA must have a gene parent")
	ErrCDSMustHaveMRNAOrGeneParent = errors.New("CDS must have an mRNA or gene parent")
)

// GFF3SynonymParser implements ISynonymParser for GFF3 genomic annotation files.
type GFF3SynonymParser struct {
	mainSpecies     string
	geneIDKey       string
	trimPrefixChars int
	trimSuffixChars int
	oldGeneIDKeys   []string
}

func NewGFF3SynonymParser(mainSpecies, geneIDKey string, trimPrefixChars, trimSuffixChars int, oldGeneIDKeys []string) *GFF3SynonymParser {
	return &GFF3SynonymParser{
		mainSpecies:     mainSpecies,
		geneIDKey:       geneIDKey,
		trimPrefixChars: trimPrefixChars,
		trimSuffixChars: trimSuffixChars,
		oldGeneIDKeys:   oldGeneIDKeys,
	}
}

func (p *GFF3SynonymParser) Parse(ctx context.Context, r io.Reader) (<-chan entity.Synonym, <-chan error) {
	return parseSynonyms(ctx, r, p.mainSpecies, p.geneIDKey, p.trimPrefixChars, p.trimSuffixChars, p.oldGeneIDKeys)
}

type gff3Child struct {
	line         int
	id           string
	parentID     string
	transcriptID string
	proteinIDs   []string
}

func newGFF3Child(record gff3.GFF3Record) gff3Child {
	c := gff3Child{line: record.Line, id: record.GetID(), parentID: record.GetParentID()}
	if v, ok := record.GetAttributeFirstValue("transcript_id"); ok && v != "" {
		c.transcriptID = v
	}
	if v, ok := record.GetAttributeFirstValue("protein_id"); ok && v != "" {
		c.proteinIDs = parseProteinId(v)
	}
	return c
}

type gff3Gene struct {
	record        gff3.GFF3Record
	transcriptIDs []string
	proteinIDs    []string
}

func parseSynonyms(ctx context.Context, f io.Reader, mainSpecies, geneIDKey string, trimPrefixChars, trimSuffixChars int, oldGeneIDKeys []string) (<-chan entity.Synonym, <-chan error) {
	synonymCh := make(chan entity.Synonym)
	errCh := make(chan error, 1)

	go func() {
		defer close(synonymCh)
		defer close(errCh)
		defer panics.Catch(func(err error) { errCh <- err })

		genes, err := collectGenes(ctx, f)
		if err != nil {
			errCh <- err
			return
		}

		for _, g := range genes {
			synonyms, err := makeSynonyms(g, mainSpecies, geneIDKey, trimPrefixChars, trimSuffixChars, oldGeneIDKeys)
			if err != nil {
				errCh <- fmt.Errorf("line %d: %w", g.record.Line, err)
				return
			}
			for _, s := range synonyms {
				select {
				case <-ctx.Done():
					errCh <- ctx.Err()
					return
				case synonymCh <- s:
				}
			}
		}
	}()

	return synonymCh, errCh
}

func collectGenes(ctx context.Context, f io.Reader) ([]*gff3Gene, error) {
	recordCh, recordErrCh := gff3.ReadGFF3Records(ctx, f)

	var genes []*gff3Gene
	geneByID := make(map[string]*gff3Gene)
	var mRNAs, cdss []gff3Child

	for record := range recordCh {
		switch record.Type {
		case "gene":
			id := record.GetID()
			if _, ok := geneByID[id]; ok && id != "" {
				continue
			}
			g := &gff3Gene{record: record}
			genes = append(genes, g)
			if id != "" {
				geneByID[id] = g
			}
		case "mRNA":
			mRNAs = append(mRNAs, newGFF3Child(record))
		case "CDS":
			cdss = append(cdss, newGFF3Child(record))
		}
	}
	if err := <-recordErrCh; err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	geneByMRNAID := make(map[string]*gff3Gene, len(mRNAs))
	for _, m := range mRNAs {
		g, ok := geneByID[m.parentID]
		if !ok || m.parentID == "" {
			return nil, fmt.Errorf("line %d: %w", m.line, ErrMRNAMustHaveGeneParent)
		}
		if m.id != "" {
			geneByMRNAID[m.id] = g
		}
		if m.transcriptID != "" {
			g.transcriptIDs = append(g.transcriptIDs, m.transcriptID)
		}
		g.proteinIDs = append(g.proteinIDs, m.proteinIDs...)
	}

	for _, c := range cdss {
		g, ok := geneByMRNAID[c.parentID]
		if !ok {
			g, ok = geneByID[c.parentID]
		}
		if !ok || c.parentID == "" {
			return nil, fmt.Errorf("line %d: %w", c.line, ErrCDSMustHaveMRNAOrGeneParent)
		}
		g.proteinIDs = append(g.proteinIDs, c.proteinIDs...)
	}

	return genes, nil
}

func makeSynonyms(g *gff3Gene, mainSpecies, geneIDKey string, trimPrefixChars, trimSuffixChars int, oldGeneIDKeys []string) ([]entity.Synonym, error) {
	geneXrefIdGroup, err := gff3.GeneralGeneIDFinder(g.record, geneIDKey, trimPrefixChars, trimSuffixChars, oldGeneIDKeys)
	if err != nil {
		return nil, err
	}

	gene := mainSpecies + ":" + geneXrefIdGroup.Current

	synonyms := []entity.Synonym{{
		Gene:    gene,
		Type:    entity.SYNONYM_TYPE_CURRENT_ID,
		Synonym: geneXrefIdGroup.Current,
	}}
	for _, previous := range geneXrefIdGroup.Previous {
		synonyms = append(synonyms, entity.Synonym{
			Gene:    gene,
			Type:    entity.SYNONYM_TYPE_OLD_ID,
			Synonym: previous,
		})
	}

	if name, ok := g.record.GetAttributeFirstValue("description"); ok {
		synonyms = append(synonyms, entity.Synonym{
			Gene:    gene,
			Type:    entity.SYNONYM_TYPE_NAME,
			Synonym: name,
		})
	}

	for _, id := range uniqueInOrder(g.transcriptIDs) {
		synonyms = append(synonyms, entity.Synonym{
			Gene:    gene,
			Type:    entity.SYNONYM_TYPE_TRANSCRIPT,
			Synonym: id,
		})
	}
	for _, id := range uniqueInOrder(g.proteinIDs) {
		synonyms = append(synonyms, entity.Synonym{
			Gene:    gene,
			Type:    entity.SYNONYM_TYPE_PROTEIN,
			Synonym: id,
		})
	}

	return synonyms, nil
}

func uniqueInOrder(values []string) []string {
	seen := make(map[string]struct{}, len(values))
	res := make([]string, 0, len(values))
	for _, v := range values {
		if _, ok := seen[v]; ok {
			continue
		}
		seen[v] = struct{}{}
		res = append(res, v)
	}
	return res
}

func parseProteinId(input string) []string {
	vals := strings.Split(input, "|")

	var proteinIds []string
	var remains []string

	// Use index-based iteration to simulate queue (poll behavior)
	for i := 0; i < len(vals); {
		val := vals[i]
		i++

		switch val {
		case "gnl":
			if i+1 < len(vals) {
				proteinIds = append(proteinIds,
					val+"|"+vals[i]+"|"+vals[i+1])
				i += 2
			}
		case "gb":
			if i < len(vals) {
				proteinIds = append(proteinIds,
					val+"|"+vals[i])
				i++
			}
		default:
			remains = append(remains, val)
		}
	}

	if len(remains) > 0 {
		proteinIds = append(proteinIds, strings.Join(remains, "|"))
	}

	return proteinIds
}
