package hosts

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"grid/internal/fsatomic"
)

func TestDefaultPath_IgnoresXDGAndHonorsOverride(t *testing.T) {
	t.Run("uses $HOME/.config/hexokit/hosts.yaml and ignores $XDG_CONFIG_HOME", func(t *testing.T) {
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

func TestLoad_MissingFileIsEmptyV1(t *testing.T) {
	f, err := Load(filepath.Join(t.TempDir(), "hosts.yaml"))
	if err != nil {
		t.Fatalf("Load(missing) error = %v, want nil", err)
	}
	if f.Version != StoreVersion {
		t.Errorf("Version = %d, want %d", f.Version, StoreVersion)
	}
	if len(f.Hosts) != 0 {
		t.Errorf("Hosts = %v, want empty", f.Hosts)
	}
}

func TestSaveLoad_RoundTripAndAtomicCleanup(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nested", FileName)
	in := File{
		Hosts: []Host{
			{Name: "loom2", URL: "https://hk-loom2.tail1234.ts.net", CanonicalURL: "https://hk-loom2.tail1234.ts.net"},
			{Name: "lan", URL: "http://192.168.1.50:6123"},
		},
	}
	if err := Save(path, in); err != nil {
		t.Fatalf("Save() error = %v", err)
	}
	got, err := Load(path)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if got.Version != StoreVersion || len(got.Hosts) != 2 || got.Hosts[0] != in.Hosts[0] || got.Hosts[1] != in.Hosts[1] {
		t.Errorf("round-trip = %+v, want %+v", got, in)
	}
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != FileName {
		t.Errorf("dir entries = %v, want only %s", entries, FileName)
	}
}

func TestLoad_RejectsMalformedWrongVersionAndHostileEntries(t *testing.T) {
	cases := []struct {
		name string
		yaml string
		want string
	}{
		{"malformed yaml", ":\n\t- broken", "parsing"},
		{"unsupported version", "version: 2\nhosts: []\n", "unsupported version"},
		{"embedded credentials", "version: 1\nhosts:\n  - name: bad\n    url: https://u:p@box.ts.net\n", "invalid url"},
		{"non-canonical url", "version: 1\nhosts:\n  - name: bad\n    url: https://BOX.ts.net/\n", "invalid url"},
		{"invalid canonical_url", "version: 1\nhosts:\n  - name: bad\n    url: https://box.ts.net\n    canonical_url: ftp://box\n", "invalid canonical_url"},
		{"leading hyphen name", "version: 1\nhosts:\n  - name: -bad\n    url: https://box.ts.net\n", "invalid"},
		{"duplicate names", "version: 1\nhosts:\n  - name: dup\n    url: https://a.ts.net\n  - name: dup\n    url: https://b.ts.net\n", "duplicate"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), FileName)
			if err := os.WriteFile(path, []byte(tc.yaml), 0o644); err != nil {
				t.Fatal(err)
			}
			_, err := Load(path)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("Load error = %v, want substring %q", err, tc.want)
			}
			// Must never rewrite the rejected file.
			raw, readErr := os.ReadFile(path)
			if readErr != nil || string(raw) != tc.yaml {
				t.Errorf("rejected file was modified: %q", string(raw))
			}
		})
	}
}

