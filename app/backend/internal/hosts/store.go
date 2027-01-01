package hosts

import (
	"bytes"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"

	"gopkg.in/yaml.v3"

	"grid/internal/apphome"
	"grid/internal/fsatomic"
	"grid/internal/gridv2"
)

const (
	// StoreVersion is the hosts.yaml schema version this package writes.
	StoreVersion = 2
	// LegacyStoreVersion is the prior schema version imported safely on load.
	LegacyStoreVersion = 1
	// FileName is the host-list store file name under the config root.
	FileName = "hosts.yaml"
	// ConfigDirEnv is the test-isolation env var that relocates the config
	// root verbatim (mirrors internal/settings.ConfigDirEnv).
	ConfigDirEnv = "GRID_CONFIG_DIR"

	lockWait  = 5 * time.Second
	lockPoll  = 25 * time.Millisecond
	lockStale = 30 * time.Second
)

var (
	// ErrHostNotFound indicates a host entry does not exist in hosts.yaml.
	ErrHostNotFound = errors.New("host not found")
	// ErrURLCollision indicates another host entry already owns the target URL.
	ErrURLCollision = errors.New("host URL already registered")
	// ErrHostIDCollision indicates another host entry already owns the target host_id.
	ErrHostIDCollision = errors.New("host_id already registered")
	// ErrNameCollision indicates a host name collision.
	ErrNameCollision = errors.New("host name already registered")
	// ErrAmbiguousHost indicates a selector matched more than one registered host.
	ErrAmbiguousHost = errors.New("ambiguous host selector")
	// ErrUnverifiedHost indicates the target host lacks a verified host_id.
	ErrUnverifiedHost = errors.New("host is unverified")
	// ErrIdentityMismatch indicates a host address reported a different host_id than registered.
	ErrIdentityMismatch = errors.New("host identity mismatch")
	// ErrMissingHostID indicates a probed server did not advertise a valid host_id.
	ErrMissingHostID = errors.New("server did not report a valid host_id")
	// ErrUnsupportedVersion indicates hosts.yaml uses an unsupported schema version.
	ErrUnsupportedVersion = errors.New("unsupported hosts.yaml version")
	// ErrDanglingDefault indicates default_host references a host_id not registered in hosts.yaml.
	ErrDanglingDefault = errors.New("default_host is not registered in hosts.yaml")
	// ErrLegacyDefaultReviewRequired indicates a legacy v1 default_host requires review/verification before routing or silent upgrade.
	ErrLegacyDefaultReviewRequired = errors.New("legacy default_host requires review before routing")
)

// AmbiguousHostMatch describes one candidate host in an AmbiguousHostError.
type AmbiguousHostMatch struct {
	HostID string
	Name   string
	URL    string
}

// AmbiguousHostError is returned when a non-ID/non-URL selector matches multiple verified hosts.
type AmbiguousHostError struct {
	Selector string
	Matches  []AmbiguousHostMatch
}

func (e *AmbiguousHostError) Error() string {
	parts := make([]string, 0, len(e.Matches))
	for _, m := range e.Matches {
		if m.Name != "" {
			parts = append(parts, fmt.Sprintf("%s (%s, %s)", m.HostID, m.Name, m.URL))
		} else {
			parts = append(parts, fmt.Sprintf("%s (%s)", m.HostID, m.URL))
		}
	}
	return fmt.Sprintf("%s %q matches multiple hosts: %s — specify a host_id or full https:// URL", ErrAmbiguousHost.Error(), e.Selector, strings.Join(parts, "; "))
}

func (e *AmbiguousHostError) Unwrap() error { return ErrAmbiguousHost }

// IdentityMismatchError is returned when an endpoint reports a different host_id
// than the verified host_id recorded for that registration.
type IdentityMismatchError struct {
	URL            string
	ExpectedHostID string
	ActualHostID   string
}

func (e *IdentityMismatchError) Error() string {
	return fmt.Sprintf("%s at %s: expected %s, got %s — confirm replacement before sending work", ErrIdentityMismatch.Error(), e.URL, e.ExpectedHostID, e.ActualHostID)
}

func (e *IdentityMismatchError) Unwrap() error { return ErrIdentityMismatch }

// Transport is the closed set of host transport classifications.
type Transport string

const (
	TransportTailnet Transport = "tailnet"
	TransportHTTPS   Transport = "https"
	TransportHTTP    Transport = "http"
)

var validTransports = map[Transport]bool{
	TransportTailnet: true,
	TransportHTTPS:   true,
	TransportHTTP:    true,
}

// ParseTransport parses a raw string into the closed Transport set.
func ParseTransport(s string) (Transport, error) {
	t := Transport(s)
	if !validTransports[t] {
		return "", fmt.Errorf("invalid transport %q", s)
	}
	return t, nil
}

// String returns the wire string value of Transport.
func (t Transport) String() string {
	return string(t)
}

// ClassifyTransport derives the Transport for a normalized HTTP(S) origin.
func ClassifyTransport(origin string) Transport {
	u, err := url.Parse(strings.TrimSpace(origin))
	if err != nil {
		return TransportHTTP
	}
	host := strings.ToLower(u.Hostname())
	if strings.HasSuffix(host, ".ts.net") {
		return TransportTailnet
	}
	if strings.EqualFold(u.Scheme, "https") {
		return TransportHTTPS
	}
	return TransportHTTP
}

