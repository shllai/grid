package hosts

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"grid/internal/fsatomic"
)

func TestDefaultPath_IgnoresXDGAndHonorsOverride(t *testing.T) {
	t.Run("uses $HOME/.config/grid/hosts.yaml and ignores $XDG_CONFIG_HOME", func(t *testing.T) {
		home := t.TempDir()
		t.Setenv("HOME", home)
		t.Setenv("XDG_CONFIG_HOME", t.TempDir())
		t.Setenv(ConfigDirEnv, "   ")

		got, err := DefaultPath()
		if err != nil {
			t.Fatalf("DefaultPath() error = %v", err)
		}
		want := filepath.Join(home, ".config", "grid", FileName)
		if got != want {
			t.Errorf("DefaultPath() = %q, want %q", got, want)
		}
	})

	t.Run("honors GRID_CONFIG_DIR override", func(t *testing.T) {
		override := t.TempDir()
		t.Setenv(ConfigDirEnv, override)

		got, err := DefaultPath()
		if err != nil {
			t.Fatalf("DefaultPath() error = %v", err)
		}
		want := filepath.Join(override, FileName)
		if got != want {
			t.Errorf("DefaultPath() = %q, want %q", got, want)
		}
	})

	t.Run("errors when $HOME and GRID_CONFIG_DIR are unset", func(t *testing.T) {
		t.Setenv("HOME", "")
		t.Setenv(ConfigDirEnv, "")

		if _, err := DefaultPath(); err == nil {
			t.Error("DefaultPath() = nil error when HOME is unset, want error")
		}
	})
}

func TestParseAndClassifyTransport(t *testing.T) {
	for _, tc := range []struct {
		raw  string
		want Transport
	}{
		{"tailnet", TransportTailnet},
		{"https", TransportHTTPS},
		{"http", TransportHTTP},
	} {
		got, err := ParseTransport(tc.raw)
		if err != nil || got != tc.want {
			t.Errorf("ParseTransport(%q) = (%q, %v), want %q", tc.raw, got, err, tc.want)
		}
	}
	if _, err := ParseTransport("ssh"); err == nil {
		t.Error("ParseTransport(ssh) = nil error, want error")
	}
	if _, err := ParseTransport("ftp"); err == nil {
		t.Error("ParseTransport(ftp) = nil error, want error")
	}

	for _, tc := range []struct {
		origin string
		want   Transport
	}{
		{"https://hk-loom2.tail1234.ts.net", TransportTailnet},
		{"https://box.ts.net", TransportTailnet},
		{"https://box.example.com:8443", TransportHTTPS},
		{"http://127.0.0.1:6123", TransportHTTP},
	} {
		if got := ClassifyTransport(tc.origin); got != tc.want {
			t.Errorf("ClassifyTransport(%q) = %q, want %q", tc.origin, got, tc.want)
		}
	}
}

func TestLoad_MissingFileIsEmptyV2(t *testing.T) {
	f, err := Load(filepath.Join(t.TempDir(), "hosts.yaml"))
	if err != nil {
		t.Fatalf("Load(missing) error = %v, want nil", err)
	}
	if f.Version != StoreVersion {
		t.Errorf("Version = %d, want %d", f.Version, StoreVersion)
	}
	if len(f.Hosts) != 0 || f.DefaultHost != "" {
		t.Errorf("File = %+v, want empty", f)
	}
}

func TestSaveAndLoad_V2RoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nested", "hosts.yaml")
	want := File{
		Version: StoreVersion,
		Hosts: []Host{
			{URL: "https://grid-build.tail1234.ts.net", HostID: "host_y8m4k2qx7n3p"},
			{URL: "https://grid-offline.tail1234.ts.net"},
		},
		DefaultHost: "host_y8m4k2qx7n3p",
		Cache: map[string]CacheEntry{
			"host_y8m4k2qx7n3p": {Name: "Build", InstanceColor: "blue-3"},
		},
	}
	if err := Save(path, want); err != nil {
		t.Fatalf("Save() error = %v", err)
	}

	got, err := Load(path)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if got.Version != StoreVersion || got.DefaultHost != want.DefaultHost {
		t.Fatalf("got header (%d, %q), want (%d, %q)", got.Version, got.DefaultHost, StoreVersion, want.DefaultHost)
	}
	if !reflect.DeepEqual(got.Hosts, want.Hosts) {
		t.Errorf("Hosts = %+v, want %+v", got.Hosts, want.Hosts)
	}
	if !reflect.DeepEqual(got.Cache, want.Cache) {
		t.Errorf("Cache = %+v, want %+v", got.Cache, want.Cache)
	}
}

