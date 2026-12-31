package gridv2

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"
	"unicode"
)

var (
	// ErrInvalidOrigin indicates an origin is not a valid registered HTTPS FQDN origin.
	ErrInvalidOrigin = errors.New("gridv2: invalid canonical HTTPS FQDN origin")
	// ErrInvalidTabURL indicates a URL is not a canonical https://<fqdn>[:port]/tab_<12> address.
	ErrInvalidTabURL = errors.New("gridv2: invalid canonical tab URL")
)

// TabAddress is the server-formatted address for a Tab.
// When the host has a registered HTTPS FQDN origin, CanonicalURL is populated
// as "https://<fqdn>[:port]/<tab_id>". Without a registered origin, only TabID
// is exposed (CanonicalURL is empty and omitted in JSON).
type TabAddress struct {
	TabID        string `json:"tab_id"`
	CanonicalURL string `json:"canonical_url,omitempty"`
}

// Display returns CanonicalURL when present, falling back to TabID alone when
// no registered HTTPS FQDN origin exists.
func (a TabAddress) Display() string {
	if a.CanonicalURL != "" {
		return a.CanonicalURL
	}
	return a.TabID
}

// IsCanonicalTabPath reports whether path matches the exact single-segment
// Tab route ^/tab_[0123456789abcdefghjkmnpqrstvwxyz]{12}$.
// SHL-187 owns browser/app navigation handling for this route.
func IsCanonicalTabPath(path string) bool {
	if len(path) != 1+len(PrefixTab)+PublicIDBodyLen || path[0] != '/' {
		return false
	}
	return ValidateTabID(path[1:]) == nil
}

// ValidateHTTPSFQDNOrigin validates and normalizes a registered host HTTPS FQDN
// origin for canonical Tab links:
//   - Scheme must be strictly "https" (case-insensitive on input, normalized lowercase).
//   - Hostname must be a valid DNS FQDN: >= 2 dot-separated RFC 1123 labels,
//     total length <= 253, no trailing/leading dot, no IPv4/IPv6 literals,
//     no single-label short names or local aliases, non-numeric final TLD label.
//   - Optional port in 1..65535 without leading zeros; default :443 is omitted.
//   - No userinfo, path, query, fragment, whitespace, or control characters.
func ValidateHTTPSFQDNOrigin(raw string) (string, error) {
	if raw == "" {
		return "", fmt.Errorf("%w: origin is empty", ErrInvalidOrigin)
	}
	if raw != strings.TrimSpace(raw) {
		return "", fmt.Errorf("%w: origin %q must not have leading or trailing whitespace", ErrInvalidOrigin, raw)
	}
	for _, r := range raw {
		if unicode.IsSpace(r) || unicode.IsControl(r) || r > 0x7e {
			return "", fmt.Errorf("%w: origin %q contains forbidden characters", ErrInvalidOrigin, raw)
		}
	}
	if strings.ContainsAny(raw, "?#") {
		return "", fmt.Errorf("%w: origin %q must not contain query or fragment", ErrInvalidOrigin, raw)
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrInvalidOrigin, err)
	}
	if !strings.EqualFold(u.Scheme, "https") {
		return "", fmt.Errorf("%w: scheme must be https, got %q", ErrInvalidOrigin, u.Scheme)
	}
	if u.User != nil {
		return "", fmt.Errorf("%w: origin must not contain credentials", ErrInvalidOrigin)
	}
	if u.Path != "" || u.RawPath != "" || u.RawQuery != "" || u.Fragment != "" {
		return "", fmt.Errorf("%w: origin %q must not contain a path prefix, query, or fragment", ErrInvalidOrigin, raw)
	}
	if u.Host == "" {
		return "", fmt.Errorf("%w: missing hostname", ErrInvalidOrigin)
	}

	host := strings.ToLower(u.Hostname())
	port := u.Port()
	// Reject explicit empty port like "https://grid.example.org:" or IPv6 brackets.
	if strings.Contains(u.Host, "[") || strings.Contains(u.Host, "]") {
		return "", fmt.Errorf("%w: IP literals are not valid FQDNs", ErrInvalidOrigin)
	}
	if strings.HasSuffix(u.Host, ":") {
		return "", fmt.Errorf("%w: empty port in %q", ErrInvalidOrigin, raw)
	}

	if err := validateFQDN(host); err != nil {
		return "", fmt.Errorf("%w: %v", ErrInvalidOrigin, err)
	}

	if port != "" {
		if len(port) > 1 && port[0] == '0' {
			return "", fmt.Errorf("%w: port %q must not have leading zeros", ErrInvalidOrigin, port)
		}
		p, err := strconv.Atoi(port)
		if err != nil || p < 1 || p > 65535 {
			return "", fmt.Errorf("%w: invalid port %q", ErrInvalidOrigin, port)
		}
		if p == 443 {
			port = ""
		}
	}

	if port != "" {
		return "https://" + host + ":" + port, nil
	}
	return "https://" + host, nil
}