// Host is one registered remote peer host in hosts.yaml (schema version 2).
// URL is the normalized HTTPS origin where to connect.
// HostID is the verified durable host_<12> identity; empty means unverified.
type Host struct {
	URL    string `yaml:"url" json:"url"`
	HostID string `yaml:"host_id,omitempty" json:"host_id,omitempty"`
}

// Verified reports whether the host registration has a verified host_id.
func (h Host) Verified() bool {
	return h.HostID != ""
}

// CacheEntry holds optional offline display metadata keyed by verified host_id.
// It is display-only and never trusted for routing or written back to the host.
type CacheEntry struct {
	Name          string `yaml:"name,omitempty" json:"name,omitempty"`
	InstanceColor string `yaml:"instance_color,omitempty" json:"instance_color,omitempty"`
}

// Empty reports whether both cached display fields are unset.
func (c CacheEntry) Empty() bool {
	return strings.TrimSpace(c.Name) == "" && strings.TrimSpace(c.InstanceColor) == ""
}

// LegacyIssueKind classifies unresolved items surfaced while importing a legacy v1 file.
type LegacyIssueKind string

const (
	LegacyIssueDroppedHTTP       LegacyIssueKind = "dropped_http"
	LegacyIssueDroppedLoopback   LegacyIssueKind = "dropped_loopback"
	LegacyIssueDroppedDuplicate  LegacyIssueKind = "dropped_duplicate"
	LegacyIssueDroppedInvalid    LegacyIssueKind = "dropped_invalid"
	LegacyIssueUnresolvedDefault LegacyIssueKind = "unresolved_default"
	LegacyIssueAmbiguousDefault  LegacyIssueKind = "ambiguous_default"
)

// LegacyIssue describes a legacy v1 record or default that requires review.
type LegacyIssue struct {
	Kind    LegacyIssueKind `json:"kind"`
	Name    string          `json:"name,omitempty"`
	URL     string          `json:"url,omitempty"`
	Message string          `json:"message"`
}

// File is the hosts.yaml document (schema version 2).
type File struct {
	Version     int                   `yaml:"version" json:"version"`
	Hosts       []Host                `yaml:"hosts" json:"hosts"`
	DefaultHost string                `yaml:"default_host,omitempty" json:"default_host,omitempty"`
	Cache       map[string]CacheEntry `yaml:"cache,omitempty" json:"cache,omitempty"`

	// Runtime-only metadata (never serialized to YAML):
	SourceVersion     int               `yaml:"-" json:"-"`
	LegacyIssues      []LegacyIssue     `yaml:"-" json:"-"`
	LegacyDefaultName string            `yaml:"-" json:"-"`
	LegacyAliases     map[string]string `yaml:"-" json:"-"`
}

func emptyFile() File {
	return File{Version: StoreVersion, Hosts: []Host{}}
}

// DefaultPath resolves the canonical store path (~/.config/grid/hosts.yaml)
// via apphome.ConfigDir(), honoring GRID_CONFIG_DIR when set to a non-whitespace
// value. It never honors $XDG_CONFIG_HOME or os.UserConfigDir().
func DefaultPath() (string, error) {
	if override := strings.TrimSpace(os.Getenv(ConfigDirEnv)); override != "" {
		return filepath.Join(override, FileName), nil
	}
	dir, err := apphome.ConfigDir()
	if err != nil {
		return "", fmt.Errorf("resolving config directory: %w", err)
	}
	return filepath.Join(dir, FileName), nil
}

// Load reads hosts.yaml from path. A missing file yields an empty version-2
// File. Version 2 files are strictly validated; version 1 files are imported
// safely in memory (preserving direct HTTPS entries and surfacing dropped
// HTTP/loopback records or unresolved legacy defaults for review without
// modifying disk). Unsupported versions, malformed YAML, credentials, remote
// HTTP, loopback, or duplicate entries fail without modifying disk.
func Load(path string) (File, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return emptyFile(), nil
	}
	if err != nil {
		return File{}, fmt.Errorf("reading %s: %w", path, err)
	}
	return Parse(data, path)
}

// Parse parses and validates a hosts.yaml document from raw bytes.
func Parse(data []byte, sourceName string) (File, error) {
	if sourceName == "" {
		sourceName = FileName
	}
	if bytes.ContainsRune(data, '\r') && !bytes.Contains(data, []byte("\r\n")) {
		return File{}, fmt.Errorf("%s: unsupported CR line endings", sourceName)
	}

	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return File{}, fmt.Errorf("parsing %s: %w", sourceName, err)
	}
	if err := rejectCredentialNodes(sourceName, &doc); err != nil {
		return File{}, err
	}

	ver, err := extractVersion(sourceName, &doc)
	if err != nil {
		return File{}, err
	}

	switch ver {
	case StoreVersion:
		return parseV2(data, sourceName)
	case LegacyStoreVersion:
		return importLegacyV1(data, sourceName)
	default:
		return File{}, fmt.Errorf("%s: %w %d (this grid supports version %d and legacy import from version %d)", sourceName, ErrUnsupportedVersion, ver, StoreVersion, LegacyStoreVersion)
	}
}