func TestFile_LookupsAndRemove(t *testing.T) {
	f := File{
		Version: StoreVersion,
		Hosts: []Host{
			{Name: "loom2", URL: "https://hk-loom2.tail1234.ts.net", CanonicalURL: "https://hk-loom2.tail1234.ts.net"},
			{Name: "lan", URL: "http://192.168.1.50:6123", CanonicalURL: "https://hk-lan.tail1234.ts.net"},
		},
	}

	if h := f.FindByName("loom2"); h == nil || h.URL != "https://hk-loom2.tail1234.ts.net" {
		t.Errorf("FindByName(loom2) = %+v", h)
	}
	if h := f.FindByURL("HTTPS://HK-LOOM2.tail1234.ts.net:443/api/health"); h == nil || h.Name != "loom2" {
		t.Errorf("FindByURL(normalized) = %+v, want loom2", h)
	}
	if h := f.FindByURL("https://hk-lan.tail1234.ts.net"); h == nil || h.Name != "lan" {
		t.Errorf("FindByURL(canonical) = %+v, want lan", h)
	}
	if h := f.Find("lan"); h == nil || h.Name != "lan" {
		t.Errorf("Find(name) = %+v", h)
	}
	if h := f.Find("http://192.168.1.50:6123/"); h == nil || h.Name != "lan" {
		t.Errorf("Find(url) = %+v", h)
	}
	if h := f.Find("missing"); h != nil {
		t.Errorf("Find(missing) = %+v, want nil", h)
	}

	out, removed := f.Remove("loom2")
	if !removed || len(out.Hosts) != 1 || out.Hosts[0].Name != "lan" {
		t.Errorf("Remove(loom2) = (%+v, %v)", out.Hosts, removed)
	}
	out, removed = f.Remove("missing")
	if removed || len(out.Hosts) != 2 {
		t.Errorf("Remove(missing) = (%+v, %v)", out.Hosts, removed)
	}
}

func TestUpdate_NoChangeAndConcurrency(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nested", FileName)

	// changed=false does not create hosts.yaml.
	f, err := Update(path, func(f *File) (bool, error) {
		return false, nil
	})
	if err != nil || f.Version != StoreVersion {
		t.Fatalf("Update(no-op) = (%+v, %v)", f, err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("Update(no-op) created %s unexpectedly", path)
	}

	const workers = 12
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	for i := range workers {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			_, err := Update(path, func(f *File) (bool, error) {
				f.Hosts = append(f.Hosts, Host{
					Name: fmt.Sprintf("host-%02d", idx),
					URL:  fmt.Sprintf("https://hk-%02d.tail1234.ts.net", idx),
				})
				return true, nil
			})
			errs <- err
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("concurrent Update error = %v", err)
		}
	}

	loaded, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded.Hosts) != workers {
		t.Errorf("concurrent updates persisted %d hosts, want %d", len(loaded.Hosts), workers)
	}
}

func TestUpdateURL_InPlaceOrderAndCollisionGuards(t *testing.T) {
	path := filepath.Join(t.TempDir(), FileName)
	initial := File{
		Hosts: []Host{
			{Name: "alpha", URL: "https://alpha.tail1234.ts.net", CanonicalURL: "https://alpha.tail1234.ts.net"},
			{Name: "loom2", URL: "https://loom2.tail1234.ts.net", CanonicalURL: "https://loom2.tail1234.ts.net"},
			{Name: "corp", URL: "https://rk.company.com"},
		},
	}
	if err := Save(path, initial); err != nil {
		t.Fatal(err)
	}

	updated, err := UpdateURL(path, "loom2", "HTTPS://HK-LOOM2.tail1234.ts.net:443/api", "")
	if err != nil {
		t.Fatalf("UpdateURL() error = %v", err)
	}
	if updated.Name != "loom2" || updated.URL != "https://hk-loom2.tail1234.ts.net" || updated.CanonicalURL != "https://hk-loom2.tail1234.ts.net" {
		t.Errorf("updated = %+v", updated)
	}

	loaded, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded.Hosts) != 3 || loaded.Hosts[0].Name != "alpha" || loaded.Hosts[1].Name != "loom2" || loaded.Hosts[2].Name != "corp" {
		t.Errorf("order changed: %+v", loaded.Hosts)
	}
	if loaded.Hosts[1].URL != "https://hk-loom2.tail1234.ts.net" {
		t.Errorf("persisted URL = %q", loaded.Hosts[1].URL)
	}

	// Unknown host returns ErrHostNotFound.
	if _, err := UpdateURL(path, "ghost", "https://ghost.tail1234.ts.net", ""); !errors.Is(err, ErrHostNotFound) {
		t.Errorf("UpdateURL(unknown) err = %v, want ErrHostNotFound", err)
	}

	// Collision with another entry returns ErrURLCollision and does not mutate.
	if _, err := UpdateURL(path, "corp", "https://alpha.tail1234.ts.net", ""); !errors.Is(err, ErrURLCollision) {
		t.Errorf("UpdateURL(collision) err = %v, want ErrURLCollision", err)
	}
	loaded2, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if loaded2.Hosts[2].URL != "https://rk.company.com" {
		t.Errorf("corp URL mutated on collision: %+v", loaded2.Hosts[2])
	}
}

