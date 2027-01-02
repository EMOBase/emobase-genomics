package orthology

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/EMOBase/emobase-genomics/internal/pkg/entity"
)

type fakeRepo struct {
	IOrthologyRepository
	saved []entity.Orthology
}

func (r *fakeRepo) SaveMany(_ context.Context, _ string, o []entity.Orthology) error {
	r.saved = append(r.saved, o...)
	return nil
}

func load(content string) ([]entity.Orthology, error) {
	repo := &fakeRepo{}
	err := New(repo, 10).Load(context.Background(), strings.NewReader(content), "idx", "f1", 1, "OrthoFinder")
	return repo.saved, err
}

// The header names the species of each row's columns. One naming fewer than
// two can't describe the rows: it must fail the file with an error that points
// at the header, not panic on the first row.
func TestLoad_RefusesHeaderWithoutTwoSpecies(t *testing.T) {
	for _, header := range []string{"Orthogroup\tTcas", "Orthogroup", "Orthogroup,Tcas,Dmel"} {
		saved, err := load(header + "\nOG1\tT1\tD1\n")
		if !errors.Is(err, ErrInvalidOrthologyFormat) || !strings.Contains(err.Error(), "line 1 (header)") {
			t.Errorf("header %q: error %v, want an invalid format error on the header", header, err)
		}
		if len(saved) != 0 {
			t.Errorf("header %q: saved %+v, want nothing", header, saved)
		}
	}
}

func TestLoad_NamesEachGeneWithItsColumnsSpecies(t *testing.T) {
	saved, err := load("Orthogroup\tTcas\tDmel\nOG1\tT1, T2\tD1\n")
	if err != nil {
		t.Fatal(err)
	}
	if len(saved) != 1 || !slices.Equal(saved[0].Orthologs, []string{"Tcas:T1", "Tcas:T2", "Dmel:D1"}) {
		t.Errorf("saved %+v, want one group with T1, T2 of Tcas and D1 of Dmel", saved)
	}
}
