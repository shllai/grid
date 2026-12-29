package main

import (
	"path/filepath"
	"strings"
	"testing"

	"grid/internal/linear"
)

func TestLinearDoctorCheck_MultiAccountSummary(t *testing.T) {
	t.Setenv(linear.EnvAPIKey, "")
	origKey := planKeyPathFn
	origOAuth := planOAuthPathFn
	t.Cleanup(func() {
		planKeyPathFn = origKey
		planOAuthPathFn = origOAuth
	})

	dir := t.TempDir()
	planKeyPathFn = func() (string, error) { return filepath.Join(dir, "linear-key"), nil }
	planOAuthPathFn = func() (string, error) { return filepath.Join(dir, "linear-oauth.json"), nil }

	store, err := planAccountStore()
	if err != nil {
		t.Fatal(err)
	}
	const sec1 = "lin_api_doc_secret_one_111"
	const sec2 = "lin_api_doc_secret_two_222"
	if _, err := store.UpsertAccount(linear.AccountEntry{
		OrgSlug: "shllai", OrgName: "shll.ai", AuthKind: linear.AccountAuthKindAPIKey, APIKey: sec1,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.UpsertAccount(linear.AccountEntry{
		OrgSlug: "acme", OrgName: "Acme", AuthKind: linear.AccountAuthKindAPIKey, APIKey: sec2,
	}); err != nil {
		t.Fatal(err)
	}

	c := linearDoctorCheck()
	if !c.OK || !strings.Contains(c.Note, "2 account(s)") || !strings.Contains(c.Note, "shllai") || !strings.Contains(c.Note, "acme") {
		t.Fatalf("unexpected multi-account doctor row: %+v", c)
	}
	if strings.Contains(c.Note, sec1) || strings.Contains(c.Note, sec2) {
		t.Fatalf("doctor note leaked secret: %s", c.Note)
	}
}