func extractVersion(path string, doc *yaml.Node) (int, error) {
	if doc == nil || len(doc.Content) == 0 {
		return 0, fmt.Errorf("%s: %w (missing version)", path, ErrUnsupportedVersion)
	}
	root := doc.Content[0]
	if root.Kind != yaml.MappingNode {
		return 0, fmt.Errorf("%s: expected YAML mapping at top level", path)
	}
	for i := 0; i+1 < len(root.Content); i += 2 {
		k := root.Content[i]
		v := root.Content[i+1]
		if k.Kind == yaml.ScalarNode && k.Value == "version" {
			var ver int
			if err := v.Decode(&ver); err != nil {
				return 0, fmt.Errorf("%s: %w %q", path, ErrUnsupportedVersion, v.Value)
			}
			return ver, nil
		}
	}
	return 0, fmt.Errorf("%s: %w (missing version)", path, ErrUnsupportedVersion)
}

func parseV2(data []byte, path string) (File, error) {
	var f File
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&f); err != nil {
		return File{}, fmt.Errorf("parsing %s: %w", path, err)
	}
	if f.Hosts == nil {
		f.Hosts = []Host{}
	}
	if err := validateV2(path, f); err != nil {
		return File{}, err
	}
	f.SourceVersion = StoreVersion
	return f, nil
}

type legacyV1Host struct {
	Name         string `yaml:"name"`
	URL          string `yaml:"url"`
	CanonicalURL string `yaml:"canonical_url,omitempty"`
}

type legacyV1File struct {
	Version     int            `yaml:"version"`
	DefaultHost string         `yaml:"default_host,omitempty"`
	Hosts       []legacyV1Host `yaml:"hosts"`
}

func importLegacyV1(data []byte, path string) (File, error) {
	var raw legacyV1File
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&raw); err != nil {
		return File{}, fmt.Errorf("parsing legacy v1 %s: %w", path, err)
	}
	if raw.DefaultHost != "" {
		if msg := ValidateName(raw.DefaultHost); msg != "" {
			return File{}, fmt.Errorf("%s: legacy default_host %q is invalid (%s)", path, raw.DefaultHost, msg)
		}
	}

	out := File{
		Version:       StoreVersion,
		Hosts:         []Host{},
		SourceVersion: LegacyStoreVersion,
		LegacyAliases: make(map[string]string),
	}

	seenNames := make(map[string]int)
	seenURLs := make(map[string]bool)
	importedByName := make(map[string][]string)

	for _, entry := range raw.Hosts {
		if msg := ValidateName(entry.Name); msg != "" {
			return File{}, fmt.Errorf("%s: legacy host name %q is invalid (%s)", path, entry.Name, msg)
		}
		seenNames[entry.Name]++

		// Always reject embedded credentials even on legacy records.
		if hasEmbeddedCredentials(entry.URL) {
			return File{}, fmt.Errorf("%s: legacy host %q url must not contain credentials", path, entry.Name)
		}
		if entry.CanonicalURL != "" && hasEmbeddedCredentials(entry.CanonicalURL) {
			return File{}, fmt.Errorf("%s: legacy host %q canonical_url must not contain credentials", path, entry.Name)
		}

		normOrig, origErr := NormalizeOrigin(entry.URL)
		if origErr != nil {
			out.LegacyIssues = append(out.LegacyIssues, LegacyIssue{
				Kind:    LegacyIssueDroppedInvalid,
				Name:    entry.Name,
				URL:     entry.URL,
				Message: fmt.Sprintf("legacy entry %q has invalid url %q (%v) and was not imported", entry.Name, entry.URL, origErr),
			})
			continue
		}

		if IsLoopbackOrigin(normOrig) || IsUnspecifiedOrigin(normOrig) {
			out.LegacyIssues = append(out.LegacyIssues, LegacyIssue{
				Kind:    LegacyIssueDroppedLoopback,
				Name:    entry.Name,
				URL:     normOrig,
				Message: fmt.Sprintf("legacy loopback/SSH entry %q (%s) was not imported; localhost is discovered separately and SSH tunnels are retired", entry.Name, normOrig),
			})
			continue
		}

		u, _ := url.Parse(normOrig)
		if u == nil || u.Scheme != "https" {
			out.LegacyIssues = append(out.LegacyIssues, LegacyIssue{
				Kind:    LegacyIssueDroppedHTTP,
				Name:    entry.Name,
				URL:     normOrig,
				Message: fmt.Sprintf("legacy HTTP entry %q (%s) was not imported; remote hosts require https://", entry.Name, normOrig),
			})
			continue
		}

		if seenURLs[normOrig] {
			out.LegacyIssues = append(out.LegacyIssues, LegacyIssue{
				Kind:    LegacyIssueDroppedDuplicate,
				Name:    entry.Name,
				URL:     normOrig,
				Message: fmt.Sprintf("duplicate legacy HTTPS entry %q (%s) skipped", entry.Name, normOrig),
			})
			continue
		}

		seenURLs[normOrig] = true
		out.Hosts = append(out.Hosts, Host{URL: normOrig})
		out.LegacyAliases[normOrig] = entry.Name
		importedByName[entry.Name] = append(importedByName[entry.Name], normOrig)
	}

	if raw.DefaultHost != "" {
		out.LegacyDefaultName = raw.DefaultHost
		switch {
		case seenNames[raw.DefaultHost] > 1 || len(importedByName[raw.DefaultHost]) > 1:
			out.LegacyIssues = append(out.LegacyIssues, LegacyIssue{
				Kind:    LegacyIssueAmbiguousDefault,
				Name:    raw.DefaultHost,
				Message: fmt.Sprintf("legacy default_host %q matched multiple entries; review with 'grid hosts list' and set a verified default or run 'grid hosts default --clear'", raw.DefaultHost),
			})
		case len(importedByName[raw.DefaultHost]) == 1:
			out.LegacyIssues = append(out.LegacyIssues, LegacyIssue{
				Kind:    LegacyIssueUnresolvedDefault,
				Name:    raw.DefaultHost,
				URL:     importedByName[raw.DefaultHost][0],
				Message: fmt.Sprintf("legacy default_host %q (%s) is unverified; verify with 'grid hosts check' and set 'grid hosts default' or clear with 'grid hosts default --clear'", raw.DefaultHost, importedByName[raw.DefaultHost][0]),
			})
		default:
			out.LegacyIssues = append(out.LegacyIssues, LegacyIssue{
				Kind:    LegacyIssueUnresolvedDefault,
				Name:    raw.DefaultHost,
				Message: fmt.Sprintf("legacy default_host %q could not be imported (missing or non-HTTPS); run 'grid hosts default --clear' or select a verified host", raw.DefaultHost),
			})
		}
	}

	if len(out.LegacyAliases) == 0 {
		out.LegacyAliases = nil
	}
	return out, nil
}

