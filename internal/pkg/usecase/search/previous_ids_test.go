package search

import (
	"slices"
	"testing"

	"github.com/EMOBase/emobase-genomics/internal/pkg/entity"
)

func TestPreviousIDs(t *testing.T) {
	syn := func(typ, v string) entity.Synonym { return entity.Synonym{Type: typ, Synonym: v} }

	cases := []struct {
		name string
		in   []entity.Synonym
		want []string
	}{
		{"none", []entity.Synonym{syn(entity.SYNONYM_TYPE_CURRENT_ID, "658616"), syn(entity.SYNONYM_TYPE_NAME, "kinase")}, nil},
		{"one", []entity.Synonym{syn(entity.SYNONYM_TYPE_CURRENT_ID, "658616"), syn(entity.SYNONYM_TYPE_OLD_ID, "TC000021")}, []string{"TC000021"}},
		{"sorted and deduplicated", []entity.Synonym{syn(entity.SYNONYM_TYPE_OLD_ID, "TC000949"), syn(entity.SYNONYM_TYPE_OLD_ID, "TC000635"), syn(entity.SYNONYM_TYPE_OLD_ID, "TC000949")}, []string{"TC000635", "TC000949"}},
		{"ignores empty values", []entity.Synonym{syn(entity.SYNONYM_TYPE_OLD_ID, "")}, nil},
	}
	for _, c := range cases {
		if got := previousIDs(c.in); !slices.Equal(got, c.want) {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
}
