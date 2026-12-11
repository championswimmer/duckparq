// Package dashboards stores dashboard layouts and their widget queries in SQLite.
package dashboards

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"strings"

	"github.com/championswimmer/duckparq/internal/aggregate"
	"github.com/championswimmer/duckparq/internal/tags"
)

var ErrInvalid = errors.New("invalid dashboard or widget")

type DashboardInput struct {
	Name         string            `json:"name"`
	Tags         map[string]string `json:"tags"`
	DefaultRange string            `json:"default_range"`
}

type Dashboard struct {
	DashboardInput
	ID        int64  `json:"id"`
	Position  int    `json:"position"`
	CreatedAt string `json:"created_at"`
	UpdatedAt string `json:"updated_at"`
}

type Detail struct {
	Dashboard
	Widgets []Widget `json:"widgets"`
}

type WidgetInput struct {
	Title string         `json:"title"`
	Kind  string         `json:"kind"`
	Width string         `json:"width"`
	Query aggregate.Spec `json:"query"`
}

type Widget struct {
	WidgetInput
	ID            int64             `json:"id"`
	DashboardID   int64             `json:"dashboard_id"`
	Position      int               `json:"position"`
	EffectiveTags map[string]string `json:"effective_tags"`
	CreatedAt     string            `json:"created_at"`
	UpdatedAt     string            `json:"updated_at"`
}

func (in *DashboardInput) normalize() error {
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" {
		return fmt.Errorf("%w: name is required", ErrInvalid)
	}
	if in.DefaultRange == "" {
		in.DefaultRange = "1h"
	}
	if _, ok := aggregate.PresetDuration(in.DefaultRange); !ok {
		return fmt.Errorf("%w: default_range must be 1h, 6h, 24h or 7d", ErrInvalid)
	}
	normalized, err := tags.NormalizeFilter(in.Tags)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	in.Tags = normalized
	return nil
}

func (w *Widget) mergeTags(parent map[string]string) {
	w.EffectiveTags = make(map[string]string, len(parent)+len(w.Query.Tags))
	maps.Copy(w.EffectiveTags, parent)
	maps.Copy(w.EffectiveTags, w.Query.Tags)
}

func (w Widget) checkQuerySize() error {
	spec := w.Query
	spec.Tags = w.EffectiveTags
	payload, err := json.Marshal(spec)
	if err != nil {
		return err
	}
	if len(payload) > aggregate.MaxRequestBytes {
		return fmt.Errorf("%w: widget query including dashboard tags exceeds %d bytes", ErrInvalid, aggregate.MaxRequestBytes)
	}
	return nil
}