func hasEmbeddedCredentials(raw string) bool {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return false
	}
	if u, err := url.Parse(trimmed); err == nil && u.User != nil {
		return true
	}
	if idx := strings.Index(trimmed, "://"); idx >= 0 {
		rest := trimmed[idx+3:]
		if slash := strings.IndexAny(rest, "/?#"); slash >= 0 {
			rest = rest[:slash]
		}
		if strings.Contains(rest, "@") {
			return true
		}
	}
	return false
}

func rejectCredentialNodes(path string, node *yaml.Node) error {
	if node == nil {
		return nil
	}
	if node.Kind == yaml.MappingNode {
		for i := 0; i+1 < len(node.Content); i += 2 {
			k := node.Content[i]
			v := node.Content[i+1]
			if k.Kind == yaml.ScalarNode && IsForbiddenCredentialKey(k.Value) {
				return fmt.Errorf("%s: forbidden credential key %q — credentials must not be stored in hosts.yaml", path, k.Value)
			}
			if err := rejectCredentialNodes(path, v); err != nil {
				return err
			}
		}
		return nil
	}
	for _, child := range node.Content {
		if err := rejectCredentialNodes(path, child); err != nil {
			return err
		}
	}
	return nil
}

func validateCacheString(field, val string) string {
	if len(val) > MaxNameLength {
		return fmt.Sprintf("%s exceeds maximum length of %d characters", field, MaxNameLength)
	}
	for _, r := range val {
		if unicode.IsControl(r) {
			return fmt.Sprintf("%s must not contain control characters", field)
		}
	}
	return ""
}

// validateV2 enforces all version-2 invariants on both read and write paths.
func validateV2(path string, f File) error {
	if f.Version != StoreVersion {
		return fmt.Errorf("%s: %w %d (expected %d)", path, ErrUnsupportedVersion, f.Version, StoreVersion)
	}
	if f.DefaultHost != "" {
		if err := gridv2.ValidateHostID(f.DefaultHost); err != nil {
			return fmt.Errorf("%s: default_host %q must be a verified host_<12> ID (%v)", path, f.DefaultHost, err)
		}
	}
	seenURL := make(map[string]bool, len(f.Hosts))
	seenID := make(map[string]bool, len(f.Hosts))
	for i, h := range f.Hosts {
		if msg := ValidateRemoteOrigin(h.URL); msg != "" {
			return fmt.Errorf("%s: hosts[%d] has invalid url %q (%s)", path, i, h.URL, msg)
		}
		if seenURL[h.URL] {
			return fmt.Errorf("%s: duplicate host url %q", path, h.URL)
		}
		seenURL[h.URL] = true

		if h.HostID != "" {
			if err := gridv2.ValidateHostID(h.HostID); err != nil {
				return fmt.Errorf("%s: hosts[%d] (%s) has invalid host_id %q (%v)", path, i, h.URL, h.HostID, err)
			}
			if seenID[h.HostID] {
				return fmt.Errorf("%s: duplicate host_id %q", path, h.HostID)
			}
			seenID[h.HostID] = true
		}
	}
	for id, entry := range f.Cache {
		if err := gridv2.ValidateHostID(id); err != nil {
			return fmt.Errorf("%s: cache key %q must be a valid host_<12> ID (%v)", path, id, err)
		}
		if msg := validateCacheString("cache name", entry.Name); msg != "" {
			return fmt.Errorf("%s: cache[%s] %s", path, id, msg)
		}
		if msg := validateCacheString("cache instance_color", entry.InstanceColor); msg != "" {
			return fmt.Errorf("%s: cache[%s] %s", path, id, msg)
		}
	}
	return nil
}

