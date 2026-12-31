package gridv2

import (
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
	"sync"
	"time"
)

const (
	// Public ID prefixes (12 uniform random lowercase Crockford Base32 chars).
	PrefixHost = "host_"
	PrefixPage = "pg_"
	PrefixTab  = "tab_"

	// Internal layout-only Pane ID prefix (26-char canonical uppercase Crockford Base32 ULID).
	// Pane IDs are strictly internal to Page layout trees and are never public addresses.
	PrefixPane = "pane_"

	// Operation ID prefix for idempotent mutation keys.
	PrefixOp = "op_"

	// CrockfordLowerAlphabet is the 32-character lowercase Crockford Base32
	// alphabet used for public ID suffixes (excludes i, l, o, u).
	CrockfordLowerAlphabet = "0123456789abcdefghjkmnpqrstvwxyz"

	// PublicIDBodyLen is the exact suffix length (60 random bits) of host_, pg_, and tab_ IDs.
	PublicIDBodyLen = 12

	ulidUpperAlphabet = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"
	ulidEncodedLen    = 26
)

var (
	// ErrInvalidID indicates a public or internal identifier failed validation.
	ErrInvalidID = errors.New("gridv2: invalid id")
	// ErrInvalidOpID indicates an idempotency operation identifier failed validation.
	ErrInvalidOpID = errors.New("gridv2: invalid op_id")
	// ErrInvalidTag indicates a Tab tag token failed validation.
	ErrInvalidTag = errors.New("gridv2: invalid tag")

	opIDPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,127}$`)
	tagPattern  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,63}$`)
)

// PublicIDKind identifies the closed set of public entity ID classes.
type PublicIDKind string

const (
	PublicIDHost PublicIDKind = "host"
	PublicIDPage PublicIDKind = "page"
	PublicIDTab  PublicIDKind = "tab"
)

// Prefix returns the wire prefix for a PublicIDKind.
func (k PublicIDKind) Prefix() (string, error) {
	//exhaustive:enforce
	switch k {
	case PublicIDHost:
		return PrefixHost, nil
	case PublicIDPage:
		return PrefixPage, nil
	case PublicIDTab:
		return PrefixTab, nil
	}
	return "", fmt.Errorf("%w: unknown public id kind %q", ErrInvalidID, string(k))
}

// String returns the canonical wire string.
func (k PublicIDKind) String() string {
	//exhaustive:enforce
	switch k {
	case PublicIDHost:
		return "host"
	case PublicIDPage:
		return "page"
	case PublicIDTab:
		return "tab"
	}
	return string(k)
}

// ParsePublicIDKind parses a canonical PublicIDKind string.
func ParsePublicIDKind(s string) (PublicIDKind, error) {
	switch s {
	case string(PublicIDHost):
		return PublicIDHost, nil
	case string(PublicIDPage):
		return PublicIDPage, nil
	case string(PublicIDTab):
		return PublicIDTab, nil
	default:
		return "", fmt.Errorf("%w: unknown public id kind %q", ErrInvalidEnum, s)
	}
}

var crockfordLowerDecode = func() [256]int8 {
	var t [256]int8
	for i := range t {
		t[i] = -1
	}
	for i := 0; i < len(CrockfordLowerAlphabet); i++ {
		t[CrockfordLowerAlphabet[i]] = int8(i)
	}
	return t
}()

var crockfordUpperDecode = func() [256]int8 {
	var t [256]int8
	for i := range t {
		t[i] = -1
	}
	for i := 0; i < len(ulidUpperAlphabet); i++ {
		t[ulidUpperAlphabet[i]] = int8(i)
	}
	return t
}()

func hasUnsafePathOrControl(s string) bool {
	if strings.Contains(s, "..") || strings.ContainsAny(s, "/\\\x00") {
		return true
	}
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] == 0x7f {
			return true
		}
	}
	return false
}

// NewPublicIDWithReader generates a uniform random public ID for kind using
// entropy from r. Because len(CrockfordLowerAlphabet) == 32 divides 256 evenly,
// masking each byte with 0x1f yields an exact uniform distribution over all 32^12
// (2^60) values with zero modulo bias.
func NewPublicIDWithReader(kind PublicIDKind, r io.Reader) (string, error) {
	prefix, err := kind.Prefix()
	if err != nil {
		return "", err
	}
	if r == nil {
		r = rand.Reader
	}
	var raw [PublicIDBodyLen]byte
	if _, err := io.ReadFull(r, raw[:]); err != nil {
		return "", fmt.Errorf("gridv2: generate %s id: %w", kind, err)
	}
	var out [PublicIDBodyLen]byte
	for i, b := range raw {
		out[i] = CrockfordLowerAlphabet[b&0x1f]
	}
	return prefix + string(out[:]), nil
}

