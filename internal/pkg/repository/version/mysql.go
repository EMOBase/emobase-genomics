package version

import (
	"context"
	"database/sql"

	"github.com/EMOBase/emobase-genomics/internal/pkg/entity"
)

type MySQLRepository struct {
	db *sql.DB
}

func New(db *sql.DB) *MySQLRepository {
	return &MySQLRepository{db: db}
}

func (r *MySQLRepository) Create(ctx context.Context, v *entity.Version) error {
	result, err := r.db.ExecContext(ctx,
		`INSERT INTO versions (name, created_by, updated_by)
		 VALUES (?, ?, ?)`,
		v.Name, v.CreatedBy, v.UpdatedBy,
	)
	if err != nil {
		return err
	}
	id, err := result.LastInsertId()
	if err != nil {
		return err
	}
	v.ID = uint64(id)

	return r.db.QueryRowContext(ctx,
		`SELECT created_at, updated_at FROM versions WHERE id = ?`, v.ID,
	).Scan(&v.CreatedAt, &v.UpdatedAt)
}

func (r *MySQLRepository) FindByName(ctx context.Context, name string) (*entity.Version, error) {
	v := &entity.Version{}
	err := r.db.QueryRowContext(ctx,
		`SELECT id, name, created_at, created_by, updated_at, updated_by, archived_at, archived_by
		 FROM versions WHERE name = ?`,
		name,
	).Scan(&v.ID, &v.Name, &v.CreatedAt, &v.CreatedBy, &v.UpdatedAt, &v.UpdatedBy, &v.ArchivedAt, &v.ArchivedBy)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return v, nil
}

func (r *MySQLRepository) FindByID(ctx context.Context, id uint64) (*entity.Version, error) {
	v := &entity.Version{}
	err := r.db.QueryRowContext(ctx,
		`SELECT id, name, created_at, created_by, updated_at, updated_by, archived_at, archived_by
		 FROM versions WHERE id = ?`,
		id,
	).Scan(
		&v.ID, &v.Name,
		&v.CreatedAt, &v.CreatedBy, &v.UpdatedAt, &v.UpdatedBy,
		&v.ArchivedAt, &v.ArchivedBy,
	)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return v, nil
}

// speciesFilterSQL keeps the versions holding an assembly of the species code
// given as its one argument, or every version when that argument is empty.
const speciesFilterSQL = `(? = '' OR EXISTS (
	SELECT 1 FROM assembly_versions a WHERE a.version_id = versions.id AND a.species_code = ?))`

// List returns a page of versions, newest first; a non-empty speciesCode keeps
// only the versions holding an assembly of that species.
func (r *MySQLRepository) List(ctx context.Context, speciesCode string, offset, limit int) ([]entity.Version, error) {
	rows, err := r.db.QueryContext(ctx,
		`SELECT id, name, created_at, created_by, updated_at, updated_by, archived_at, archived_by
		 FROM versions WHERE `+speciesFilterSQL+` ORDER BY created_at DESC LIMIT ? OFFSET ?`,
		speciesCode, speciesCode, limit, offset,
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var versions []entity.Version
	for rows.Next() {
		var v entity.Version
		if err := rows.Scan(
			&v.ID, &v.Name,
			&v.CreatedAt, &v.CreatedBy, &v.UpdatedAt, &v.UpdatedBy,
			&v.ArchivedAt, &v.ArchivedBy,
		); err != nil {
			return nil, err
		}
		versions = append(versions, v)
	}
	return versions, rows.Err()
}

func (r *MySQLRepository) ListPublic(ctx context.Context) ([]entity.Version, error) {
	rows, err := r.db.QueryContext(ctx,
		`SELECT id, name, created_at FROM versions ORDER BY created_at DESC LIMIT 100`,
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var versions []entity.Version
	for rows.Next() {
		var v entity.Version
		if err := rows.Scan(&v.ID, &v.Name, &v.CreatedAt); err != nil {
			return nil, err
		}
		versions = append(versions, v)
	}
	return versions, rows.Err()
}

// ListNames returns the name of every version.
func (r *MySQLRepository) ListNames(ctx context.Context) ([]string, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT name FROM versions`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var names []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			return nil, err
		}
		names = append(names, n)
	}
	return names, rows.Err()
}

// Count counts the versions List would return across all pages.
func (r *MySQLRepository) Count(ctx context.Context, speciesCode string) (int, error) {
	var total int
	err := r.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM versions WHERE `+speciesFilterSQL,
		speciesCode, speciesCode,
	).Scan(&total)
	return total, err
}

// Archive marks a version archived by the given user. An archived version is
// left as is, keeping when and by whom it was first archived.
func (r *MySQLRepository) Archive(ctx context.Context, id uint64, by string) error {
	_, err := r.db.ExecContext(ctx,
		`UPDATE versions SET archived_at = CURRENT_TIMESTAMP, archived_by = ?, updated_by = ?
		 WHERE id = ? AND archived_at IS NULL`,
		by, by, id,
	)
	return err
}

// Unarchive clears a version's archived mark.
func (r *MySQLRepository) Unarchive(ctx context.Context, id uint64, by string) error {
	_, err := r.db.ExecContext(ctx,
		`UPDATE versions SET archived_at = NULL, archived_by = NULL, updated_by = ?
		 WHERE id = ? AND archived_at IS NOT NULL`,
		by, id,
	)
	return err
}

func (r *MySQLRepository) Delete(ctx context.Context, id uint64) error {
	_, err := r.db.ExecContext(ctx, `DELETE FROM versions WHERE id = ?`, id)
	return err
}