// Marshal serializes f as a validated version-2 YAML document.
func Marshal(f File) ([]byte, error) {
	f.Version = StoreVersion
	if f.Hosts == nil {
		f.Hosts = []Host{}
	}
	if len(f.Cache) > 0 {
		cleaned := make(map[string]CacheEntry, len(f.Cache))
		for id, ce := range f.Cache {
			ce.Name = strings.TrimSpace(ce.Name)
			ce.InstanceColor = strings.TrimSpace(ce.InstanceColor)
			if !ce.Empty() {
				cleaned[id] = ce
			}
		}
		if len(cleaned) == 0 {
			f.Cache = nil
		} else {
			f.Cache = cleaned
		}
	} else {
		f.Cache = nil
	}
	if err := validateV2(FileName, f); err != nil {
		return nil, err
	}
	data, err := yaml.Marshal(f)
	if err != nil {
		return nil, fmt.Errorf("serializing hosts: %w", err)
	}
	return data, nil
}

// Save validates all entries, stamps Version=2, ensures the parent directory,
// and writes the file atomically via fsatomic.WriteFile. Refuses to silently
// overwrite when an unresolved LegacyDefaultName has not been reviewed/cleared.
func Save(path string, f File) error {
	if f.LegacyDefaultName != "" {
		return fmt.Errorf("%s: %w (%q — run 'grid hosts default --clear' or verify and set a default host before saving)", path, ErrLegacyDefaultReviewRequired, f.LegacyDefaultName)
	}
	data, err := Marshal(f)
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("creating %s: %w", dir, err)
	}
	if err := fsatomic.WriteFile(path, data, 0o644); err != nil {
		return fmt.Errorf("writing %s: %w", path, err)
	}
	return nil
}

// Update serializes a read-modify-save cycle under both a sidecar flock and the
// shared .wlock directory lock so concurrent Go CLI, daemon, and Electron
// writers see each other's latest state and never overwrite corrupt or
// unsupported files.
func Update(path string, fn func(*File) (bool, error)) (File, error) {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return File{}, fmt.Errorf("creating %s: %w", dir, err)
	}
	unlock, err := fsatomic.AcquireLock(path+".lock", lockWait, lockPoll)
	if err != nil {
		return File{}, err
	}
	defer unlock()

	unlockDir, err := fsatomic.AcquireDirLock(path+".wlock", lockWait, lockPoll, lockStale)
	if err != nil {
		return File{}, err
	}
	defer unlockDir()

	f, err := Load(path)
	if err != nil {
		return File{}, err
	}
	changed, err := fn(&f)
	if err != nil {
		return File{}, err
	}
	if !changed {
		return f, nil
	}
	if err := Save(path, f); err != nil {
		return File{}, err
	}
	return f, nil
}

// DisplayName returns the best available offline display label for h: the cached
// name when verified and cached, otherwise the short hostname derived from h.URL.
// Display names are strictly for presentation and never trusted for routing.
func (f File) DisplayName(h Host) string {
	if h.HostID != "" {
		if ce, ok := f.Cache[h.HostID]; ok && strings.TrimSpace(ce.Name) != "" {
			return strings.TrimSpace(ce.Name)
		}
	}
	if u, err := url.Parse(h.URL); err == nil && u.Hostname() != "" {
		return ShortHostLabel(u.Hostname())
	}
	return h.URL
}

// DisplayColor returns the cached instance_color for a verified host, or "".
func (f File) DisplayColor(h Host) string {
	if h.HostID == "" {
		return ""
	}
	if ce, ok := f.Cache[h.HostID]; ok {
		return strings.TrimSpace(ce.InstanceColor)
	}
	return ""
}

// SetCache updates or clears the optional display cache entry for hostID.
// When both Name and InstanceColor are empty, the cache entry is deleted so
// cleared values from the host are reflected immediately.
func (f *File) SetCache(hostID string, entry CacheEntry) {
	if hostID == "" {
		return
	}
	entry.Name = strings.TrimSpace(entry.Name)
	entry.InstanceColor = strings.TrimSpace(entry.InstanceColor)
	if entry.Empty() {
		if f.Cache != nil {
			delete(f.Cache, hostID)
			if len(f.Cache) == 0 {
				f.Cache = nil
			}
		}
		return
	}
	if f.Cache == nil {
		f.Cache = make(map[string]CacheEntry)
	}
	f.Cache[hostID] = entry
}

// FindByID returns the registered entry with the exact verified host_id, or nil.
func (f File) FindByID(hostID string) *Host {
	trimmed := strings.TrimSpace(hostID)
	if trimmed == "" {
		return nil
	}
	for i := range f.Hosts {
		if f.Hosts[i].HostID == trimmed {
			return &f.Hosts[i]
		}
	}
	return nil
}

// FindByURL returns the entry whose URL matches origin after remote origin
// normalization, or nil.
func (f File) FindByURL(origin string) *Host {
	norm, err := NormalizeRemoteOrigin(origin)
	if err != nil {
		norm, err = NormalizeOrigin(origin)
		if err != nil {
			return nil
		}
	}
	for i := range f.Hosts {
		if f.Hosts[i].URL == norm {
			return &f.Hosts[i]
		}
	}
	return nil
}

func hostShortLabelFromURL(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil {
		return ""
	}
	return ShortHostLabel(u.Hostname())
}

func (f File) matchesLabel(h Host, selector string) bool {
	if h.HostID != "" {
		if ce, ok := f.Cache[h.HostID]; ok && strings.TrimSpace(ce.Name) != "" {
			cached := strings.TrimSpace(ce.Name)
			if strings.EqualFold(cached, selector) {
				return true
			}
			if slug := sanitizeHostName(cached); slug != "" && strings.EqualFold(slug, selector) {
				return true
			}
		}
	}
	if short := hostShortLabelFromURL(h.URL); short != "" && strings.EqualFold(short, selector) {
		return true
	}
	return false
}