// NewPublicID generates a cryptographically uniform random public ID for kind.
func NewPublicID(kind PublicIDKind) (string, error) {
	return NewPublicIDWithReader(kind, rand.Reader)
}

// NewHostID generates a cryptographically uniform random host_<12> identifier.
func NewHostID() (string, error) { return NewPublicID(PublicIDHost) }

// NewPageID generates a cryptographically uniform random pg_<12> identifier.
func NewPageID() (string, error) { return NewPublicID(PublicIDPage) }

// NewTabID generates a cryptographically uniform random tab_<12> identifier.
func NewTabID() (string, error) { return NewPublicID(PublicIDTab) }

// ValidatePublicID verifies that id starts with kind's prefix followed by
// exactly 12 characters strictly in CrockfordLowerAlphabet.
func ValidatePublicID(kind PublicIDKind, id string) error {
	prefix, err := kind.Prefix()
	if err != nil {
		return err
	}
	if hasUnsafePathOrControl(id) {
		return fmt.Errorf("%w: forbidden characters in %q", ErrInvalidID, id)
	}
	if !strings.HasPrefix(id, prefix) {
		return fmt.Errorf("%w: %q missing prefix %q", ErrInvalidID, id, prefix)
	}
	body := id[len(prefix):]
	if len(body) != PublicIDBodyLen {
		return fmt.Errorf("%w: %q body length %d != %d", ErrInvalidID, id, len(body), PublicIDBodyLen)
	}
	for i := 0; i < len(body); i++ {
		if crockfordLowerDecode[body[i]] < 0 {
			return fmt.Errorf("%w: invalid lowercase Crockford Base32 character %q in %q", ErrInvalidID, body[i], id)
		}
	}
	return nil
}

// ValidateHostID validates a host_<12> public host Workspace identifier.
func ValidateHostID(id string) error { return ValidatePublicID(PublicIDHost, id) }

// ValidatePageID validates a pg_<12> public Page identifier.
func ValidatePageID(id string) error { return ValidatePublicID(PublicIDPage, id) }

// ValidateTabID validates a tab_<12> public Tab identifier.
func ValidateTabID(id string) error { return ValidatePublicID(PublicIDTab, id) }

// ulidGen generates monotonic canonical ULIDs for internal layout-only Pane IDs
// and default operation IDs.
type ulidGen struct {
	mu     sync.Mutex
	lastMs uint64
	lastR  [10]byte
}

var defaultULIDGen ulidGen

func (g *ulidGen) next(now time.Time) (string, error) {
	ms := uint64(now.UnixMilli())

	g.mu.Lock()
	defer g.mu.Unlock()

	var ent [10]byte
	if ms == g.lastMs {
		ent = g.lastR
		carry := true
		for i := len(ent) - 1; i >= 0 && carry; i-- {
			ent[i]++
			carry = ent[i] == 0
		}
		if carry {
			ms++
			if _, err := io.ReadFull(rand.Reader, ent[:]); err != nil {
				return "", fmt.Errorf("gridv2: generate ulid entropy: %w", err)
			}
		}
	} else {
		if ms < g.lastMs {
			ms = g.lastMs
		}
		if _, err := io.ReadFull(rand.Reader, ent[:]); err != nil {
			return "", fmt.Errorf("gridv2: generate ulid entropy: %w", err)
		}
	}
	g.lastMs = ms
	g.lastR = ent

	var raw [16]byte
	raw[0] = byte(ms >> 40)
	raw[1] = byte(ms >> 32)
	raw[2] = byte(ms >> 24)
	raw[3] = byte(ms >> 16)
	raw[4] = byte(ms >> 8)
	raw[5] = byte(ms)
	copy(raw[6:], ent[:])

	return encodeULID(raw), nil
}

