package upload

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/EMOBase/emobase-genomics/internal/pkg/entity"
	synonymparser "github.com/EMOBase/emobase-genomics/internal/pkg/usecase/synonym/parser"
)

// The manifest template is served only for accepted bundle types. Any other
// type but species.synonym has no template, so asking for one must be refused.
func TestTemplateColumns_OnlyAcceptedBundleTypes(t *testing.T) {
	uc := &UseCase{}

	for _, ft := range []string{entity.FileTypeOrthologyBundle, entity.FileTypeJBrowseTrackBundle} {
		cols, err := uc.TemplateColumns(ft)
		if err != nil {
			t.Fatalf("%s: %v", ft, err)
		}
		if len(cols) == 0 || cols[0] != "fileName" {
			t.Errorf("%s columns = %v", ft, cols)
		}
	}

	if _, err := uc.TemplateColumns(entity.FileTypeGenomicGFF); !errors.Is(err, ErrNoTemplate) {
		t.Errorf("genomic.gff: got %v, want ErrNoTemplate", err)
	}
}

// Version-scoped types take no "assembly" metadata: orthology belongs to the
// whole version, not to one species. Everything else must name its assembly.
func TestIsVersionScoped(t *testing.T) {
	for _, ft := range []string{entity.FileTypeOrthologyTSV, entity.FileTypeOrthologyBundle} {
		if !isVersionScoped(ft) {
			t.Errorf("%s should be version-scoped", ft)
		}
	}
	for _, ft := range []string{entity.FileTypeGenomicFNA, entity.FileTypeGenomicGFF, entity.FileTypeJBrowseTrack} {
		if isVersionScoped(ft) {
			t.Errorf("%s should require an assembly", ft)
		}
	}
}

// The served template must list textIndex, or no one making a bundle would
// know the column exists: it is optional only so older manifests still load.
func TestTemplateColumns_TrackBundleListsOptionalTextIndex(t *testing.T) {
	cols, err := (&UseCase{}).TemplateColumns(entity.FileTypeJBrowseTrackBundle)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"fileName", "trackName", "category", "description", "selectInDefaultSession", "textIndex"}
	if !slices.Equal(cols, want) {
		t.Errorf("columns = %v, want %v", cols, want)
	}
}

// A user fills in the species.synonym template and uploads it, so its header
// must be one the parser of those files accepts, read in the same order.
func TestTemplateColumns_SynonymTemplateIsAcceptedByItsParser(t *testing.T) {
	cols, err := (&UseCase{}).TemplateColumns(entity.FileTypeSpeciesSynonym)
	if err != nil {
		t.Fatal(err)
	}

	file := strings.Join(cols, ",") + "\nTC016177,Lab name,vermilion-2\n"
	synonyms, errs := synonymparser.NewCustomCSVParser("Tcas").Parse(context.Background(), strings.NewReader(file))
	var got []entity.Synonym
	for s := range synonyms {
		got = append(got, s)
	}
	if err := <-errs; err != nil {
		t.Fatalf("the filled-in template is refused: %v", err)
	}
	want := entity.Synonym{Gene: "Tcas:TC016177", Type: entity.SYNONYM_TYPE_CUSTOM_PREFIX + "Lab name", Synonym: "vermilion-2"}
	if len(got) != 1 || got[0] != want {
		t.Errorf("synonyms = %+v, want only %+v", got, want)
	}
}