// ResolveVerified resolves a host_id, HTTPS/tsnet URL, or unambiguous CLI
// shorthand label to a single verified Host entry. Unverified entries,
// ambiguous labels (duplicate names), and unknown selectors fail closed.
func (f File) ResolveVerified(selector string) (*Host, error) {
	trimmed := strings.TrimSpace(selector)
	if trimmed == "" {
		return nil, fmt.Errorf("%w: empty selector", ErrHostNotFound)
	}
	if gridv2.ValidateHostID(trimmed) == nil {
		h := f.FindByID(trimmed)
		if h == nil {
			return nil, fmt.Errorf("%w: %s", ErrHostNotFound, trimmed)
		}
		return h, nil
	}
	if looksLikeOriginSelector(trimmed) {
		norm, err := NormalizeRemoteOrigin(trimmed)
		if err != nil {
			return nil, err
		}
		h := f.FindByURL(norm)
		if h == nil {
			return nil, fmt.Errorf("%w: %s", ErrHostNotFound, norm)
		}
		if !h.Verified() {
			return nil, fmt.Errorf("%w: %s has no verified host_id — run 'grid hosts check' first", ErrUnverifiedHost, h.URL)
		}
		return h, nil
	}

	var verifiedMatches []*Host
	var unverifiedMatches []*Host
	for i := range f.Hosts {
		h := &f.Hosts[i]
		if !f.matchesLabel(*h, trimmed) {
			continue
		}
		if h.Verified() {
			verifiedMatches = append(verifiedMatches, h)
		} else {
			unverifiedMatches = append(unverifiedMatches, h)
		}
	}

	if len(verifiedMatches) == 1 {
		return verifiedMatches[0], nil
	}
	if len(verifiedMatches) > 1 {
		matches := make([]AmbiguousHostMatch, 0, len(verifiedMatches))
		for _, m := range verifiedMatches {
			matches = append(matches, AmbiguousHostMatch{
				HostID: m.HostID,
				Name:   f.DisplayName(*m),
				URL:    m.URL,
			})
		}
		return nil, &AmbiguousHostError{Selector: trimmed, Matches: matches}
	}
	if len(unverifiedMatches) > 0 {
		return nil, fmt.Errorf("%w: %q (%s) has no verified host_id — verify with 'grid hosts check' or pass the full https:// URL", ErrUnverifiedHost, trimmed, unverifiedMatches[0].URL)
	}
	return nil, fmt.Errorf("%w: %s", ErrHostNotFound, trimmed)
}

// ResolveForManagement resolves a host_id, explicit URL (including unverified
// offline entries), or unambiguous verified label for administrative operations
// such as remove, check, and replace-identity.
func (f File) ResolveForManagement(selector string) (*Host, error) {
	trimmed := strings.TrimSpace(selector)
	if trimmed == "" {
		return nil, fmt.Errorf("%w: empty selector", ErrHostNotFound)
	}
	if gridv2.ValidateHostID(trimmed) == nil {
		h := f.FindByID(trimmed)
		if h == nil {
			return nil, fmt.Errorf("%w: %s", ErrHostNotFound, trimmed)
		}
		return h, nil
	}
	if looksLikeOriginSelector(trimmed) {
		norm, err := NormalizeRemoteOrigin(trimmed)
		if err != nil {
			return nil, err
		}
		h := f.FindByURL(norm)
		if h == nil {
			return nil, fmt.Errorf("%w: %s", ErrHostNotFound, norm)
		}
		return h, nil
	}
	return f.ResolveVerified(trimmed)
}

func looksLikeOriginSelector(s string) bool {
	if strings.Contains(s, "://") || strings.ContainsAny(s, "/?#") {
		return true
	}
	return IsTsnetOrigin("https://" + s)
}

// DefaultTarget returns the verified default Host when default_host is set,
// (nil, nil) when targeting local, ErrLegacyDefaultReviewRequired when a legacy
// v1 default_host has not yet been reviewed/verified, or ErrDanglingDefault
// when default_host does not match any registered host.
func (f File) DefaultTarget() (*Host, error) {
	if f.LegacyDefaultName != "" {
		return nil, fmt.Errorf("%w: legacy default_host %q requires verification — run 'grid hosts check' then 'grid hosts default <host>' or 'grid hosts default --clear'", ErrLegacyDefaultReviewRequired, f.LegacyDefaultName)
	}
	if f.DefaultHost == "" {
		return nil, nil
	}
	h := f.FindByID(f.DefaultHost)
	if h == nil {
		return nil, fmt.Errorf("%w: %s", ErrDanglingDefault, f.DefaultHost)
	}
	return h, nil
}

