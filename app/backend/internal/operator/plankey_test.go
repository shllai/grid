package operator

import (
	"encoding/json"
	"strings"
	"testing"

	"grid/internal/validate"

	"gopkg.in/yaml.v3"
)

func TestPlanKeyParseAndRoundTrip(t *testing.T) {
	pk, err := NewPlanKey("ShllAI", "960A9FCF1722")
	if err != nil {
		t.Fatalf("NewPlanKey: %v", err)
	}
	if pk != (PlanKey{Org: "shllai", Project: "960a9fcf1722"}) {
		t.Fatalf("normalized = %+v", pk)
	}
	if !pk.Valid() || pk.IsZero() {
		t.Fatalf("Valid=%v IsZero=%v", pk.Valid(), pk.IsZero())
	}
	if got := pk.String(); got != "shllai:960a9fcf1722" {
		t.Fatalf("String() = %q", got)
	}
	parsed, err := ParsePlanKey(pk.String())
	if err != nil || parsed != pk {
		t.Fatalf("ParsePlanKey = (%+v, %v), want %+v", parsed, err, pk)
	}

	// FileToken round trip
	tok := pk.FileToken()
	if tok != "shllai_960a9fcf1722" {
		t.Fatalf("FileToken() = %q", tok)
	}
	fromTok, err := ParsePlanKeyFileToken(tok)
	if err != nil || fromTok != pk {
		t.Fatalf("ParsePlanKeyFileToken = (%+v, %v), want %+v", fromTok, err, pk)
	}

	// Wake scope round trip
	wake := PlanWakeScope(pk)
	if wake != "plan:shllai:960a9fcf1722" {
		t.Fatalf("PlanWakeScope = %q", wake)
	}
	if gotWake, ok := ParsePlanWakeScope(wake); !ok || gotWake != pk {
		t.Fatalf("ParsePlanWakeScope = (%+v, %v)", gotWake, ok)
	}
	if validate.ValidateServerName(wake) == "" {
		t.Fatalf("PlanWakeScope %q must be disjoint from server names", wake)
	}
}

func TestPlanKeyRejectsInvalidInputs(t *testing.T) {
	badRaw := []string{
		"",
		"shllai",
		":960a9fcf1722",
		"shllai:",
		"shllai:proj:extra",
		"-bad:960a9fcf1722",
		"shllai:-bad",
		"bad_org:960a9fcf1722",
		"shllai:bad_proj",
		"shllai:bad.proj",
		"shllai:bad/proj",
		strings.Repeat("a", 64) + ":960a9fcf1722",
		"shllai:" + strings.Repeat("b", 65),
	}
	for _, raw := range badRaw {
		if _, err := ParsePlanKey(raw); err == nil {
			t.Errorf("ParsePlanKey(%q) succeeded, want error", raw)
		}
	}

	for _, badTok := range []string{"", "shllai", "shllai_", "_proj", "a_b_c", "Shllai_proj", "shllai_Proj"} {
		if _, err := ParsePlanKeyFileToken(badTok); err == nil {
			t.Errorf("ParsePlanKeyFileToken(%q) succeeded, want error", badTok)
		}
	}

	if (PlanKey{}).Valid() {
		t.Error("zero PlanKey must not be Valid")
	}
	if (PlanKey{Org: "Shllai", Project: "abc"}).Valid() {
		t.Error("unnormalized uppercase PlanKey must not be Valid")
	}
}

func TestPlanKeyUnambiguousAcrossHyphenBoundaries(t *testing.T) {
	a, err := NewPlanKey("acme-co", "a-b")
	if err != nil {
		t.Fatalf("a: %v", err)
	}
	b, err := NewPlanKey("acme", "co-a-b")
	if err != nil {
		t.Fatalf("b: %v", err)
	}
	if a == b {
		t.Fatal("distinct plans compared equal")
	}
	if a.String() == b.String() {
		t.Fatalf("String collision: %q", a.String())
	}
	if a.FileToken() == b.FileToken() {
		t.Fatalf("FileToken collision: %q", a.FileToken())
	}
	if PlanWakeScope(a) == PlanWakeScope(b) {
		t.Fatalf("PlanWakeScope collision: %q", PlanWakeScope(a))
	}
	wtA := PlanWorktreeName(a, "SHL-1")
	wtB := PlanWorktreeName(b, "SHL-1")
	if wtA == wtB {
		t.Fatalf("PlanWorktreeName collision: %q", wtA)
	}
	if pa, ka, ok := ParsePlanWorktreeName(wtA); !ok || pa != a || ka != "SHL-1" {
		t.Fatalf("ParsePlanWorktreeName(%q) = (%+v, %q, %v)", wtA, pa, ka, ok)
	}
	if pb, kb, ok := ParsePlanWorktreeName(wtB); !ok || pb != b || kb != "SHL-1" {
		t.Fatalf("ParsePlanWorktreeName(%q) = (%+v, %q, %v)", wtB, pb, kb, ok)
	}
}