func TestUpdate_ConcurrencyAndAtomicLocking(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hosts.yaml")

	// changed=false does not create hosts.yaml.
	if _, err := Update(path, func(f *File) (bool, error) { return false, nil }); err != nil {
		t.Fatalf("Update(no-op) error = %v", err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("no-op Update created %s", path)
	}

	// Seed default_host and preserve across concurrent updates.
	if _, _, err := UpsertVerified(path, "https://anchor.tail1234.ts.net", "host_000000000000", CacheEntry{Name: "Anchor"}); err != nil {
		t.Fatalf("seed UpsertVerified: %v", err)
	}
	if _, err := SetDefaultHost(path, "host_000000000000"); err != nil {
		t.Fatalf("SetDefaultHost: %v", err)
	}

	const workers = 12
	var wg sync.WaitGroup
	errCh := make(chan error, workers)
	for i := range workers {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			id := fmt.Sprintf("host_%012d", idx+1)
			u := fmt.Sprintf("https://vm-%02d.tail1234.ts.net", idx)
			_, _, err := UpsertVerified(path, u, id, CacheEntry{Name: fmt.Sprintf("VM %02d", idx)})
			if err != nil {
				errCh <- err
			}
		}(i)
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatalf("concurrent UpsertVerified error = %v", err)
	}

	got, err := Load(path)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if len(got.Hosts) != workers+1 {
		t.Fatalf("len(Hosts) = %d, want %d", len(got.Hosts), workers+1)
	}
	if got.DefaultHost != "host_000000000000" {
		t.Errorf("DefaultHost = %q, want host_000000000000 preserved", got.DefaultHost)
	}
}

func TestUpdate_CrossProcessConcurrentWrites(t *testing.T) {
	if os.Getenv("GRID_HOSTS_LOCK_WORKER") == "1" {
		path := os.Getenv("GRID_HOSTS_LOCK_PATH")
		idx := os.Getenv("GRID_HOSTS_LOCK_IDX")
		id := fmt.Sprintf("host_1000000000%02s", idx)
		u := fmt.Sprintf("https://proc-%s.tail1234.ts.net", idx)
		if _, _, err := UpsertVerified(path, u, id, CacheEntry{Name: "Proc " + idx}); err != nil {
			fmt.Fprintf(os.Stderr, "worker %s failed: %v\n", idx, err)
			os.Exit(1)
		}
		os.Exit(0)
	}

	path := filepath.Join(t.TempDir(), "hosts.yaml")
	if _, _, err := UpsertVerified(path, "https://anchor.tail1234.ts.net", "host_000000000000", CacheEntry{Name: "Anchor"}); err != nil {
		t.Fatalf("seed: %v", err)
	}
	if _, err := SetDefaultHost(path, "host_000000000000"); err != nil {
		t.Fatalf("SetDefaultHost: %v", err)
	}

	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	const procs = 6
	var wg sync.WaitGroup
	errCh := make(chan error, procs)
	for i := range procs {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			cmd := exec.Command(exe, "-test.run=^TestUpdate_CrossProcessConcurrentWrites$")
			cmd.Env = append(os.Environ(),
				"GRID_HOSTS_LOCK_WORKER=1",
				"GRID_HOSTS_LOCK_PATH="+path,
				fmt.Sprintf("GRID_HOSTS_LOCK_IDX=%02d", idx),
			)
			if out, err := cmd.CombinedOutput(); err != nil {
				errCh <- fmt.Errorf("proc %d: %v (%s)", idx, err, strings.TrimSpace(string(out)))
			}
		}(i)
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatal(err)
	}

	got, err := Load(path)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if len(got.Hosts) != procs+1 {
		t.Fatalf("len(Hosts) = %d, want %d", len(got.Hosts), procs+1)
	}
	if got.DefaultHost != "host_000000000000" {
		t.Errorf("DefaultHost = %q, want preserved", got.DefaultHost)
	}
}

