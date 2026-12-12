// Package tags stores user-assigned service metadata alongside the auth tables.
package tags

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
)

var ErrInvalid = errors.New("invalid service tags")

var slug = regexp.MustCompile("^[a-z0-9-]+$")

func Normalize(axis, value string) (string, string, error) {
	axis = strings.ToLower(strings.TrimSpace(axis))
	value = strings.ToLower(strings.TrimSpace(value))
	if len(axis) > 24 || !slug.MatchString(axis) {
		return "", "", fmt.Errorf("%w: axis must be 1–24 letters, digits or hyphens", ErrInvalid)
	}
	if len(value) > 32 || !slug.MatchString(value) {
		return "", "", fmt.Errorf("%w: value must be 1–32 letters, digits or hyphens", ErrInvalid)
	}
	return axis, value, nil
}

// NormalizeFilter validates each axis/value independently of the current registry.
func NormalizeFilter(filter map[string]string) (map[string]string, error) {
	values := make(map[string]string, len(filter))
	for axis, value := range filter {
		a, v, err := Normalize(axis, value)
		if err != nil {
			return nil, err
		}
		if _, exists := values[a]; exists {
			return nil, fmt.Errorf("%w: duplicate axis %q", ErrInvalid, a)
		}
		values[a] = v
	}
	return values, nil
}

type Registry struct{ db *sql.DB }

func NewRegistry(db *sql.DB) (*Registry, error) {
	_, err := db.Exec(`CREATE TABLE IF NOT EXISTS service_tags (
		service_name TEXT NOT NULL, axis TEXT NOT NULL, value TEXT NOT NULL,
		PRIMARY KEY (service_name, axis)
	)`)
	if err != nil {
		return nil, err
	}
	return &Registry{db: db}, nil
}

func (r *Registry) Replace(ctx context.Context, service string, tags map[string]string) error {
	if service == "" || tags == nil {
		return fmt.Errorf("%w: supply a service name and a tags object", ErrInvalid)
	}
	values, err := NormalizeFilter(tags)
	if err != nil {
		return err
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, "DELETE FROM service_tags WHERE service_name = ?", service); err != nil {
		return err
	}
	for a, v := range values {
		if _, err := tx.ExecContext(ctx, "INSERT INTO service_tags (service_name, axis, value) VALUES (?, ?, ?)", service, a, v); err != nil {
			return err
		}
	}
	return commitCheckedTags(ctx, tx)
}

// Update atomically changes one axis without requiring callers to read the
// current service tags first.
func (r *Registry) Update(ctx context.Context, service, axis string, value *string) error {
	if service == "" {
		return fmt.Errorf("%w: supply a service name and axis", ErrInvalid)
	}
	normalizedAxis, _, err := Normalize(axis, "value")
	if err != nil {
		return err
	}
	var normalizedValue string
	if value != nil {
		normalizedAxis, normalizedValue, err = Normalize(axis, *value)
		if err != nil {
			return err
		}
	}

	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if value == nil {
		if _, err := tx.ExecContext(ctx, "DELETE FROM service_tags WHERE service_name = ? AND axis = ?", service, normalizedAxis); err != nil {
			return err
		}
	} else if _, err := tx.ExecContext(
		ctx,
		`INSERT INTO service_tags (service_name, axis, value) VALUES (?, ?, ?)
		 ON CONFLICT(service_name, axis) DO UPDATE SET value = excluded.value`,
		service, normalizedAxis, normalizedValue,
	); err != nil {
		return err
	}
	return commitCheckedTags(ctx, tx)
}

// Check the proposed final state while holding the SQLite write lock.
func commitCheckedTags(ctx context.Context, tx *sql.Tx) error {
	var axes, maxValues int
	if err := tx.QueryRowContext(ctx, `SELECT count(*), coalesce(max(n), 0) FROM (
		SELECT count(DISTINCT value) AS n FROM service_tags GROUP BY axis
	)`).Scan(&axes, &maxValues); err != nil {
		return err
	}
	if axes > 5 {
		return fmt.Errorf("%w: at most 5 axes are allowed", ErrInvalid)
	}
	if maxValues > 20 {
		return fmt.Errorf("%w: at most 20 values per axis are allowed", ErrInvalid)
	}
	return tx.Commit()
}

// Snapshot keeps service resolution and the tags displayed with results consistent.
type Snapshot map[string]map[string]string

func (r *Registry) Snapshot(ctx context.Context) (Snapshot, error) {
	rows, err := r.db.QueryContext(ctx, "SELECT service_name, axis, value FROM service_tags")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := Snapshot{}
	for rows.Next() {
		var service, axis, value string
		if err := rows.Scan(&service, &axis, &value); err != nil {
			return nil, err
		}
		if result[service] == nil {
			result[service] = map[string]string{}
		}
		result[service][axis] = value
	}
	return result, rows.Err()
}

// ResolveServices returns nil for no restriction and a non-nil, possibly empty
// list for an active filter. Callers must preserve that distinction.
func (s Snapshot) ResolveServices(filter map[string]string) []string {
	if len(filter) == 0 {
		return nil
	}
	names := []string{}
	for service, values := range s {
		matches := true
		for axis, want := range filter {
			if values[axis] != want {
				matches = false
				break
			}
		}
		if matches {
			names = append(names, service)
		}
	}
	slices.Sort(names)
	return names
}

func (s Snapshot) Axes() map[string][]string {
	sets := map[string]map[string]bool{}
	for _, tags := range s {
		for axis, value := range tags {
			if sets[axis] == nil {
				sets[axis] = map[string]bool{}
			}
			sets[axis][value] = true
		}
	}
	axes := map[string][]string{}
	for axis, values := range sets {
		axes[axis] = slices.Sorted(maps.Keys(values))
	}
	return axes
}

func (s Snapshot) GroupValue(service, axis string) string {
	if value := s[service][axis]; value != "" {
		return value
	}
	return "(untagged)"
}
