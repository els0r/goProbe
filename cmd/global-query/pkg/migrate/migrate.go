// Package migrate rekeys a querier config of global-query's API client querier by the host
// IDs (machine IDs) its sensors report. Each entry's sensor is queried; an entry is rekeyed
// by the host_id of its rows and keeps its former key as host. Entries that cannot be
// rekeyed unambiguously are left as they are and reported with the reason
package migrate

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/els0r/goProbe/v4/pkg/api/goprobe/client"
	"github.com/els0r/goProbe/v4/pkg/goDB/info"
	"github.com/els0r/goProbe/v4/pkg/query"
	"github.com/els0r/goProbe/v4/pkg/results"
	"github.com/els0r/goProbe/v4/pkg/types"
	"github.com/els0r/goProbe/v4/plugins/querier/apiclient"
	"gopkg.in/yaml.v3"
)

const (
	// DefaultWindow is the default time window a sensor is queried over
	DefaultWindow = 7 * 24 * time.Hour
	// DefaultTimeout is the default time a sensor has to answer
	DefaultTimeout = 30 * time.Second
	// DefaultMaxConcurrent is the default number of sensors queried at the same time
	DefaultMaxConcurrent = 8

	// hostKey is the key of the hostname registered with a host ID
	hostKey = "host"
	// uninitializedID is the content of /etc/machine-id before systemd initialized it
	uninitializedID = "uninitialized"
)

// ErrNotMapping denotes a querier config that is not a mapping of entries
var ErrNotMapping = errors.New("querier config is not a mapping of entries")

// QueryFunc queries the sensor of the querier config entry keyed by key
type QueryFunc func(ctx context.Context, key string, cfg *client.Config) (*results.Result, error)

// SensorQuery returns a QueryFunc asking a sensor for at most one row of the traffic it
// recorded on any interface over the window before now. Each sensor has timeout to answer
func SensorQuery(window, timeout time.Duration) QueryFunc {
	return func(ctx context.Context, _ string, cfg *client.Config) (*results.Result, error) {
		ctx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()

		args := query.NewArgs(types.IfaceName, types.AnySelector)
		args.NumResults = 1
		args.First = time.Now().Add(-window).Format(time.RFC3339)
		args.Caller = "global-query migrate-querier-config"

		return client.NewFromConfig(cfg).Run(ctx, args)
	}
}

// Conversion is an entry rekeyed by the host ID its sensor reports
type Conversion struct {
	Key    string
	HostID string
}

// Unconverted is an entry left as it is, with the reason
type Unconverted struct {
	Key    string
	Reason string
}

// Report lists what happened to each entry, in the order of the querier config
type Report struct {
	Converted []Conversion
	// Unchanged lists the entries already keyed by the host ID their sensor reports
	Unchanged   []string
	Unconverted []Unconverted
}

// Print writes the report to w
func (r *Report) Print(w io.Writer) error {
	var buf bytes.Buffer

	fmt.Fprintf(&buf, "converted (%d):\n", len(r.Converted))

	for _, c := range r.Converted {
		fmt.Fprintf(&buf, "  %s -> %s\n", c.Key, c.HostID)
	}

	fmt.Fprintf(&buf, "already keyed by host ID (%d):\n", len(r.Unchanged))

	for _, key := range r.Unchanged {
		fmt.Fprintf(&buf, "  %s\n", key)
	}

	fmt.Fprintf(&buf, "unconverted, left under their key (%d):\n", len(r.Unconverted))

	for _, u := range r.Unconverted {
		fmt.Fprintf(&buf, "  %s: %s\n", u.Key, u.Reason)
	}

	_, err := w.Write(buf.Bytes())

	return err
}

// entry is one entry of the querier config
type entry struct {
	key   string
	value map[string]any

	// hostID is the host ID the sensor reports, valid if reason is empty
	hostID string
	reason string
}

// Migrate rekeys the querier config read from r and returns the rekeyed config and the report.
// Each entry's sensor is queried with queryFn, at most maxConcurrent at a time. Comments, anchors
// and aliases of the config are not preserved: each entry is written out in full
func Migrate(ctx context.Context, r io.Reader, queryFn QueryFunc, maxConcurrent int) ([]byte, *Report, error) {
	data, err := io.ReadAll(r)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to read querier config: %w", err)
	}

	// the client configs, validated and with their key files loaded
	configs, err := apiclient.ReadConfig(bytes.NewReader(data))
	if err != nil {
		return nil, nil, err
	}

	entries, err := readEntries(data)
	if err != nil {
		return nil, nil, err
	}

	queryAll(ctx, entries, configs, queryFn, maxConcurrent)

	report := classify(entries)

	out, err := encode(entries)
	if err != nil {
		return nil, nil, err
	}

	return out, report, nil
}

// readEntries returns the entries of the querier config in document order, with their values
// as written (key files are not read)
func readEntries(data []byte) ([]*entry, error) {
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("failed to parse querier config: %w", err)
	}

	if len(doc.Content) == 0 {
		return nil, nil
	}

	root := doc.Content[0]
	if root.Kind != yaml.MappingNode {
		return nil, ErrNotMapping
	}

	entries := make([]*entry, 0, len(root.Content)/2)
	for i := 0; i+1 < len(root.Content); i += 2 {
		e := &entry{key: root.Content[i].Value}
		if err := root.Content[i+1].Decode(&e.value); err != nil {
			return nil, fmt.Errorf("failed to decode querier config entry %q: %w", e.key, err)
		}

		entries = append(entries, e)
	}

	return entries, nil
}