func TestUpdate_WlockCompatibilityWithElectron(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hosts.yaml")
	if err := Save(path, File{
		Version:     StoreVersion,
		DefaultHost: "host_111111111111",
		Hosts:       []Host{{URL: "https://alpha.tail1234.ts.net", HostID: "host_111111111111"}},
	}); err != nil {
		t.Fatalf("Save: %v", err)
	}

	// Simulate Electron holding .wlock, then releasing while Go waits.
	wlockDir := path + ".wlock"
	if err := os.Mkdir(wlockDir, 0o700); err != nil {
		t.Fatalf("mkdir .wlock: %v", err)
	}
	ownerBytes := []byte(fmt.Sprintf(`{"pid":99999,"ts":%d,"token":"electron-test"}`, time.Now().UnixMilli()))
	if err := os.WriteFile(filepath.Join(wlockDir, "owner.json"), ownerBytes, 0o600); err != nil {
		t.Fatalf("write owner.json: %v", err)
	}

	go func() {
		time.Sleep(80 * time.Millisecond)
		_ = os.RemoveAll(wlockDir)
	}()

	updated, err := Update(path, func(f *File) (bool, error) {
		f.Hosts = append(f.Hosts, Host{URL: "https://beta.tail1234.ts.net", HostID: "host_222222222222"})
		return true, nil
	})
	if err != nil {
		t.Fatalf("Update while waiting on Electron .wlock failed: %v", err)
	}
	if len(updated.Hosts) != 2 || updated.DefaultHost != "host_111111111111" {
		t.Errorf("updated = %+v, want 2 hosts preserving default_host", updated)
	}

	// Stale .wlock left by a crashed Electron process is reaped cleanly.
	if err := os.Mkdir(wlockDir, 0o700); err != nil {
		t.Fatalf("mkdir stale .wlock: %v", err)
	}
	staleBytes := []byte(fmt.Sprintf(`{"pid":99999,"ts":%d,"token":"crashed"}`, time.Now().Add(-2*time.Minute).UnixMilli()))
	if err := os.WriteFile(filepath.Join(wlockDir, "owner.json"), staleBytes, 0o600); err != nil {
		t.Fatalf("write stale owner.json: %v", err)
	}
	unlock, err := fsatomic.AcquireDirLock(wlockDir, time.Second, 10*time.Millisecond, 30*time.Second)
	if err != nil {
		t.Fatalf("AcquireDirLock failed to reap stale .wlock: %v", err)
	}
	unlock()
}

func TestResolveLegacyDefault_OnlyWhenUnambiguousAndVerified(t *testing.T) {
	raw := []byte("version: 1\ndefault_host: vm-prod\nhosts:\n  - name: vm-prod\n    url: https://vm-prod.tail1234.ts.net\n  - name: vm-stage\n    url: https://vm-stage.tail1234.ts.net\n")
	f, err := Parse(raw, "hosts.yaml")
	if err != nil {
		t.Fatalf("Parse legacy v1: %v", err)
	}
	if f.LegacyDefaultName != "vm-prod" || f.DefaultHost != "" {
		t.Fatalf("got DefaultHost=%q LegacyDefaultName=%q", f.DefaultHost, f.LegacyDefaultName)
	}
	if _, err := f.DefaultTarget(); !errors.Is(err, ErrLegacyDefaultReviewRequired) {
		t.Fatalf("DefaultTarget() err = %v, want ErrLegacyDefaultReviewRequired", err)
	}
	// Without verified ID, ResolveLegacyDefault fails closed.
	if _, err := f.ResolveLegacyDefault(nil); !errors.Is(err, ErrLegacyDefaultReviewRequired) {
		t.Fatalf("ResolveLegacyDefault(nil) err = %v, want ErrLegacyDefaultReviewRequired", err)
	}
	// With verified ID for vm-prod, resolves unambiguously!
	resolved, err := f.ResolveLegacyDefault(map[string]string{
		"https://vm-prod.tail1234.ts.net": "host_y8m4k2qx7n3p",
	})
	if err != nil || resolved != "host_y8m4k2qx7n3p" || f.DefaultHost != "host_y8m4k2qx7n3p" || f.LegacyDefaultName != "" {
		t.Fatalf("ResolveLegacyDefault() = (%q, %v), file=%+v", resolved, err, f)
	}
}

