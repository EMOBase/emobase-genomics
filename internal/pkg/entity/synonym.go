package entity

import (
	"slices"
	"strings"
)

type Synonym struct {
	Gene    string `json:"gene"`
	Type    string `json:"type"`
	Synonym string `json:"synonym"`
	FileID  string `json:"file_id"`
	// Index is the concrete ES index a search read this document from, which
	// names its assembly. Set on reads only, never stored.
	Index string `json:"-"`
}

const (
	SYNONYM_TYPE_CURRENT_ID string = "CURRENT_ID"
	SYNONYM_TYPE_NAME       string = "NAME"
	SYNONYM_TYPE_SYMBOL     string = "SYMBOL"
	SYNONYM_TYPE_DSRNA      string = "DSRNA"
	SYNONYM_TYPE_OLD_ID     string = "OLD_ID"
	SYNONYM_TYPE_TRANSCRIPT string = "TRANSCRIPT"
	SYNONYM_TYPE_PROTEIN    string = "PROTEIN"
	SYNONYM_TYPE_OTHER      string = "OTHER"

	// SYNONYM_TYPE_CUSTOM_PREFIX starts the type of every user-defined synonym,
	// followed by the user's own type ("CUSTOM:Lab name"). No type above may
	// start with it, so a user's type never passes for one of them.
	SYNONYM_TYPE_CUSTOM_PREFIX string = "CUSTOM:"
)

func (s *Synonym) GetID() string {
	if slices.Contains([]string{SYNONYM_TYPE_CURRENT_ID, SYNONYM_TYPE_NAME, SYNONYM_TYPE_SYMBOL}, s.Type) {
		return s.Gene + ":" + strings.ToLower(s.Type)
	}

	return s.Gene + ":" + strings.ToLower(s.Type) + ":" + s.Synonym
}