func TestPlanKeyYAMLAndJSONRoundTrip(t *testing.T) {
	type doc struct {
		Plan PlanKey `yaml:"plan_key,omitempty" json:"plan_key,omitzero"`
		Name string  `yaml:"name" json:"name"`
	}

	pk, _ := NewPlanKey("shllai", "960a9fcf1722")
	withPlan := doc{Plan: pk, Name: "p"}

	yb, err := yaml.Marshal(withPlan)
	if err != nil {
		t.Fatalf("yaml.Marshal: %v", err)
	}
	if !strings.Contains(string(yb), "plan_key: shllai:960a9fcf1722") {
		t.Fatalf("yaml = %q", string(yb))
	}
	var yOut doc
	if err := yaml.Unmarshal(yb, &yOut); err != nil || yOut != withPlan {
		t.Fatalf("yaml round trip = (%+v, %v)", yOut, err)
	}

	jb, err := json.Marshal(withPlan)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	if string(jb) != `{"plan_key":"shllai:960a9fcf1722","name":"p"}` {
		t.Fatalf("json = %s", jb)
	}
	var jOut doc
	if err := json.Unmarshal(jb, &jOut); err != nil || jOut != withPlan {
		t.Fatalf("json round trip = (%+v, %v)", jOut, err)
	}

	// Zero PlanKey omits cleanly in both YAML and JSON.
	noPlan := doc{Name: "plain"}
	yb0, err := yaml.Marshal(noPlan)
	if err != nil {
		t.Fatalf("yaml.Marshal zero: %v", err)
	}
	if strings.Contains(string(yb0), "plan_key") {
		t.Fatalf("zero plan_key should be omitted in YAML: %q", string(yb0))
	}
	jb0, err := json.Marshal(noPlan)
	if err != nil {
		t.Fatalf("json.Marshal zero: %v", err)
	}
	if string(jb0) != `{"name":"plain"}` {
		t.Fatalf("zero plan_key should be omitted in JSON: %s", jb0)
	}
}

func TestPlanWorktreeNameNormalCompactedAndMatches(t *testing.T) {
	planA, _ := NewPlanKey("org-a", "aaaa1111aaaa")
	planB, _ := NewPlanKey("org-b", "bbbb2222bbbb")

	wtA := PlanWorktreeName(planA, "SHL-42")
	if wtA != "plan-org-a_aaaa1111aaaa_shl-42" {
		t.Fatalf("wtA = %q", wtA)
	}
	if msg := validate.ValidateWorktreeName(wtA); msg != "" {
		t.Fatalf("ValidateWorktreeName(%q) = %s", wtA, msg)
	}

	thisA, otherA := PlanWorktreeMatches(wtA, planA)
	if !thisA || otherA {
		t.Fatalf("PlanWorktreeMatches(wtA, planA) = (%v, %v), want (true, false)", thisA, otherA)
	}
	thisB, otherB := PlanWorktreeMatches(wtA, planB)
	if thisB || !otherB {
		t.Fatalf("PlanWorktreeMatches(wtA, planB) = (%v, %v), want (false, true)", thisB, otherB)
	}
	// Unqualified branch belongs to neither plan.
	if a, b := PlanWorktreeMatches("plan-shl-42", planA); a || b {
		t.Fatalf("unqualified branch = (%v, %v), want (false, false)", a, b)
	}
	if a, b := PlanWorktreeMatches("261231-ab12-feature", planA); a || b {
		t.Fatalf("fab branch = (%v, %v), want (false, false)", a, b)
	}

	// Pathological max-length org + project compacts deterministically within MaxNameLength.
	longA, err := NewPlanKey(strings.Repeat("a", 63), strings.Repeat("1", 64))
	if err != nil {
		t.Fatalf("longA: %v", err)
	}
	longB, err := NewPlanKey(strings.Repeat("a", 63), strings.Repeat("2", 64))
	if err != nil {
		t.Fatalf("longB: %v", err)
	}
	cA := PlanWorktreeName(longA, "SHL-42")
	cB := PlanWorktreeName(longB, "SHL-42")
	if len(cA) > validate.MaxNameLength || len(cB) > validate.MaxNameLength {
		t.Fatalf("compacted lengths = (%d, %d), max %d", len(cA), len(cB), validate.MaxNameLength)
	}
	if cA == cB {
		t.Fatalf("compacted collision: %q", cA)
	}
	if msg := validate.ValidateWorktreeName(cA); msg != "" {
		t.Fatalf("ValidateWorktreeName(%q) = %s", cA, msg)
	}
	if !strings.Contains(cA, "__") {
		t.Fatalf("expected double-underscore marker in compacted name %q", cA)
	}
	if _, _, ok := ParsePlanWorktreeName(cA); ok {
		t.Fatalf("compacted name %q must not parse as uncompacted", cA)
	}
	if t1, o1 := PlanWorktreeMatches(cA, longA); !t1 || o1 {
		t.Fatalf("compacted match own = (%v, %v), want (true, false)", t1, o1)
	}
	if t2, o2 := PlanWorktreeMatches(cA, longB); t2 || !o2 {
		t.Fatalf("compacted match other = (%v, %v), want (false, true)", t2, o2)
	}
}
