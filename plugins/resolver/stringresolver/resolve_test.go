package stringresolver

import (
	"context"
	"testing"

	"github.com/els0r/goProbe/v4/pkg/distributed/hosts"
	"github.com/stretchr/testify/require"
)

func TestResolver_Sorted(t *testing.T) {
	r := &Resolver{sorted: true}
	got, err := r.Resolve(context.Background(), "b, a, c, a,,b ,  d ")
	require.Nil(t, err, "Resolve should not return an error")

	want := hosts.Hosts{"a", "b", "c", "d"}
	require.Equal(t, want, got)
}

func TestResolver_Unsorted(t *testing.T) {
	r := &Resolver{sorted: false}
	// Unsorted output is map-iteration order; just assert set equality and length.
	got, err := r.Resolve(context.Background(), "x,x,y,,z, y ")
	require.Nil(t, err, "Resolve should not return an error")
	require.Len(t, got, 3, "expected 3 unique hosts")

	// Convert to set for stable checks
	have := map[string]struct{}{}
	for _, h := range got {
		have[h] = struct{}{}
	}
	for _, exp := range []string{"x", "y", "z"} {
		_, ok := have[exp]
		require.True(t, ok, "missing expected host %q in %v", exp, got)
	}
}

func TestResolver_EmptyInput(t *testing.T) {
	r := &Resolver{sorted: true}
	got, err := r.Resolve(context.Background(), "   , , ")
	require.Nil(t, err, "Resolve should not return an error")
	require.Equal(t, len(got), 0, "expected empty result")
}

// mapRegistry registers the host IDs in hostnames, each with its hostname (empty for none)
type mapRegistry map[hosts.ID]string

func (m mapRegistry) HostIDsFor(hostname string) (ids hosts.Hosts) {
	for id, name := range m {
		if name != "" && name == hostname {
			ids = append(ids, id)
		}
	}

	return ids
}

func (m mapRegistry) HostnameOf(id hosts.ID) (string, bool) {
	name, ok := m[id]
	return name, ok
}

func TestResolver_HostnameSelector(t *testing.T) {
	registry := mapRegistry{
		"id-a": "edge-1",
		"id-b": "edge-1",
		"id-c": "edge-2",
		"id-d": "",
		// a host ID that is also another sensor's hostname
		"edge-3": "edge-4",
		"id-e":   "edge-3",
	}

	tests := []struct {
		name  string
		query string
		want  hosts.Hosts
	}{
		{name: "hostname resolves to its host ID", query: "edge-2", want: hosts.Hosts{"id-c"}},
		{name: "duplicated hostname resolves to all its host IDs", query: "edge-1", want: hosts.Hosts{"id-a", "id-b"}},
		{name: "unknown token passes through as host ID", query: "nowhere", want: hosts.Hosts{"nowhere"}},
		{name: "registered host ID is kept", query: "id-d", want: hosts.Hosts{"id-d"}},
		{name: "host ID wins over hostname", query: "edge-3", want: hosts.Hosts{"edge-3"}},
		{name: "mixed tokens deduplicated", query: "edge-1, id-a ,edge-2,nowhere,,", want: hosts.Hosts{"id-a", "id-b", "id-c", "nowhere"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := NewResolver(true, WithRegistry(registry)).Resolve(context.Background(), tt.query)
			require.NoError(t, err)
			require.Equal(t, tt.want, got)
		})
	}
}

func TestResolver_WithoutRegistry_HostnamesAreHostIDs(t *testing.T) {
	got, err := NewResolver(true).Resolve(context.Background(), "edge-1,id-a")
	require.NoError(t, err)
	require.Equal(t, hosts.Hosts{"edge-1", "id-a"}, got)
}
