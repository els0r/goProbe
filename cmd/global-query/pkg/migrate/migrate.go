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
	// nullTag is the YAML tag of a null value
	nullTag = "!!null"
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

// Report lists what happened to each entry, in the order of the querier config. Entries merged
// into the config root come last, sorted by key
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
	key string
	// settings are the entry's settings as written, with merges resolved. They are nil for a
	// key without a value
	settings map[string]yaml.Node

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

// readEntries returns the entries of the querier config with their settings as written (key files
// are not read). The YAML decoder resolves merges, on the root and in entries, so the entries are
// the ones apiclient.ReadConfig returns: those of the root in document order, then the merged ones
// sorted by key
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

	var values map[string]yaml.Node
	if err := root.Decode(&values); err != nil {
		return nil, fmt.Errorf("failed to decode querier config: %w", err)
	}

	entries := make([]*entry, 0, len(values))

	for _, key := range entryKeys(root, values) {
		e, value := &entry{key: key}, values[key]
		if err := value.Decode(&e.settings); err != nil {
			return nil, fmt.Errorf("failed to decode querier config entry %q: %w", key, err)
		}

		entries = append(entries, e)
	}

	return entries, nil
}

// entryKeys returns the keys of values: the ones written in root in document order, then the
// others sorted
func entryKeys(root *yaml.Node, values map[string]yaml.Node) []string {
	keys := make([]string, 0, len(values))
	seen := make(map[string]struct{}, len(values))

	for i := 0; i < len(root.Content); i += 2 {
		key := resolveAlias(root.Content[i]).Value

		_, exists := values[key]
		_, dup := seen[key]

		if !exists || dup {
			continue
		}

		seen[key] = struct{}{}

		keys = append(keys, key)
	}

	written := len(keys)

	for key := range values {
		if _, exists := seen[key]; !exists {
			keys = append(keys, key)
		}
	}

	slices.Sort(keys[written:])

	return keys
}

// resolveAlias returns the node n refers to if it is an alias, n otherwise
func resolveAlias(n *yaml.Node) *yaml.Node {
	if n.Kind == yaml.AliasNode {
		return n.Alias
	}

	return n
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
			e.reason = "entry has no settings: set its addr"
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

	if res != nil {
		if err := res.RejectionErr(); err != nil {
			return "", fmt.Sprintf("sensor did not run the query, retry: %v", err)
		}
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

// encode writes the entries in the order of entries: converted entries under their host ID with
// the former key as host, unless they have one, and all others under their key
func encode(entries []*entry) ([]byte, error) {
	root := &yaml.Node{Kind: yaml.MappingNode}

	for _, e := range entries {
		key := e.key
		if e.reason == "" && e.hostID != e.key {
			key = e.hostID

			host := e.settings[hostKey]
			if h := resolveAlias(&host); h.Value == "" || h.ShortTag() == nullTag {
				e.settings[hostKey] = *stringNode(e.key)
			}
		}

		value, err := entryNode(e.settings)
		if err != nil {
			return nil, fmt.Errorf("failed to encode querier config entry %q: %w", e.key, err)
		}

		root.Content = append(root.Content, stringNode(key), value)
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

// entryNode returns the node of an entry's settings, host first and the others sorted. An entry
// without settings stays a key without a value: apiclient.ReadConfig rejects an empty mapping
func entryNode(settings map[string]yaml.Node) (*yaml.Node, error) {
	if settings == nil {
		return &yaml.Node{Kind: yaml.ScalarNode, Tag: nullTag}, nil
	}

	keys := make([]string, 0, len(settings))
	for k := range settings {
		if k != hostKey {
			keys = append(keys, k)
		}
	}

	slices.Sort(keys)

	if _, hasHost := settings[hostKey]; hasHost {
		keys = append([]string{hostKey}, keys...)
	}

	node := &yaml.Node{Kind: yaml.MappingNode}

	for _, k := range keys {
		setting := settings[k]

		value, err := settingNode(&setting)
		if err != nil {
			return nil, err
		}

		node.Content = append(node.Content, stringNode(k), value)
	}

	return node, nil
}

// settingNode returns the node of a setting without aliases, anchors and comments. A scalar
// keeps the text it is written with: a key or token like 0123 or 1e5 is not a number
func settingNode(setting *yaml.Node) (*yaml.Node, error) {
	setting = resolveAlias(setting)
	if setting.Kind == yaml.ScalarNode {
		return &yaml.Node{Kind: yaml.ScalarNode, Tag: setting.Tag, Value: setting.Value, Style: setting.Style}, nil
	}

	// not a setting of an entry, all of which are scalars
	var (
		v    any
		node yaml.Node
	)

	if err := setting.Decode(&v); err != nil {
		return nil, err
	}

	if err := node.Encode(v); err != nil {
		return nil, err
	}

	return &node, nil
}

func stringNode(value string) *yaml.Node {
	return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: value}
}
