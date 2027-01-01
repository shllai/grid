package tailnet

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func tailnetTransportFixtureDir(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller failed")
	}
	return filepath.Join(filepath.Dir(file), "..", "..", "..", "..", "configs", "fixtures", "tailnet-transport")
}

func TestSharedTailnetTransportFixtures(t *testing.T) {
	dir := tailnetTransportFixtureDir(t)

	t.Run("manifest constants match Go package", func(t *testing.T) {
		raw, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
		if err != nil {
			t.Fatalf("read manifest.json: %v", err)
		}
		var doc struct {
			Version            int    `json:"version"`
			Protocol           string `json:"protocol"`
			Username           string `json:"username"`
			ControlTokenHeader string `json:"control_token_header"`
		}
		if err := json.Unmarshal(raw, &doc); err != nil {
			t.Fatalf("parse manifest.json: %v", err)
		}
		if doc.Version != TransportDescriptorVersion ||
			doc.Protocol != TransportProtocolHTTPConnect ||
			doc.Username != TransportUsername ||
			doc.ControlTokenHeader != TransportTokenHeader {
			t.Fatalf("manifest drift: %+v", doc)
		}
	})

	t.Run("descriptors fixture valid and invalid cases", func(t *testing.T) {
		raw, err := os.ReadFile(filepath.Join(dir, "descriptors.json"))
		if err != nil {
			t.Fatalf("read descriptors.json: %v", err)
		}
		var fx struct {
			Valid []struct {
				Name string          `json:"name"`
				Raw  json.RawMessage `json:"raw"`
			} `json:"valid"`
			Invalid []struct {
				Name string          `json:"name"`
				Raw  json.RawMessage `json:"raw"`
			} `json:"invalid"`
		}
		if err := json.Unmarshal(raw, &fx); err != nil {
			t.Fatalf("parse descriptors.json: %v", err)
		}

		for _, tc := range fx.Valid {
			t.Run("valid/"+tc.Name, func(t *testing.T) {
				var d TransportDescriptor
				if err := json.Unmarshal(tc.Raw, &d); err != nil {
					t.Fatalf("unmarshal: %v", err)
				}
				if err := d.Validate(); err != nil {
					t.Errorf("Validate() error = %v, want nil", err)
				}
			})
		}
		for _, tc := range fx.Invalid {
			t.Run("invalid/"+tc.Name, func(t *testing.T) {
				var d TransportDescriptor
				if err := json.Unmarshal(tc.Raw, &d); err != nil {
					t.Fatalf("unmarshal: %v", err)
				}
				if err := d.Validate(); err == nil {
					t.Errorf("Validate() = nil for invalid fixture %q, want error", tc.Name)
				}
			})
		}
	})

	t.Run("destinations fixture classification and policy enforcement", func(t *testing.T) {
		raw, err := os.ReadFile(filepath.Join(dir, "destinations.json"))
		if err != nil {
			t.Fatalf("read destinations.json: %v", err)
		}
		var fx struct {
			Classification []struct {
				Host        string `json:"host"`
				ExtraSuffix string `json:"extra_suffix"`
				Expect      bool   `json:"expect"`
			} `json:"tailnet_host_classification"`
			RegisteredOrigins []string `json:"registered_origins"`
			TemporaryGrants   []struct {
				Origin  string `json:"origin"`
				Purpose string `json:"purpose"`
			} `json:"temporary_grants"`
			ConnectChecks []struct {
				Authority     string `json:"authority"`
				ExpectAllowed bool   `json:"expect_allowed"`
			} `json:"connect_checks"`
		}
		if err := json.Unmarshal(raw, &fx); err != nil {
			t.Fatalf("parse destinations.json: %v", err)
		}

		for _, tc := range fx.Classification {
			if got := IsTailnetHost(tc.Host, tc.ExtraSuffix); got != tc.Expect {
				t.Errorf("IsTailnetHost(%q, %q) = %v, want %v", tc.Host, tc.ExtraSuffix, got, tc.Expect)
			}
		}

		policy := NewDestinationPolicy(DestinationPolicyOptions{
			RegisteredOrigins: func() ([]string, error) { return fx.RegisteredOrigins, nil },
		})
		for _, g := range fx.TemporaryGrants {
			if _, err := policy.Approve(g.Origin, ApprovalPurpose(g.Purpose), 60*time.Second); err != nil {
				t.Fatalf("Approve(%q): %v", g.Origin, err)
			}
		}
		for _, tc := range fx.ConnectChecks {
			_, err := policy.Check(tc.Authority)
			if tc.ExpectAllowed && err != nil {
				t.Errorf("Check(%q) error = %v, want allowed", tc.Authority, err)
			}
			if !tc.ExpectAllowed && err == nil {
				t.Errorf("Check(%q) = allowed, want rejected", tc.Authority)
			}
		}
	})
}