func TestUpdateName_InPlaceOrderAndCollisionGuards(t *testing.T) {
	path := filepath.Join(t.TempDir(), FileName)
	initial := File{
		Hosts: []Host{
			{Name: "alpha", URL: "https://alpha.tail1234.ts.net", CanonicalURL: "https://alpha.tail1234.ts.net"},
			{Name: "old-name", URL: "https://loom2.tail1234.ts.net", CanonicalURL: "https://loom2.tail1234.ts.net"},
			{Name: "corp", URL: "https://rk.company.com"},
		},
	}
	if err := Save(path, initial); err != nil {
		t.Fatal(err)
	}

	updated, err := UpdateName(path, "old-name", "new-name")
	if err != nil {
		t.Fatalf("UpdateName() error = %v", err)
	}
	if updated.Name != "new-name" || updated.URL != "https://loom2.tail1234.ts.net" || updated.CanonicalURL != "https://loom2.tail1234.ts.net" {
		t.Errorf("updated = %+v", updated)
	}

	loaded, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded.Hosts) != 3 || loaded.Hosts[0].Name != "alpha" || loaded.Hosts[1].Name != "new-name" || loaded.Hosts[2].Name != "corp" {
		t.Errorf("order or names unexpected: %+v", loaded.Hosts)
	}

	// Same-name update is a no-op.
	same, err := UpdateName(path, "new-name", "new-name")
	if err != nil || same.Name != "new-name" {
		t.Errorf("UpdateName(same) = (%+v, %v)", same, err)
	}

	// Unknown host returns ErrHostNotFound.
	if _, err := UpdateName(path, "ghost", "other"); !errors.Is(err, ErrHostNotFound) {
		t.Errorf("UpdateName(unknown) err = %v, want ErrHostNotFound", err)
	}

	// Collision with another entry returns ErrNameCollision and does not mutate.
	if _, err := UpdateName(path, "corp", "alpha"); !errors.Is(err, ErrNameCollision) {
		t.Errorf("UpdateName(collision) err = %v, want ErrNameCollision", err)
	}
	loaded2, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if loaded2.Hosts[2].Name != "corp" {
		t.Errorf("corp name mutated on collision: %+v", loaded2.Hosts[2])
	}
}

func TestDefaultHost_SetClearRenameRemoveAndCredentialRejection(t *testing.T) {
	path := filepath.Join(t.TempDir(), FileName)
	initial := File{
		Hosts: []Host{
			{Name: "vm1", URL: "https://vm1.tail1234.ts.net", CanonicalURL: "https://vm1.tail1234.ts.net"},
			{Name: "vm2", URL: "http://10.0.0.2:6133"},
		},
	}
	if err := Save(path, initial); err != nil {
		t.Fatal(err)
	}

	// SetDefaultHost validates existence.
	if _, err := SetDefaultHost(path, "missing"); !errors.Is(err, ErrHostNotFound) {
		t.Fatalf("SetDefaultHost(missing) err = %v, want ErrHostNotFound", err)
	}
	if _, err := SetDefaultHost(path, "-bad"); err == nil {
		t.Fatal("SetDefaultHost(-bad) = nil, want error")
	}

	f, err := SetDefaultHost(path, "vm1")
	if err != nil || f.DefaultHost != "vm1" {
		t.Fatalf("SetDefaultHost(vm1) = (%+v, %v)", f, err)
	}

	// Rename syncs default_host atomically.
	if _, err := UpdateName(path, "vm1", "vm-prod"); err != nil {
		t.Fatalf("UpdateName() err = %v", err)
	}
	loaded, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.DefaultHost != "vm-prod" {
		t.Errorf("DefaultHost after rename = %q, want vm-prod", loaded.DefaultHost)
	}

	// Remove non-default preserves default_host.
	next, removed := loaded.Remove("vm2")
	if !removed || next.DefaultHost != "vm-prod" {
		t.Errorf("Remove(vm2) = (%+v, %v)", next, removed)
	}

	// Remove default clears default_host.
	next2, removed2 := next.Remove("vm-prod")
	if !removed2 || next2.DefaultHost != "" {
		t.Errorf("Remove(vm-prod) = (%+v, %v)", next2, removed2)
	}

	// ClearDefaultHost is idempotent.
	if _, wasSet, err := ClearDefaultHost(path); err != nil || !wasSet {
		t.Fatalf("ClearDefaultHost() = (%v, %v), want (true, nil)", wasSet, err)
	}
	if _, wasSet, err := ClearDefaultHost(path); err != nil || wasSet {
		t.Fatalf("ClearDefaultHost(idempotent) = (%v, %v), want (false, nil)", wasSet, err)
	}
}