// ResolveLegacyDefault attempts to resolve an imported legacy v1 default_host
// name using verified host IDs keyed by normalized URL. Succeeds only when the
// legacy name maps unambiguously to a single imported direct HTTPS entry with
// a valid verified host_id.
func (f *File) ResolveLegacyDefault(verifiedByURL map[string]string) (string, error) {
	if f.LegacyDefaultName == "" {
		return f.DefaultHost, nil
	}
	var matches []string
	for i := range f.Hosts {
		h := &f.Hosts[i]
		if f.LegacyAliases[h.URL] == f.LegacyDefaultName {
			id := h.HostID
			if id == "" && verifiedByURL != nil {
				id = verifiedByURL[h.URL]
			}
			if id != "" && gridv2.ValidateHostID(id) == nil {
				h.HostID = id
				matches = append(matches, id)
			}
		}
	}
	if len(matches) != 1 {
		return "", fmt.Errorf("%w: legacy default_host %q could not be resolved unambiguously", ErrLegacyDefaultReviewRequired, f.LegacyDefaultName)
	}
	f.DefaultHost = matches[0]
	f.LegacyDefaultName = ""
	return matches[0], nil
}

// RemoveByID drops the entry with hostID, clearing default_host if it targeted
// hostID and pruning its cache entry.
func (f File) RemoveByID(hostID string) (File, bool) {
	out := File{
		Version:     StoreVersion,
		DefaultHost: f.DefaultHost,
		Hosts:       make([]Host, 0, len(f.Hosts)),
	}
	if len(f.Cache) > 0 {
		out.Cache = make(map[string]CacheEntry, len(f.Cache))
		for k, v := range f.Cache {
			out.Cache[k] = v
		}
	}
	removed := false
	for _, h := range f.Hosts {
		if h.HostID != "" && h.HostID == hostID {
			removed = true
			if out.DefaultHost == hostID {
				out.DefaultHost = ""
			}
			if out.Cache != nil {
				delete(out.Cache, hostID)
			}
			continue
		}
		out.Hosts = append(out.Hosts, h)
	}
	if len(out.Cache) == 0 {
		out.Cache = nil
	}
	return out, removed
}

// RemoveByURL drops the entry matching rawURL, clearing default_host if it
// targeted that entry's host_id and pruning its cache entry.
func (f File) RemoveByURL(rawURL string) (File, bool) {
	norm, err := NormalizeRemoteOrigin(rawURL)
	if err != nil {
		return f, false
	}
	out := File{
		Version:     StoreVersion,
		DefaultHost: f.DefaultHost,
		Hosts:       make([]Host, 0, len(f.Hosts)),
	}
	if len(f.Cache) > 0 {
		out.Cache = make(map[string]CacheEntry, len(f.Cache))
		for k, v := range f.Cache {
			out.Cache[k] = v
		}
	}
	removed := false
	for _, h := range f.Hosts {
		if h.URL == norm {
			removed = true
			if h.HostID != "" {
				if out.DefaultHost == h.HostID {
					out.DefaultHost = ""
				}
				if out.Cache != nil {
					delete(out.Cache, h.HostID)
				}
			}
			continue
		}
		out.Hosts = append(out.Hosts, h)
	}
	if len(out.Cache) == 0 {
		out.Cache = nil
	}
	return out, removed
}

// AddOffline atomically registers rawURL without a host_id (unverified).
// Idempotent if rawURL is already registered.
func AddOffline(path, rawURL string) (Host, bool, error) {
	norm, err := NormalizeRemoteOrigin(rawURL)
	if err != nil {
		return Host{}, false, err
	}
	var (
		saved    Host
		existing bool
	)
	_, err = Update(path, func(f *File) (bool, error) {
		if match := f.FindByURL(norm); match != nil {
			saved = *match
			existing = true
			return false, nil
		}
		entry := Host{URL: norm}
		f.Hosts = append(f.Hosts, entry)
		saved = entry
		return true, nil
	})
	if err != nil {
		return Host{}, false, err
	}
	return saved, existing, nil
}

// UpsertVerified atomically registers or verifies rawURL with hostID and
// refreshes cache[hostID]. Rejects identity mismatches (existing entry at
// rawURL has a different non-empty host_id) and host_id collisions (another
// URL already owns hostID).
func UpsertVerified(path, rawURL, hostID string, cache CacheEntry) (Host, bool, error) {
	norm, err := NormalizeRemoteOrigin(rawURL)
	if err != nil {
		return Host{}, false, err
	}
	if err := gridv2.ValidateHostID(hostID); err != nil {
		return Host{}, false, fmt.Errorf("%w: %v", ErrMissingHostID, err)
	}
	var (
		saved    Host
		existing bool
	)
	_, err = Update(path, func(f *File) (bool, error) {
		byURL := f.FindByURL(norm)
		byID := f.FindByID(hostID)

		if byURL != nil {
			if byURL.HostID != "" && byURL.HostID != hostID {
				return false, &IdentityMismatchError{
					URL:            norm,
					ExpectedHostID: byURL.HostID,
					ActualHostID:   hostID,
				}
			}
			if byID != nil && byID.URL != byURL.URL {
				return false, fmt.Errorf("%w: %s is already registered at %s", ErrHostIDCollision, hostID, byID.URL)
			}
			existing = byURL.HostID == hostID
			changed := false
			if byURL.HostID == "" {
				byURL.HostID = hostID
				changed = true
			}
			prevCache := f.Cache[hostID]
			f.SetCache(hostID, cache)
			if f.Cache[hostID] != prevCache {
				changed = true
			}
			saved = *byURL
			return changed, nil
		}

		if byID != nil {
			return false, fmt.Errorf("%w: %s is already registered at %s (use explicit URL update to change its address)", ErrHostIDCollision, hostID, byID.URL)
		}

		entry := Host{URL: norm, HostID: hostID}
		f.Hosts = append(f.Hosts, entry)
		f.SetCache(hostID, cache)
		saved = entry
		return true, nil
	})
	if err != nil {
		return Host{}, false, err
	}
	return saved, existing, nil
}

