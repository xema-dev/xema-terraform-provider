// Copyright 2026 xema-dev
// SPDX-License-Identifier: Apache-2.0

package client

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
)

// pagedPlaces lists the places from a server that answers the n-th request with
// pages[n] and returns the query of every request.
func pagedPlaces(t *testing.T, pages ...map[string]any) ([]ExecutionTarget, []string, error) {
	t.Helper()
	var queries []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		queries = append(queries, r.URL.RawQuery)
		if len(queries) > len(pages) {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		_ = json.NewEncoder(w).Encode(pages[len(queries)-1])
	}))
	defer srv.Close()
	c := New(srv.URL, "org-1", "tok", srv.Client()).WithAPIBaseURL(srv.URL)
	places, err := c.ListExecutionTargets(context.Background())
	return places, queries, err
}

func placesPage(id string, pagination map[string]any) map[string]any {
	page := map[string]any{"data": []any{map[string]any{"id": id}}}
	if pagination != nil {
		page["pagination"] = pagination
	}
	return page
}

func TestListReadsEveryPage(t *testing.T) {
	places, queries, err := pagedPlaces(t,
		placesPage("t-1", map[string]any{"hasMore": true, "nextCursor": "c1"}),
		placesPage("t-2", map[string]any{"hasMore": false}))
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(places) != 2 || places[0].ID != "t-1" || places[1].ID != "t-2" {
		t.Fatalf("places = %+v", places)
	}
	if want := []string{"limit=100", "cursor=c1&limit=100"}; !slices.Equal(queries, want) {
		t.Fatalf("queries = %v, want %v", queries, want)
	}
}

func TestListRefusesAPartialAnswer(t *testing.T) {
	more := map[string]any{"hasMore": true, "nextCursor": "c1"}
	for name, pages := range map[string][]map[string]any{
		"missing pagination":    {placesPage("t-1", nil)},
		"more without a cursor": {placesPage("t-1", map[string]any{"hasMore": true})},
		"no hasMore":            {placesPage("t-1", map[string]any{"nextCursor": "c1"})},
		"repeated cursor":       {placesPage("t-1", more), placesPage("t-2", more)},
	} {
		places, queries, err := pagedPlaces(t, pages...)
		if err == nil || places != nil {
			t.Fatalf("%s: places = %+v, err = %v", name, places, err)
		}
		if len(queries) != len(pages) {
			t.Fatalf("%s: queries = %v", name, queries)
		}
	}
}