// queryAll queries the sensor of every entry and records the host ID it reports, or the
// reason it cannot be used
func queryAll(ctx context.Context, entries []*entry, configs map[string]*apiclient.Entry, queryFn QueryFunc, maxConcurrent int) {
	if maxConcurrent <= 0 {
		maxConcurrent = DefaultMaxConcurrent
	}

	sem := make(chan struct{}, maxConcurrent)

	var wg sync.WaitGroup

	for _, e := range entries {
		cfg := configs[e.key]
		if cfg == nil {
			e.reason = "entry has no endpoint settings"
			continue
		}

		wg.Add(1)

		sem <- struct{}{}

		go func(e *entry, cfg *client.Config) {
			defer func() {
				<-sem
				wg.Done()
			}()

			res, err := queryFn(ctx, e.key, cfg)
			e.hostID, e.reason = reportedHostID(res, err)
		}(e, &cfg.Config)
	}

	wg.Wait()
}

// reportedHostID returns the single host ID of the rows of res, or the reason there is none
func reportedHostID(res *results.Result, err error) (hostID, reason string) {
	if err != nil {
		return "", fmt.Sprintf("sensor unreachable: %v", err)
	}

	if res == nil || len(res.Rows) == 0 {
		return "", "sensor returned no rows in the query window: widen it with --window"
	}

	hostID = res.Rows[0].Labels.HostID
	for _, row := range res.Rows[1:] {
		if row.Labels.HostID != hostID {
			return "", fmt.Sprintf("sensor reports mixed host IDs %q and %q", hostID, row.Labels.HostID)
		}
	}

	switch {
	case hostID == "":
		return "", "sensor reports an empty host ID"
	case hostID == info.UnknownID:
		return "", fmt.Sprintf("sensor reports host ID %q: it cannot read a machine ID", hostID)
	case strings.EqualFold(hostID, uninitializedID):
		return "", fmt.Sprintf("sensor reports host ID %q: its machine ID is not initialized", hostID)
	}

	return hostID, ""
}

// classify decides each entry's outcome. A host ID can be claimed once: by an entry keyed by
// it, or else by the first entry reporting it. An entry reporting a host ID claimed
// otherwise lists its sensor a second time or clashes with another sensor
func classify(entries []*entry) *Report {
	report := &Report{}

	claimedBy := make(map[string]string, len(entries))
	for _, e := range entries {
		claimedBy[e.key] = e.key
	}

	for _, e := range entries {
		if e.reason != "" {
			report.Unconverted = append(report.Unconverted, Unconverted{Key: e.key, Reason: e.reason})
			continue
		}

		if e.hostID == e.key {
			report.Unchanged = append(report.Unchanged, e.key)
			continue
		}

		if claimant, claimed := claimedBy[e.hostID]; claimed {
			e.reason = fmt.Sprintf("sensor reports host ID %q, already claimed by entry %q: remove the entry if it lists the same sensor, or give the sensor a distinct machine ID", e.hostID, claimant)
			report.Unconverted = append(report.Unconverted, Unconverted{Key: e.key, Reason: e.reason})

			continue
		}

		claimedBy[e.hostID] = e.key
		report.Converted = append(report.Converted, Conversion{Key: e.key, HostID: e.hostID})
	}

	return report
}

// encode writes the entries in document order: converted entries under their host ID with
// the former key as host, unless they have one, and all others under their key
func encode(entries []*entry) ([]byte, error) {
	root := &yaml.Node{Kind: yaml.MappingNode}

	for _, e := range entries {
		key, value := e.key, e.value
		if e.reason == "" && e.hostID != e.key {
			key = e.hostID
			if _, hasHost := value[hostKey]; !hasHost {
				value[hostKey] = e.key
			}
		}

		valueNode, err := entryNode(value)
		if err != nil {
			return nil, fmt.Errorf("failed to encode querier config entry %q: %w", e.key, err)
		}

		root.Content = append(root.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: key}, valueNode)
	}

	var buf bytes.Buffer

	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)

	if err := enc.Encode(&yaml.Node{Kind: yaml.DocumentNode, Content: []*yaml.Node{root}}); err != nil {
		return nil, fmt.Errorf("failed to encode querier config: %w", err)
	}

	if err := enc.Close(); err != nil {
		return nil, fmt.Errorf("failed to encode querier config: %w", err)
	}

	return buf.Bytes(), nil
}

// entryNode returns the mapping node of an entry's value, host first and the other keys sorted
func entryNode(value map[string]any) (*yaml.Node, error) {
	keys := make([]string, 0, len(value))
	for k := range value {
		if k != hostKey {
			keys = append(keys, k)
		}
	}

	slices.Sort(keys)

	if _, hasHost := value[hostKey]; hasHost {
		keys = append([]string{hostKey}, keys...)
	}

	node := &yaml.Node{Kind: yaml.MappingNode}

	for _, k := range keys {
		var v yaml.Node
		if err := v.Encode(value[k]); err != nil {
			return nil, err
		}

		node.Content = append(node.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: k}, &v)
	}

	return node, nil
}