// ReplaceIdentity explicitly confirms replacing the verified host_id at rawURL
// with newHostID. If default_host pointed to the replaced host_id, default_host
// is cleared so CLI commands are never silently retargeted to a different host.
func ReplaceIdentity(path, rawURL, newHostID string, cache CacheEntry) (Host, bool, error) {
	norm, err := NormalizeRemoteOrigin(rawURL)
	if err != nil {
		return Host{}, false, err
	}
	if err := gridv2.ValidateHostID(newHostID); err != nil {
		return Host{}, false, fmt.Errorf("%w: %v", ErrMissingHostID, err)
	}
	var (
		updated        Host
		clearedDefault bool
	)
	_, err = Update(path, func(f *File) (bool, error) {
		target := f.FindByURL(norm)
		if target == nil {
			return false, fmt.Errorf("%w: %s", ErrHostNotFound, norm)
		}
		if other := f.FindByID(newHostID); other != nil && other.URL != target.URL {
			return false, fmt.Errorf("%w: %s is already registered at %s", ErrHostIDCollision, newHostID, other.URL)
		}
		oldID := target.HostID
		target.HostID = newHostID
		if oldID != "" && oldID != newHostID {
			if f.DefaultHost == oldID {
				f.DefaultHost = ""
				clearedDefault = true
			}
			if f.Cache != nil {
				delete(f.Cache, oldID)
			}
		}
		f.SetCache(newHostID, cache)
		updated = *target
		return true, nil
	})
	if err != nil {
		return Host{}, false, err
	}
	return updated, clearedDefault, nil
}

// SetDefaultHost atomically sets default_host to hostID under the shared lock.
// Requires a valid verified host_<12> ID registered in hosts.yaml.
func SetDefaultHost(path, hostID string) (File, error) {
	if err := gridv2.ValidateHostID(hostID); err != nil {
		return File{}, fmt.Errorf("default_host must be a verified host_<12> ID (%v)", err)
	}
	return Update(path, func(f *File) (bool, error) {
		if f.FindByID(hostID) == nil {
			return false, fmt.Errorf("%w: %s", ErrHostNotFound, hostID)
		}
		changed := f.DefaultHost != hostID || f.LegacyDefaultName != ""
		f.DefaultHost = hostID
		f.LegacyDefaultName = ""
		return changed, nil
	})
}

// ClearDefaultHost atomically clears default_host (and any unresolved legacy
// v1 default_host) under the shared lock. Idempotent when already unset.
func ClearDefaultHost(path string) (File, bool, error) {
	wasSet := false
	f, err := Update(path, func(f *File) (bool, error) {
		if f.DefaultHost == "" && f.LegacyDefaultName == "" {
			return false, nil
		}
		wasSet = true
		f.DefaultHost = ""
		f.LegacyDefaultName = ""
		return true, nil
	})
	return f, wasSet, err
}

// UpdateURLByID atomically updates the verified host's URL in place under the
// shared lock, preserving host_id, default_host, and entry order. Rejects
// non-HTTPS/loopback URLs, missing host_id, and URL collisions with other entries.
// Callers MUST verify via /api/health that newOrigin reports the same hostID
// before calling UpdateURLByID.
func UpdateURLByID(path, hostID, newOrigin string, cache *CacheEntry) (Host, error) {
	if err := gridv2.ValidateHostID(hostID); err != nil {
		return Host{}, fmt.Errorf("%w: %v", ErrUnverifiedHost, err)
	}
	normNew, err := NormalizeRemoteOrigin(newOrigin)
	if err != nil {
		return Host{}, err
	}

	var updated Host
	_, err = Update(path, func(f *File) (bool, error) {
		idx := -1
		for i := range f.Hosts {
			if f.Hosts[i].HostID == hostID {
				idx = i
				break
			}
		}
		if idx < 0 {
			return false, fmt.Errorf("%w: %s", ErrHostNotFound, hostID)
		}
		for i, other := range f.Hosts {
			if i == idx {
				continue
			}
			if other.URL == normNew {
				return false, fmt.Errorf("%w: %s is already registered", ErrURLCollision, normNew)
			}
		}
		changed := f.Hosts[idx].URL != normNew
		f.Hosts[idx].URL = normNew
		if cache != nil {
			prev := f.Cache[hostID]
			f.SetCache(hostID, *cache)
			if f.Cache[hostID] != prev {
				changed = true
			}
		}
		updated = f.Hosts[idx]
		return changed, nil
	})
	if err != nil {
		return Host{}, err
	}
	return updated, nil
}

// RefreshCache atomically updates cache[hostID] (including clearing values
// when Name/InstanceColor are empty) if hostID is still registered.
func RefreshCache(path, hostID string, entry CacheEntry) (bool, error) {
	if err := gridv2.ValidateHostID(hostID); err != nil {
		return false, err
	}
	updated := false
	_, err := Update(path, func(f *File) (bool, error) {
		if f.FindByID(hostID) == nil {
			return false, nil
		}
		prev := f.Cache[hostID]
		f.SetCache(hostID, entry)
		if f.Cache[hostID] == prev {
			return false, nil
		}
		updated = true
		return true, nil
	})
	return updated, err
}