func encodeULID(b [16]byte) string {
	var dst [ulidEncodedLen]byte
	dst[0] = ulidUpperAlphabet[(b[0]&224)>>5]
	dst[1] = ulidUpperAlphabet[b[0]&31]
	dst[2] = ulidUpperAlphabet[(b[1]&248)>>3]
	dst[3] = ulidUpperAlphabet[((b[1]&7)<<2)|((b[2]&192)>>6)]
	dst[4] = ulidUpperAlphabet[(b[2]&62)>>1]
	dst[5] = ulidUpperAlphabet[((b[2]&1)<<4)|((b[3]&240)>>4)]
	dst[6] = ulidUpperAlphabet[((b[3]&15)<<1)|((b[4]&128)>>7)]
	dst[7] = ulidUpperAlphabet[(b[4]&124)>>2]
	dst[8] = ulidUpperAlphabet[((b[4]&3)<<3)|((b[5]&224)>>5)]
	dst[9] = ulidUpperAlphabet[b[5]&31]

	dst[10] = ulidUpperAlphabet[(b[6]&248)>>3]
	dst[11] = ulidUpperAlphabet[((b[6]&7)<<2)|((b[7]&192)>>6)]
	dst[12] = ulidUpperAlphabet[(b[7]&62)>>1]
	dst[13] = ulidUpperAlphabet[((b[7]&1)<<4)|((b[8]&240)>>4)]
	dst[14] = ulidUpperAlphabet[((b[8]&15)<<1)|((b[9]&128)>>7)]
	dst[15] = ulidUpperAlphabet[(b[9]&124)>>2]
	dst[16] = ulidUpperAlphabet[((b[9]&3)<<3)|((b[10]&224)>>5)]
	dst[17] = ulidUpperAlphabet[b[10]&31]
	dst[18] = ulidUpperAlphabet[(b[11]&248)>>3]
	dst[19] = ulidUpperAlphabet[((b[11]&7)<<2)|((b[12]&192)>>6)]
	dst[20] = ulidUpperAlphabet[(b[12]&62)>>1]
	dst[21] = ulidUpperAlphabet[((b[12]&1)<<4)|((b[13]&240)>>4)]
	dst[22] = ulidUpperAlphabet[((b[13]&15)<<1)|((b[14]&128)>>7)]
	dst[23] = ulidUpperAlphabet[(b[14]&124)>>2]
	dst[24] = ulidUpperAlphabet[((b[14]&3)<<3)|((b[15]&224)>>5)]
	dst[25] = ulidUpperAlphabet[b[15]&31]
	return string(dst[:])
}

// NewPaneID generates an internal layout-only pane_<ULID> identifier.
// Pane IDs are never exposed as public user/agent/CLI/MCP addresses.
func NewPaneID() (string, error) {
	u, err := defaultULIDGen.next(time.Now())
	if err != nil {
		return "", err
	}
	return PrefixPane + u, nil
}

// NewOpID generates a prefixed monotonic ULID for an idempotent mutation op_id.
func NewOpID() (string, error) {
	u, err := defaultULIDGen.next(time.Now())
	if err != nil {
		return "", err
	}
	return PrefixOp + u, nil
}

// ValidatePaneID validates an internal layout-only pane_<ULID> identifier.
func ValidatePaneID(id string) error {
	if hasUnsafePathOrControl(id) {
		return fmt.Errorf("%w: forbidden characters in %q", ErrInvalidID, id)
	}
	if !strings.HasPrefix(id, PrefixPane) {
		return fmt.Errorf("%w: %q missing prefix %q", ErrInvalidID, id, PrefixPane)
	}
	body := id[len(PrefixPane):]
	if len(body) != ulidEncodedLen {
		return fmt.Errorf("%w: %q body length %d != %d", ErrInvalidID, id, len(body), ulidEncodedLen)
	}
	for i := 0; i < len(body); i++ {
		if crockfordUpperDecode[body[i]] < 0 {
			return fmt.Errorf("%w: invalid ULID Crockford Base32 character %q in %q", ErrInvalidID, body[i], id)
		}
	}
	if crockfordUpperDecode[body[0]] > 7 {
		return fmt.Errorf("%w: ULID timestamp overflow in %q", ErrInvalidID, id)
	}
	return nil
}

// ValidateOpID validates an idempotent mutation op_id token.
func ValidateOpID(opID string) error {
	if hasUnsafePathOrControl(opID) {
		return fmt.Errorf("%w: forbidden characters in %q", ErrInvalidOpID, opID)
	}
	if !opIDPattern.MatchString(opID) {
		return fmt.Errorf("%w: %q must match ^[A-Za-z0-9][A-Za-z0-9._:-]{0,127}$", ErrInvalidOpID, opID)
	}
	return nil
}

// ValidateTag validates a safe Tab tag token.
func ValidateTag(tag string) error {
	if hasUnsafePathOrControl(tag) {
		return fmt.Errorf("%w: forbidden characters in %q", ErrInvalidTag, tag)
	}
	if !tagPattern.MatchString(tag) {
		return fmt.Errorf("%w: %q must match ^[A-Za-z0-9][A-Za-z0-9._:-]{0,63}$", ErrInvalidTag, tag)
	}
	return nil
}
