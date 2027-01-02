package parser

import (
	"bufio"
	"bytes"
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/EMOBase/emobase-genomics/internal/pkg/entity"
	"github.com/EMOBase/emobase-genomics/internal/pkg/panics"
)

const (
	// maxCustomTypeLength is the longest user-defined type, in characters.
	maxCustomTypeLength = 64
	// maxDocumentIDBytes is Elasticsearch's limit on a document ID. One longer
	// ID makes it refuse the whole bulk request.
	maxDocumentIDBytes = 512
)

// CustomCSVColumns are the header of a user-defined synonym file, in template
// order.
var CustomCSVColumns = []string{"gene_id", "type", "synonym"}

var utf8BOM = []byte{0xEF, 0xBB, 0xBF}

// CustomCSVParser parses user-defined synonym files: a CSV whose header holds
// exactly the columns gene_id, type and synonym, in any order. The type is the
// user's own, stored behind entity.SYNONYM_TYPE_CUSTOM_PREFIX so that it never
// passes for one of the internal types.
type CustomCSVParser struct {
	species string
}

func NewCustomCSVParser(species string) *CustomCSVParser {
	return &CustomCSVParser{species: species}
}

func (p *CustomCSVParser) Parse(ctx context.Context, r io.Reader) (<-chan entity.Synonym, <-chan error) {
	synonymCh := make(chan entity.Synonym)
	errCh := make(chan error, 1)

	go func() {
		defer close(synonymCh)
		defer close(errCh)
		defer panics.Catch(func(err error) { errCh <- err })

		if err := p.parse(ctx, r, synonymCh); err != nil {
			errCh <- err
		}
	}()

	return synonymCh, errCh
}

func (p *CustomCSVParser) parse(ctx context.Context, r io.Reader, synonymCh chan<- entity.Synonym) error {
	// Spreadsheet apps (e.g. Excel "CSV UTF-8") prepend a BOM to the first header cell.
	br := bufio.NewReader(r)
	if start, _ := br.Peek(len(utf8BOM)); bytes.Equal(start, utf8BOM) {
		_, _ = br.Discard(len(utf8BOM))
	}

	// The reader's own errors (quoting, number of fields) name their line.
	cr := csv.NewReader(br)
	header, err := cr.Read()
	if err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	for i := range header {
		header[i] = strings.TrimSpace(header[i])
	}
	geneCol, typeCol, synonymCol := slices.Index(header, "gene_id"), slices.Index(header, "type"), slices.Index(header, "synonym")
	if len(header) != len(CustomCSVColumns) || geneCol < 0 || typeCol < 0 || synonymCol < 0 {
		return fmt.Errorf("the first line must be the comma-separated columns %q, got %q",
			strings.Join(CustomCSVColumns, ","), strings.Join(header, ","))
	}

	empty := true
	for {
		rec, err := cr.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		for i := range rec {
			rec[i] = strings.TrimSpace(rec[i])
		}
		if strings.Join(rec, "") == "" { // spreadsheet exports often end with empty rows
			continue
		}

		s, err := p.synonym(rec[geneCol], rec[typeCol], rec[synonymCol])
		if err != nil {
			line, _ := cr.FieldPos(0)
			return fmt.Errorf("line %d: %w", line, err)
		}
		empty = false
		select {
		case <-ctx.Done():
			return ctx.Err()
		case synonymCh <- s:
		}
	}
	if empty {
		return errors.New("the file has no synonyms, only a header")
	}
	return nil
}

// synonym validates one row and builds its synonym.
func (p *CustomCSVParser) synonym(geneID, userType, value string) (entity.Synonym, error) {
	for i, v := range []string{geneID, userType, value} {
		switch {
		case v == "":
			return entity.Synonym{}, fmt.Errorf("%s is required", CustomCSVColumns[i])
		case !utf8.ValidString(v):
			return entity.Synonym{}, fmt.Errorf("%s is not valid UTF-8, save the file as UTF-8", CustomCSVColumns[i])
		case strings.ContainsFunc(v, unicode.IsControl):
			return entity.Synonym{}, fmt.Errorf("%s contains a line break or another control character", CustomCSVColumns[i])
		}
	}
	// ":" separates the parts of a document ID (see entity.Synonym.GetID).
	if strings.Contains(userType, ":") {
		return entity.Synonym{}, fmt.Errorf("type %q must not contain \":\"", userType)
	}
	if n := utf8.RuneCountInString(userType); n > maxCustomTypeLength {
		return entity.Synonym{}, fmt.Errorf("type must be at most %d characters, got %d", maxCustomTypeLength, n)
	}

	s := entity.Synonym{
		Gene:    p.species + ":" + geneID,
		Type:    entity.SYNONYM_TYPE_CUSTOM_PREFIX + userType,
		Synonym: value,
	}
	if n := len(s.GetID()); n > maxDocumentIDBytes {
		return entity.Synonym{}, fmt.Errorf("gene_id, type and synonym are too long together (%d bytes, at most %d)", n, maxDocumentIDBytes)
	}
	return s, nil
}