func TestSharedFixtures_V2CrossLanguageSuite(t *testing.T) {
	fixturesDir := filepath.Join("..", "..", "..", "..", "configs", "fixtures", "hosts-yaml")
	raw, err := os.ReadFile(filepath.Join(fixturesDir, "v2-cases.json"))
	if err != nil {
		t.Fatalf("read shared v2 fixtures: %v", err)
	}

	type fixtureHost struct {
		URL    string `json:"url"`
		HostID string `json:"host_id,omitempty"`
	}
	type fixtureCache struct {
		Name          string `json:"name,omitempty"`
		InstanceColor string `json:"instance_color,omitempty"`
	}
	type fixtureExpected struct {
		Version     int                     `json:"version"`
		Hosts       []fixtureHost           `json:"hosts"`
		DefaultHost string                  `json:"default_host"`
		Cache       map[string]fixtureCache `json:"cache,omitempty"`
	}
	type fixtureSuite struct {
		Version    int `json:"version"`
		ParseValid []struct {
			Name     string          `json:"name"`
			File     string          `json:"file"`
			YAML     string          `json:"yaml"`
			Expected fixtureExpected `json:"expected"`
		} `json:"parse_valid"`
		ParseInvalid []struct {
			Name string `json:"name"`
			File string `json:"file"`
			YAML string `json:"yaml"`
		} `json:"parse_invalid"`
		LegacyImport []struct {
			Name                  string        `json:"name"`
			File                  string        `json:"file"`
			YAML                  string        `json:"yaml"`
			ExpectOK              bool          `json:"expect_ok"`
			ExpectedHosts         []fixtureHost `json:"expected_hosts"`
			ExpectedDefaultHost   string        `json:"expected_default_host"`
			ExpectedLegacyDefault string        `json:"expected_legacy_default"`
			ExpectedIssueKinds    []string      `json:"expected_issue_kinds"`
		} `json:"legacy_import"`
		Lookups []struct {
			Name           string `json:"name"`
			File           string `json:"file"`
			Selector       string `json:"selector"`
			DefaultLookup  bool   `json:"default_lookup"`
			ExpectError    string `json:"expect_error"`
			ExpectedURL    string `json:"expected_url"`
			ExpectedHostID string `json:"expected_host_id"`
		} `json:"lookups"`
		Mutations []struct {
			Name        string            `json:"name"`
			InitialYAML string            `json:"initial_yaml"`
			Op          string            `json:"op"`
			Args        map[string]string `json:"args"`
			ExpectOK    bool              `json:"expect_ok"`
			Expected    *fixtureExpected  `json:"expected"`
		} `json:"mutations"`
	}

	var suite fixtureSuite
	if err := json.Unmarshal(raw, &suite); err != nil {
		t.Fatalf("unmarshal v2-cases.json: %v", err)
	}
	if suite.Version != StoreVersion {
		t.Fatalf("suite.Version = %d, want %d", suite.Version, StoreVersion)
	}

	assertMatches := func(t *testing.T, got File, want fixtureExpected) {
		t.Helper()
		if got.Version != want.Version {
			t.Errorf("Version = %d, want %d", got.Version, want.Version)
		}
		if got.DefaultHost != want.DefaultHost {
			t.Errorf("DefaultHost = %q, want %q", got.DefaultHost, want.DefaultHost)
		}
		if len(got.Hosts) != len(want.Hosts) {
			t.Fatalf("len(Hosts) = %d, want %d (%+v)", len(got.Hosts), len(want.Hosts), got.Hosts)
		}
		for i, wh := range want.Hosts {
			gh := got.Hosts[i]
			if gh.URL != wh.URL || gh.HostID != wh.HostID {
				t.Errorf("Hosts[%d] = %+v, want %+v", i, gh, wh)
			}
		}
		if len(got.Cache) != len(want.Cache) {
			t.Fatalf("len(Cache) = %d, want %d (%+v)", len(got.Cache), len(want.Cache), got.Cache)
		}
		for id, wc := range want.Cache {
			gc, ok := got.Cache[id]
			if !ok || gc.Name != wc.Name || gc.InstanceColor != wc.InstanceColor {
				t.Errorf("Cache[%s] = (%+v, ok=%v), want %+v", id, gc, ok, wc)
			}
		}
	}

	loadCaseContent := func(t *testing.T, file, inline string) string {
		t.Helper()
		if file != "" {
			b, err := os.ReadFile(filepath.Join(fixturesDir, file))
			if err != nil {
				t.Fatalf("read fixture %s: %v", file, err)
			}
			return string(b)
		}
		return inline
	}

	for _, tc := range suite.ParseValid {
		t.Run("valid/"+tc.Name, func(t *testing.T) {
			content := loadCaseContent(t, tc.File, tc.YAML)
			p := filepath.Join(t.TempDir(), "hosts.yaml")
			if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
				t.Fatalf("write: %v", err)
			}
			got, err := Load(p)
			if err != nil {
				t.Fatalf("Load() error = %v", err)
			}
			assertMatches(t, got, tc.Expected)

			// Round-trip save & reload.
			if err := Save(p, got); err != nil {
				t.Fatalf("Save() round-trip error = %v", err)
			}
			reloaded, err := Load(p)
			if err != nil {
				t.Fatalf("Load() after Save error = %v", err)
			}
			assertMatches(t, reloaded, tc.Expected)
		})
	}

	for _, tc := range suite.ParseInvalid {
		t.Run("invalid/"+tc.Name, func(t *testing.T) {
			content := loadCaseContent(t, tc.File, tc.YAML)
			p := filepath.Join(t.TempDir(), "hosts.yaml")
			if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
				t.Fatalf("write: %v", err)
			}
			if _, err := Load(p); err == nil {
				t.Fatalf("Load() succeeded for invalid case %q, want error", tc.Name)
			}
			after, _ := os.ReadFile(p)
			if string(after) != content {
				t.Fatalf("Load() mutated invalid file on disk")
			}
		})
	}

	for _, tc := range suite.LegacyImport {
		t.Run("legacy/"+tc.Name, func(t *testing.T) {
			content := loadCaseContent(t, tc.File, tc.YAML)
			p := filepath.Join(t.TempDir(), "hosts.yaml")
			if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
				t.Fatalf("write: %v", err)
			}
			got, err := Load(p)
			if !tc.ExpectOK {
				if err == nil {
					t.Fatalf("Load() succeeded for invalid legacy case %q, want error", tc.Name)
				}
				after, _ := os.ReadFile(p)
				if string(after) != content {
					t.Fatalf("failed legacy import mutated disk")
				}
				return
			}
			if err != nil {
				t.Fatalf("Load() error = %v", err)
			}
			// Read-only import must NEVER overwrite the v1 file on disk.
			after, _ := os.ReadFile(p)
			if string(after) != content {
				t.Fatalf("Load() modified legacy v1 file on disk")
			}
			if got.SourceVersion != LegacyStoreVersion {
				t.Errorf("SourceVersion = %d, want %d", got.SourceVersion, LegacyStoreVersion)
			}
			if got.DefaultHost != tc.ExpectedDefaultHost {
				t.Errorf("DefaultHost = %q, want %q", got.DefaultHost, tc.ExpectedDefaultHost)
			}
			if got.LegacyDefaultName != tc.ExpectedLegacyDefault {
				t.Errorf("LegacyDefaultName = %q, want %q", got.LegacyDefaultName, tc.ExpectedLegacyDefault)
			}
			if len(got.Hosts) != len(tc.ExpectedHosts) {
				t.Fatalf("len(Hosts) = %d, want %d (%+v)", len(got.Hosts), len(tc.ExpectedHosts), got.Hosts)
			}
			for i, wh := range tc.ExpectedHosts {
				if got.Hosts[i].URL != wh.URL || got.Hosts[i].HostID != wh.HostID {
					t.Errorf("Hosts[%d] = %+v, want %+v", i, got.Hosts[i], wh)
				}
			}
			gotKinds := make([]string, 0, len(got.LegacyIssues))
			for _, iss := range got.LegacyIssues {
				gotKinds = append(gotKinds, string(iss.Kind))
			}
			if len(gotKinds) != len(tc.ExpectedIssueKinds) {
				t.Fatalf("LegacyIssues kinds = %v, want %v (issues=%+v)", gotKinds, tc.ExpectedIssueKinds, got.LegacyIssues)
			}
			for i := range gotKinds {
				if gotKinds[i] != tc.ExpectedIssueKinds[i] {
					t.Errorf("LegacyIssues[%d].Kind = %q, want %q", i, gotKinds[i], tc.ExpectedIssueKinds[i])
				}
			}
		})
	}

	for _, tc := range suite.Lookups {
		t.Run("lookup/"+tc.Name, func(t *testing.T) {
			content := loadCaseContent(t, tc.File, "")
			hf, err := Parse([]byte(content), tc.File)
			if err != nil {
				t.Fatalf("Parse(%s): %v", tc.File, err)
			}
			var got *Host
			if tc.DefaultLookup {
				got, err = hf.DefaultTarget()
			} else {
				got, err = hf.ResolveVerified(tc.Selector)
			}
			if tc.ExpectError != "" {
				if err == nil {
					t.Fatalf("lookup succeeded (%+v), want error %q", got, tc.ExpectError)
				}
				switch tc.ExpectError {
				case "ambiguous":
					if !errors.Is(err, ErrAmbiguousHost) {
						t.Errorf("err = %v, want ErrAmbiguousHost", err)
					}
				case "unverified":
					if !errors.Is(err, ErrUnverifiedHost) {
						t.Errorf("err = %v, want ErrUnverifiedHost", err)
					}
				case "dangling_default":
					if !errors.Is(err, ErrDanglingDefault) {
						t.Errorf("err = %v, want ErrDanglingDefault", err)
					}
				case "legacy_default_review":
					if !errors.Is(err, ErrLegacyDefaultReviewRequired) {
						t.Errorf("err = %v, want ErrLegacyDefaultReviewRequired", err)
					}
				default:
					t.Fatalf("unknown expect_error %q", tc.ExpectError)
				}
				return
			}
			if err != nil || got == nil {
				t.Fatalf("lookup failed: got=%+v err=%v", got, err)
			}
			if got.URL != tc.ExpectedURL || got.HostID != tc.ExpectedHostID {
				t.Errorf("lookup = %+v, want url=%q host_id=%q", got, tc.ExpectedURL, tc.ExpectedHostID)
			}
		})
	}

	for _, tc := range suite.Mutations {
		t.Run("mutation/"+tc.Name, func(t *testing.T) {
			p := filepath.Join(t.TempDir(), "hosts.yaml")
			if err := os.WriteFile(p, []byte(tc.InitialYAML), 0o644); err != nil {
				t.Fatalf("write initial: %v", err)
			}
			var opErr error
			switch tc.Op {
			case "add_offline":
				_, _, opErr = AddOffline(p, tc.Args["url"])
			case "upsert_verified":
				_, _, opErr = UpsertVerified(p, tc.Args["url"], tc.Args["host_id"], CacheEntry{
					Name:          tc.Args["name"],
					InstanceColor: tc.Args["instance_color"],
				})
			case "replace_identity":
				_, _, opErr = ReplaceIdentity(p, tc.Args["url"], tc.Args["host_id"], CacheEntry{
					Name:          tc.Args["name"],
					InstanceColor: tc.Args["instance_color"],
				})
			case "update_url_by_id":
				var ce *CacheEntry
				if tc.Args["name"] != "" || tc.Args["instance_color"] != "" {
					c := CacheEntry{Name: tc.Args["name"], InstanceColor: tc.Args["instance_color"]}
					ce = &c
				}
				_, opErr = UpdateURLByID(p, tc.Args["host_id"], tc.Args["url"], ce)
			case "refresh_cache":
				_, opErr = RefreshCache(p, tc.Args["host_id"], CacheEntry{
					Name:          tc.Args["name"],
					InstanceColor: tc.Args["instance_color"],
				})
			case "remove_by_id":
				_, opErr = Update(p, func(f *File) (bool, error) {
					next, ok := f.RemoveByID(tc.Args["host_id"])
					if !ok {
						return false, ErrHostNotFound
					}
					*f = next
					return true, nil
				})
			case "set_default":
				_, opErr = SetDefaultHost(p, tc.Args["host_id"])
			default:
				t.Fatalf("unknown mutation op %q", tc.Op)
			}

			if tc.ExpectOK && opErr != nil {
				t.Fatalf("op %s error = %v, want nil", tc.Op, opErr)
			}
			if !tc.ExpectOK {
				if opErr == nil {
					t.Fatalf("op %s succeeded, want error", tc.Op)
				}
				after, _ := os.ReadFile(p)
				if string(after) != tc.InitialYAML {
					t.Fatalf("failed op %s modified disk:\ngot:\n%s\nwant:\n%s", tc.Op, after, tc.InitialYAML)
				}
				return
			}
			got, err := Load(p)
			if err != nil {
				t.Fatalf("Load() after op %s error = %v", tc.Op, err)
			}
			if tc.Expected != nil {
				assertMatches(t, got, *tc.Expected)
			}
		})
	}
}
