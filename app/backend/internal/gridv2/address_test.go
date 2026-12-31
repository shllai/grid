package gridv2

import (
	"errors"
	"testing"
)

func TestFormatAndParseTabAddress_RoundTrip(t *testing.T) {
	addr, err := FormatTabAddress("https://grid.example.org:8443", "tab_7kf3m9x2qp4d")
	if err != nil {
		t.Fatalf("FormatTabAddress error: %v", err)
	}
	if addr.TabID != "tab_7kf3m9x2qp4d" {
		t.Fatalf("TabID = %q", addr.TabID)
	}
	if addr.CanonicalURL != "https://grid.example.org:8443/tab_7kf3m9x2qp4d" {
		t.Fatalf("CanonicalURL = %q", addr.CanonicalURL)
	}
	if addr.Display() != addr.CanonicalURL {
		t.Fatalf("Display() = %q, want %q", addr.Display(), addr.CanonicalURL)
	}

	origin, tabID, err := ParseCanonicalTabURL(addr.CanonicalURL)
	if err != nil {
		t.Fatalf("ParseCanonicalTabURL error: %v", err)
	}
	if origin != "https://grid.example.org:8443" || tabID != "tab_7kf3m9x2qp4d" {
		t.Fatalf("parsed (%q, %q)", origin, tabID)
	}
}

func TestFormatTabAddress_NoOriginExposesOnlyID(t *testing.T) {
	addr, err := FormatTabAddress("", "tab_7kf3m9x2qp4d")
	if err != nil {
		t.Fatalf("FormatTabAddress error: %v", err)
	}
	if addr.CanonicalURL != "" {
		t.Fatalf("CanonicalURL = %q, want empty", addr.CanonicalURL)
	}
	if addr.Display() != "tab_7kf3m9x2qp4d" {
		t.Fatalf("Display() = %q, want tab_7kf3m9x2qp4d", addr.Display())
	}
}

func TestIsCanonicalTabPath(t *testing.T) {
	if !IsCanonicalTabPath("/tab_7kf3m9x2qp4d") {
		t.Fatalf("expected valid canonical tab path")
	}
	for _, bad := range []string{
		"",
		"tab_7kf3m9x2qp4d",
		"/tab_7kf3m9x2qp4d/",
		"/tabs/tab_7kf3m9x2qp4d",
		"/_grid/tab_7kf3m9x2qp4d",
		"/pg_3mx8k4qp9w2d",
		"/tab_7kf3m9x2qp4D",
		"/tab_7kf3m9x2qp4",
	} {
		if IsCanonicalTabPath(bad) {
			t.Fatalf("IsCanonicalTabPath(%q) = true, want false", bad)
		}
	}
}

func TestValidateHTTPSFQDNOrigin_EdgeCases(t *testing.T) {
	if _, err := ValidateHTTPSFQDNOrigin("https://grid.example.org:"); !errors.Is(err, ErrInvalidOrigin) {
		t.Fatalf("empty port err = %v, want ErrInvalidOrigin", err)
	}
	if _, err := ValidateHTTPSFQDNOrigin("https://-bad.example.org"); !errors.Is(err, ErrInvalidOrigin) {
		t.Fatalf("leading hyphen err = %v, want ErrInvalidOrigin", err)
	}
	if _, err := ValidateHTTPSFQDNOrigin("https://grid.example.org:65536"); !errors.Is(err, ErrInvalidOrigin) {
		t.Fatalf("port overflow err = %v, want ErrInvalidOrigin", err)
	}
}