func TestSharedFixtures_HostsYaml(t *testing.T) {
	fixturesDir := filepath.Join("..", "..", "..", "..", "configs", "fixtures", "hosts-yaml")
	raw, err := os.ReadFile(filepath.Join(fixturesDir, "cases.json"))
	if err != nil {
		t.Fatalf("read shared fixtures: %v", err)
	}
	type fixtureHost struct {
		Name         string `json:"name"`
		URL          string `json:"url"`
		CanonicalURL string `json:"canonical_url,omitempty"`
	}
	type fixtureExpected struct {
		Version     int           `json:"version"`
		DefaultHost string        `json:"default_host"`
		Hosts       []fixtureHost `json:"hosts"`
	}
	var cases struct {
		ParseValid []struct {
			Name     string          `json:"name"`
			File     string          `json:"file"`
			YAML     string          `json:"yaml"`
			Expected fixtureExpected `json:"expected"`
		} `json:"parse_valid"`
		ParseInvalid []struct {
			Name string `json:"name"`
			YAML string `json:"yaml"`
		} `json:"parse_invalid"`
		Mutations []struct {
			Name        string            `json:"name"`
			InitialYAML string            `json:"initial_yaml"`
			Op          string            `json:"op"`
			Args        map[string]string `json:"args"`
			ExpectOK    bool              `json:"expect_ok"`
			Expected    *fixtureExpected  `json:"expected"`
		} `json:"mutations"`
	}
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatalf("parse shared fixtures: %v", err)
	}

	assertMatches := func(t *testing.T, got File, want fixtureExpected) {
		t.Helper()
		if got.Version != want.Version || got.DefaultHost != want.DefaultHost || len(got.Hosts) != len(want.Hosts) {
			t.Fatalf("got = %+v, want %+v", got, want)
		}
		for i, w := range want.Hosts {
			if got.Hosts[i].Name != w.Name || got.Hosts[i].URL != w.URL || got.Hosts[i].CanonicalURL != w.CanonicalURL {
				t.Fatalf("host[%d] = %+v, want %+v", i, got.Hosts[i], w)
			}
		}
	}

	for _, tc := range cases.ParseValid {
		t.Run("valid/"+tc.Name, func(t *testing.T) {
			content := tc.YAML
			if tc.File != "" {
				b, err := os.ReadFile(filepath.Join(fixturesDir, tc.File))
				if err != nil {
					t.Fatal(err)
				}
				content = string(b)
			}
			p := filepath.Join(t.TempDir(), FileName)
			if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
				t.Fatal(err)
			}
			got, err := Load(p)
			if err != nil {
				t.Fatalf("Load() error = %v", err)
			}
			assertMatches(t, got, tc.Expected)
		})
	}

	for _, tc := range cases.ParseInvalid {
		t.Run("invalid/"+tc.Name, func(t *testing.T) {
			p := filepath.Join(t.TempDir(), FileName)
			if err := os.WriteFile(p, []byte(tc.YAML), 0o644); err != nil {
				t.Fatal(err)
			}
			if _, err := Load(p); err == nil {
				t.Fatalf("Load() = nil, want error for %s", tc.Name)
			}
			after, err := os.ReadFile(p)
			if err != nil || string(after) != tc.YAML {
				t.Fatalf("file modified after rejected Load")
			}
		})
	}

	for _, tc := range cases.Mutations {
		t.Run("mutation/"+tc.Name, func(t *testing.T) {
			p := filepath.Join(t.TempDir(), FileName)
			if err := os.WriteFile(p, []byte(tc.InitialYAML), 0o644); err != nil {
				t.Fatal(err)
			}
			var mutErr error
			switch tc.Op {
			case "add":
				_, mutErr = Update(p, func(f *File) (bool, error) {
					name := tc.Args["name"]
					if f.FindByName(name) != nil {
						return false, ErrNameCollision
					}
					f.Hosts = append(f.Hosts, Host{
						Name:         name,
						URL:          tc.Args["url"],
						CanonicalURL: tc.Args["canonical_url"],
					})
					return true, nil
				})
			case "edit_url":
				_, mutErr = UpdateURL(p, tc.Args["name"], tc.Args["url"], tc.Args["canonical_url"])
			case "rename":
				_, mutErr = UpdateName(p, tc.Args["name"], tc.Args["new_name"])
			case "remove":
				_, mutErr = Update(p, func(f *File) (bool, error) {
					next, ok := f.Remove(tc.Args["name"])
					if !ok {
						return false, ErrHostNotFound
					}
					*f = next
					return true, nil
				})
			default:
				t.Fatalf("unknown op %q", tc.Op)
			}

			if tc.ExpectOK {
				if mutErr != nil {
					t.Fatalf("mutation error = %v", mutErr)
				}
				got, err := Load(p)
				if err != nil {
					t.Fatal(err)
				}
				assertMatches(t, got, *tc.Expected)
			} else {
				if mutErr == nil {
					t.Fatalf("expected error, got nil")
				}
				after, err := os.ReadFile(p)
				if err != nil || string(after) != tc.InitialYAML {
					t.Fatalf("failed mutation modified disk file:\ngot:\n%s\nwant:\n%s", string(after), tc.InitialYAML)
				}
			}
		})
	}
}