func validateFQDN(host string) error {
	if host == "" || len(host) > 253 {
		return fmt.Errorf("hostname %q length must be 1..253", host)
	}
	if net.ParseIP(host) != nil {
		return fmt.Errorf("IP literal %q is not an FQDN", host)
	}
	if strings.HasPrefix(host, ".") || strings.HasSuffix(host, ".") {
		return fmt.Errorf("hostname %q must not have leading or trailing dots", host)
	}
	labels := strings.Split(host, ".")
	if len(labels) < 2 {
		return fmt.Errorf("hostname %q must be a fully qualified domain name (at least two labels)", host)
	}
	for _, label := range labels {
		if len(label) < 1 || len(label) > 63 {
			return fmt.Errorf("invalid DNS label %q in %q", label, host)
		}
		if label[0] == '-' || label[len(label)-1] == '-' {
			return fmt.Errorf("DNS label %q must not start or end with hyphen", label)
		}
		for i := 0; i < len(label); i++ {
			c := label[i]
			if !((c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '-') {
				return fmt.Errorf("invalid character %q in DNS label %q", c, label)
			}
		}
	}
	tld := labels[len(labels)-1]
	allDigits := true
	for i := 0; i < len(tld); i++ {
		if tld[i] < '0' || tld[i] > '9' {
			allDigits = false
			break
		}
	}
	if allDigits {
		return fmt.Errorf("top-level label %q must not be all-numeric", tld)
	}
	return nil
}

// FormatTabAddress is the single shared canonical Tab address formatter.
// The server formats and returns TabAddress to clients:
//   - With a valid registered HTTPS FQDN origin: "https://<fqdn>[:port]/tab_<12>"
//     (omitting default :443, with no extra path prefix, short names, aliases, or relay).
//   - Without an origin (registeredHTTPSOrigin == ""): returns TabAddress with
//     TabID only and empty CanonicalURL.
func FormatTabAddress(registeredHTTPSOrigin, tabID string) (TabAddress, error) {
	if err := ValidateTabID(tabID); err != nil {
		return TabAddress{}, err
	}
	if registeredHTTPSOrigin == "" {
		return TabAddress{TabID: tabID}, nil
	}
	normOrigin, err := ValidateHTTPSFQDNOrigin(registeredHTTPSOrigin)
	if err != nil {
		return TabAddress{}, err
	}
	return TabAddress{
		TabID:        tabID,
		CanonicalURL: normOrigin + "/" + tabID,
	}, nil
}

// ParseCanonicalTabURL strictly parses a canonical Tab URL of the exact form
// https://<fqdn>[:port]/tab_<12> (normalized lowercase origin, no default :443,
// no extra path prefix, no trailing slash, no query, no fragment, no userinfo).
func ParseCanonicalTabURL(rawURL string) (origin string, tabID string, err error) {
	if rawURL == "" {
		return "", "", fmt.Errorf("%w: URL is empty", ErrInvalidTabURL)
	}
	if rawURL != strings.TrimSpace(rawURL) {
		return "", "", fmt.Errorf("%w: URL must not have leading or trailing whitespace", ErrInvalidTabURL)
	}
	for _, r := range rawURL {
		if unicode.IsSpace(r) || unicode.IsControl(r) || r > 0x7e {
			return "", "", fmt.Errorf("%w: URL contains forbidden characters", ErrInvalidTabURL)
		}
	}
	if strings.ContainsAny(rawURL, "?#") {
		return "", "", fmt.Errorf("%w: URL must not contain query or fragment", ErrInvalidTabURL)
	}
	u, perr := url.Parse(rawURL)
	if perr != nil {
		return "", "", fmt.Errorf("%w: %v", ErrInvalidTabURL, perr)
	}
	if u.Scheme != "https" {
		return "", "", fmt.Errorf("%w: scheme must be lowercase https", ErrInvalidTabURL)
	}
	if u.User != nil {
		return "", "", fmt.Errorf("%w: URL must not contain credentials", ErrInvalidTabURL)
	}
	if u.RawPath != "" || u.RawQuery != "" || u.Fragment != "" {
		return "", "", fmt.Errorf("%w: URL must not contain encoded path, query, or fragment", ErrInvalidTabURL)
	}
	if !IsCanonicalTabPath(u.Path) {
		return "", "", fmt.Errorf("%w: path %q must be /tab_<12 crockford chars>", ErrInvalidTabURL, u.Path)
	}
	candidateOrigin := "https://" + u.Host
	normOrigin, oerr := ValidateHTTPSFQDNOrigin(candidateOrigin)
	if oerr != nil {
		return "", "", fmt.Errorf("%w: %v", ErrInvalidTabURL, oerr)
	}
	if candidateOrigin != normOrigin {
		return "", "", fmt.Errorf("%w: origin %q is not in canonical form %q", ErrInvalidTabURL, candidateOrigin, normOrigin)
	}
	id := u.Path[1:]
	if rawURL != normOrigin+"/"+id {
		return "", "", fmt.Errorf("%w: URL %q is not in canonical form %q", ErrInvalidTabURL, rawURL, normOrigin+"/"+id)
	}
	return normOrigin, id, nil
}
