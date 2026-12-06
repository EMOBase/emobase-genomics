package entity

import "time"

type Version struct {
	ID        uint64    `db:"id"         json:"id"`
	Name      string    `db:"name"       json:"name"`
	CreatedAt time.Time `db:"created_at" json:"createdAt"`
	CreatedBy string    `db:"created_by" json:"createdBy"`
	UpdatedAt time.Time `db:"updated_at" json:"updatedAt"`
	UpdatedBy string    `db:"updated_by" json:"updatedBy"`
	// ArchivedAt is set while the version is archived: it then takes no
	// change (uploads, file or assembly edits, release, delete) until it is
	// unarchived. Both fields are nil otherwise.
	ArchivedAt *time.Time `db:"archived_at" json:"archivedAt"`
	ArchivedBy *string    `db:"archived_by" json:"archivedBy"`
}

func (v *Version) IsArchived() bool {
	return v.ArchivedAt != nil
}