func TestUpdate_ReapsStaleWlockAndRespectsLiveWlock(t *testing.T) {
	path := filepath.Join(t.TempDir(), FileName)
	if err := Save(path, File{
		DefaultHost: "alpha",
		Hosts:       []Host{{Name: "alpha", URL: "https://alpha.tail1234.ts.net"}},
	}); err != nil {
		t.Fatal(err)
	}

	// Simulate a crashed desktop writer leaving a stale .wlock directory.
	wlockDir := path + ".wlock"
	if err := os.Mkdir(wlockDir, 0o700); err != nil {
		t.Fatal(err)
	}
	staleOwner, _ := json.Marshal(map[string]any{
		"pid":   999999,
		"ts":    time.Now().Add(-2 * time.Minute).UnixMilli(),
		"token": "crashed-desktop",
	})
	if err := os.WriteFile(filepath.Join(wlockDir, "owner.json"), staleOwner, 0o600); err != nil {
		t.Fatal(err)
	}

	f, err := Update(path, func(f *File) (bool, error) {
		f.Hosts = append(f.Hosts, Host{Name: "beta", URL: "https://beta.tail1234.ts.net"})
		return true, nil
	})
	if err != nil {
		t.Fatalf("Update with stale .wlock error = %v", err)
	}
	if len(f.Hosts) != 2 || f.DefaultHost != "alpha" {
		t.Fatalf("unexpected file after stale reap: %+v", f)
	}

	// A live .wlock held briefly by another writer blocks Go Update until released.
	unlockDir, err := fsatomic.AcquireDirLock(wlockDir, time.Second, 10*time.Millisecond, lockStale)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, uErr := Update(path, func(f *File) (bool, error) {
			f.Hosts = append(f.Hosts, Host{Name: "gamma", URL: "https://gamma.tail1234.ts.net"})
			return true, nil
		})
		done <- uErr
	}()
	time.Sleep(120 * time.Millisecond)
	select {
	case err := <-done:
		t.Fatalf("Update finished prematurely while .wlock held: %v", err)
	default:
	}
	unlockDir()
	if err := <-done; err != nil {
		t.Fatalf("Update after .wlock release error = %v", err)
	}
	loaded, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded.Hosts) != 3 {
		t.Fatalf("expected 3 hosts, got %+v", loaded.Hosts)
	}
}
