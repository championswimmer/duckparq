package dashboards

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/championswimmer/duckparq/internal/tags"
)

type Store struct {
	db       *sql.DB
	registry *tags.Registry
}

func NewStore(db *sql.DB, registry *tags.Registry) (*Store, error) {
	tx, err := db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	_, err = tx.Exec(`
		CREATE TABLE IF NOT EXISTS dashboards (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			name TEXT NOT NULL, tags TEXT NOT NULL, default_range TEXT NOT NULL,
			position INTEGER NOT NULL, created_at TEXT NOT NULL, updated_at TEXT NOT NULL
		);
		CREATE TABLE IF NOT EXISTS widgets (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			dashboard_id INTEGER NOT NULL REFERENCES dashboards(id) ON DELETE CASCADE,
			title TEXT NOT NULL, kind TEXT NOT NULL, width TEXT NOT NULL,
			position INTEGER NOT NULL, query TEXT NOT NULL, created_at TEXT NOT NULL, updated_at TEXT NOT NULL
		);
		CREATE INDEX IF NOT EXISTS widgets_by_dashboard ON widgets(dashboard_id, position);
	`)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return &Store{db: db, registry: registry}, nil
}

const dashboardColumns = "id, name, tags, default_range, position, created_at, updated_at"
const widgetColumns = "id, dashboard_id, title, kind, width, position, query, created_at, updated_at"

type scanner interface{ Scan(...any) error }

func scanDashboard(row scanner) (Dashboard, error) {
	var d Dashboard
	var raw []byte
	if err := row.Scan(&d.ID, &d.Name, &raw, &d.DefaultRange, &d.Position, &d.CreatedAt, &d.UpdatedAt); err != nil {
		return d, err
	}
	err := json.Unmarshal(raw, &d.Tags)
	return d, err
}

func scanWidget(row scanner) (Widget, error) {
	var w Widget
	var raw []byte
	if err := row.Scan(&w.ID, &w.DashboardID, &w.Title, &w.Kind, &w.Width, &w.Position, &raw, &w.CreatedAt, &w.UpdatedAt); err != nil {
		return w, err
	}
	err := json.Unmarshal(raw, &w.Query)
	return w, err
}

func (s *Store) List(ctx context.Context) ([]Dashboard, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT "+dashboardColumns+" FROM dashboards ORDER BY position, id")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []Dashboard{}
	for rows.Next() {
		d, err := scanDashboard(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, d)
	}
	return items, rows.Err()
}

func (s *Store) Get(ctx context.Context, id int64) (Detail, error) {
	var detail Detail
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return detail, err
	}
	defer tx.Rollback()
	d, err := scanDashboard(tx.QueryRowContext(ctx, "SELECT "+dashboardColumns+" FROM dashboards WHERE id=?", id))
	if err != nil {
		return detail, err
	}
	detail.Dashboard = d
	detail.Widgets, err = widgetsForDashboard(ctx, tx, d)
	return detail, err
}

func widgetsForDashboard(ctx context.Context, tx *sql.Tx, d Dashboard) ([]Widget, error) {
	rows, err := tx.QueryContext(ctx, "SELECT "+widgetColumns+" FROM widgets WHERE dashboard_id=? ORDER BY position,id", d.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	widgets := []Widget{}
	for rows.Next() {
		w, err := scanWidget(rows)
		if err != nil {
			return nil, err
		}
		w.mergeTags(d.Tags)
		widgets = append(widgets, w)
	}
	return widgets, rows.Err()
}

func (s *Store) SaveDashboard(ctx context.Context, id int64, in DashboardInput) (Dashboard, error) {
	if err := in.normalize(); err != nil {
		return Dashboard{}, err
	}
	raw, err := json.Marshal(in.Tags)
	if err != nil {
		return Dashboard{}, err
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	if id != 0 {
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			return Dashboard{}, err
		}
		defer tx.Rollback()
		d, err := scanDashboard(tx.QueryRowContext(ctx, `UPDATE dashboards SET name=?,tags=?,default_range=?,updated_at=? WHERE id=? RETURNING `+dashboardColumns,
			in.Name, string(raw), in.DefaultRange, now, id))
		if err != nil {
			return d, err
		}
		widgets, err := widgetsForDashboard(ctx, tx, d)
		if err != nil {
			return d, err
		}
		for _, w := range widgets {
			if err := w.checkQuerySize(); err != nil {
				return d, err
			}
		}
		return d, tx.Commit()
	}
	// Count, choose the append position and insert under one SQLite write lock.
	d, err := scanDashboard(s.db.QueryRowContext(ctx, `INSERT INTO dashboards(name,tags,default_range,position,created_at,updated_at)
		SELECT ?,?,?,coalesce(max(position)+1,0),?,? FROM dashboards HAVING count(*) < 50 RETURNING `+dashboardColumns,
		in.Name, string(raw), in.DefaultRange, now, now))
	if errors.Is(err, sql.ErrNoRows) {
		return d, fmt.Errorf("%w: at most 50 dashboards are allowed", ErrInvalid)
	}
	return d, err
}

func (s *Store) DeleteDashboard(ctx context.Context, id int64) error {
	var deleted int64
	return s.db.QueryRowContext(ctx, "DELETE FROM dashboards WHERE id = ? RETURNING id", id).Scan(&deleted)
}
