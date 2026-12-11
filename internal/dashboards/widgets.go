package dashboards

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

func (s *Store) normalizeWidget(ctx context.Context, in *WidgetInput) error {
	in.Title = strings.TrimSpace(in.Title)
	if in.Title == "" {
		return fmt.Errorf("%w: title is required", ErrInvalid)
	}
	shape := map[string]string{"line": "timeseries", "stat": "single", "table": "top"}[in.Kind]
	if shape == "" {
		return fmt.Errorf("%w: kind must be line, stat or table", ErrInvalid)
	}
	switch in.Width {
	case "third", "half", "full":
	default:
		return fmt.Errorf("%w: width must be third, half or full", ErrInvalid)
	}
	if in.Query.Shape != "" && in.Query.Shape != shape {
		return fmt.Errorf("%w: %s widgets require query shape %s", ErrInvalid, in.Kind, shape)
	}
	in.Query.Shape = shape
	plan, err := in.Query.Plan(time.Now())
	if err != nil {
		return fmt.Errorf("%w: query: %v", ErrInvalid, err)
	}
	if strings.HasPrefix(plan.GroupBy, "tag:") {
		reg, err := s.registry.Snapshot(ctx)
		if err != nil {
			return err
		}
		if err := plan.Resolve(reg); err != nil {
			return fmt.Errorf("%w: query: %v", ErrInvalid, err)
		}
	}
	in.Query = plan.Spec
	return nil
}

// SaveWidget appends a widget to dashboardID or edits an existing widget in place.
func (s *Store) SaveWidget(ctx context.Context, dashboardID, widgetID int64, in WidgetInput) (Widget, error) {
	var w Widget
	if err := s.normalizeWidget(ctx, &in); err != nil {
		return w, err
	}
	raw, err := json.Marshal(in.Query)
	if err != nil {
		return w, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return w, err
	}
	defer tx.Rollback()
	now := time.Now().UTC().Format(time.RFC3339Nano)
	if widgetID == 0 {
		w, err = scanWidget(tx.QueryRowContext(ctx, `INSERT INTO widgets(dashboard_id,title,kind,width,query,position,created_at,updated_at)
			SELECT ?,?,?,?,?,coalesce(max(position)+1,0),?,? FROM widgets WHERE dashboard_id=?
			HAVING count(*) < 20 AND EXISTS(SELECT 1 FROM dashboards WHERE id=?) RETURNING `+widgetColumns,
			dashboardID, in.Title, in.Kind, in.Width, string(raw), now, now, dashboardID, dashboardID))
		if errors.Is(err, sql.ErrNoRows) {
			var id int64
			if err := tx.QueryRowContext(ctx, "SELECT id FROM dashboards WHERE id=?", dashboardID).Scan(&id); err != nil {
				return w, err
			}
			return w, fmt.Errorf("%w: at most 20 widgets per dashboard are allowed", ErrInvalid)
		}
	} else {
		w, err = scanWidget(tx.QueryRowContext(ctx, `UPDATE widgets SET title=?,kind=?,width=?,query=?,updated_at=? WHERE id=? RETURNING `+widgetColumns,
			in.Title, in.Kind, in.Width, string(raw), now, widgetID))
	}
	if err != nil {
		return w, err
	}
	var parentJSON []byte
	if err := tx.QueryRowContext(ctx, "UPDATE dashboards SET updated_at=? WHERE id=? RETURNING tags", now, w.DashboardID).Scan(&parentJSON); err != nil {
		return w, err
	}
	var parent map[string]string
	if err := json.Unmarshal(parentJSON, &parent); err != nil {
		return w, err
	}
	w.mergeTags(parent)
	if err := w.checkQuerySize(); err != nil {
		return w, err
	}
	return w, tx.Commit()
}

func (s *Store) DeleteWidget(ctx context.Context, id int64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var dashboardID int64
	if err := tx.QueryRowContext(ctx, "DELETE FROM widgets WHERE id=? RETURNING dashboard_id", id).Scan(&dashboardID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "UPDATE dashboards SET updated_at=? WHERE id=?", time.Now().UTC().Format(time.RFC3339Nano), dashboardID); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) Reorder(ctx context.Context, id int64, ids []int64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := time.Now().UTC().Format(time.RFC3339Nano)
	var count int
	if err := tx.QueryRowContext(ctx, `UPDATE dashboards SET updated_at=? WHERE id=?
		RETURNING (SELECT count(*) FROM widgets WHERE dashboard_id=?)`, now, id, id).Scan(&count); err != nil {
		return err
	}
	if len(ids) != count {
		return fmt.Errorf("%w: order must include all %d widgets", ErrInvalid, count)
	}
	seen := make(map[int64]bool, count)
	for pos, widgetID := range ids {
		if seen[widgetID] {
			return fmt.Errorf("%w: duplicate widget id %d", ErrInvalid, widgetID)
		}
		seen[widgetID] = true
		res, err := tx.ExecContext(ctx, "UPDATE widgets SET position=?,updated_at=? WHERE id=? AND dashboard_id=?", pos, now, widgetID, id)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if n == 0 {
			return fmt.Errorf("%w: widget %d does not belong to this dashboard", ErrInvalid, widgetID)
		}
	}
	return tx.Commit()
}
