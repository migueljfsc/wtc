package store

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/migueljfsc/wtc/internal/model"
)

// Places are stored as arrays without field names, so that a search for "env" doesn't
// find all of them. The order is that of placeColumns.

func encodePlaces(places []model.Place) (any, error) {
	if len(places) == 0 {
		return nil, nil
	}
	rows := make([][4]string, len(places))
	for i, p := range places {
		rows[i] = [4]string{p.Env, p.Cluster, p.Service, p.Owner}
	}
	b, err := json.Marshal(rows)
	if err != nil {
		return nil, fmt.Errorf("encode places: %w", err)
	}
	return string(b), nil
}

func decodePlaces(s string) ([]model.Place, error) {
	if s == "" {
		return nil, nil
	}
	var rows [][4]string
	if err := json.Unmarshal([]byte(s), &rows); err != nil {
		return nil, fmt.Errorf("decode places: %w", err)
	}
	places := make([]model.Place, len(rows))
	for i, r := range rows {
		places[i] = model.Place{Env: r[0], Cluster: r[1], Service: r[2], Owner: r[3]}
	}
	return places, nil
}

var placeColumns = [4]string{"env", "cluster", "service", "owner"}

func (a AggScope) sets() [4][]string { return [4][]string{a.Envs, a.Clusters, a.Services, a.Owners} }

// placedEvents is the table to look for places in. SQLite would rather read all events
// of a kind than the few that have places, so it is told where to look; the others know.
func (d dialect) placedEvents() string {
	if d == dialectSQLite {
		return "events INDEXED BY idx_events_places_ts"
	}
	return "events"
}

// hasPlaces is the condition for the events that name several places.
func (d dialect) hasPlaces() string {
	if d == dialectMySQL {
		return "placed = 1" // it has no index on some rows only, but one on this
	}
	return "places IS NOT NULL"
}

// conds are the conditions that keep an event in scope: for its own columns, and for
// one of its places. Both are "" for a scope that takes everything. They stay apart
// because an OR of them would keep the database from using its indexes.
func (a AggScope) conds(d dialect) (own, places string, args []any) {
	var columns, fields []string
	for i, set := range a.sets() {
		if len(set) == 0 {
			continue
		}
		in := " IN (" + strings.TrimSuffix(strings.Repeat("?,", len(set)), ",") + ")"
		columns = append(columns, placeColumns[i]+in)
		field := fmt.Sprintf("p.value->>%d", i)
		if d == dialectMySQL {
			field = "p." + placeColumns[i]
		}
		fields = append(fields, field+in)
		for _, v := range set {
			args = append(args, v)
		}
	}
	if len(columns) == 0 {
		return "", "", nil
	}
	own, places = strings.Join(columns, " AND "), strings.Join(fields, " AND ")
	switch d {
	case dialectPostgres:
		places = "EXISTS (SELECT 1 FROM jsonb_array_elements(places::jsonb) AS p(value) WHERE " + places + ")"
	case dialectMySQL:
		// It can make a join of an EXISTS that reads the places before the event that they are of.
		paths := make([]string, len(placeColumns))
		for i, c := range placeColumns {
			paths[i] = fmt.Sprintf("%s VARCHAR(512) CHARACTER SET utf8mb4 COLLATE utf8mb4_bin PATH '$[%d]'", c, i)
		}
		places = "(SELECT COUNT(*) FROM JSON_TABLE(places, '$[*]' COLUMNS (" + strings.Join(paths, ", ") + ")) AS p WHERE " + places + ") > 0"
	default:
		places = "EXISTS (SELECT 1 FROM json_each(places) AS p WHERE " + places + ")"
	}
	return own, d.hasPlaces() + " AND " + places, args
}
