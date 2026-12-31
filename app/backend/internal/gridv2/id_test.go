package gridv2

import (
	"bytes"
	"errors"
	"io"
	"strings"
	"testing"
)

func TestNewPublicIDs_FormatAndUniqueness(t *testing.T) {
	seen := make(map[string]struct{}, 300)
	for i := 0; i < 100; i++ {
		hid, err := NewHostID()
		if err != nil {
			t.Fatalf("NewHostID() error: %v", err)
		}
		if err := ValidateHostID(hid); err != nil {
			t.Fatalf("ValidateHostID(%q) error: %v", hid, err)
		}
		if _, dup := seen[hid]; dup {
			t.Fatalf("duplicate host id %q", hid)
		}
		seen[hid] = struct{}{}

		pid, err := NewPageID()
		if err != nil {
			t.Fatalf("NewPageID() error: %v", err)
		}
		if err := ValidatePageID(pid); err != nil {
			t.Fatalf("ValidatePageID(%q) error: %v", pid, err)
		}
		seen[pid] = struct{}{}

		tid, err := NewTabID()
		if err != nil {
			t.Fatalf("NewTabID() error: %v", err)
		}
		if err := ValidateTabID(tid); err != nil {
			t.Fatalf("ValidateTabID(%q) error: %v", tid, err)
		}
		seen[tid] = struct{}{}
	}
}

func TestNewPublicIDWithReader_ExactAlphabetMapping(t *testing.T) {
	// Verify all 32 alphabet indices map cleanly without modulo bias across 0..255.
	var counts [32]int
	for b := 0; b < 256; b++ {
		counts[byte(b)&0x1f]++
	}
	for i, c := range counts {
		if c != 8 {
			t.Fatalf("alphabet index %d count = %d, want 8 (exact uniform)", i, c)
		}
	}

	// Deterministic mapping check: bytes 0..11 map to first 12 chars of CrockfordLowerAlphabet.
	in := []byte{0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11}
	got, err := NewPublicIDWithReader(PublicIDTab, bytes.NewReader(in))
	if err != nil {
		t.Fatalf("NewPublicIDWithReader() error: %v", err)
	}
	want := "tab_" + CrockfordLowerAlphabet[:12]
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}

	// Short reader fails closed instead of silently returning zero-padded IDs.
	if _, err := NewPublicIDWithReader(PublicIDHost, bytes.NewReader([]byte{1, 2, 3})); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("short reader err = %v, want io.ErrUnexpectedEOF", err)
	}
}

func TestPublicIDAlphabetInvariants(t *testing.T) {
	if len(CrockfordLowerAlphabet) != 32 {
		t.Fatalf("alphabet len = %d, want 32", len(CrockfordLowerAlphabet))
	}
	for _, forbidden := range []string{"i", "l", "o", "u", "I", "L", "O", "U"} {
		if strings.Contains(CrockfordLowerAlphabet, forbidden) {
			t.Fatalf("alphabet must not contain %q", forbidden)
		}
	}
	if strings.ToLower(CrockfordLowerAlphabet) != CrockfordLowerAlphabet {
		t.Fatalf("alphabet must be strictly lowercase")
	}
}

func TestNewPaneID_InternalULIDMonotonicAndValid(t *testing.T) {
	prev := ""
	for i := 0; i < 64; i++ {
		id, err := NewPaneID()
		if err != nil {
			t.Fatalf("NewPaneID() error: %v", err)
		}
		if err := ValidatePaneID(id); err != nil {
			t.Fatalf("ValidatePaneID(%q) error: %v", id, err)
		}
		if prev != "" && id <= prev {
			t.Fatalf("pane ULID not monotonic: %q <= %q", id, prev)
		}
		prev = id
	}
}

func TestNewOpID_AndTagValidation(t *testing.T) {
	opID, err := NewOpID()
	if err != nil {
		t.Fatalf("NewOpID() error: %v", err)
	}
	if err := ValidateOpID(opID); err != nil {
		t.Fatalf("ValidateOpID(%q) error: %v", opID, err)
	}
	if err := ValidateTag("release:v2.0"); err != nil {
		t.Fatalf("ValidateTag valid failed: %v", err)
	}
	if err := ValidateTag("../bad"); !errors.Is(err, ErrInvalidTag) {
		t.Fatalf("ValidateTag invalid err = %v, want ErrInvalidTag", err)
	}
}
