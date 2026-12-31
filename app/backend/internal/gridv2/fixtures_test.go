package gridv2

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func fixturesRoot(t *testing.T) string {
	t.Helper()
	return filepath.Join("..", "..", "..", "..", "configs", "fixtures", "grid-v2")
}

func readFixtureJSON(t *testing.T, name string, dst any) []byte {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(fixturesRoot(t), name))
	if err != nil {
		t.Fatalf("read fixture %s: %v", name, err)
	}
	if dst != nil {
		if err := json.Unmarshal(raw, dst); err != nil {
			t.Fatalf("unmarshal fixture %s: %v", name, err)
		}
	}
	return raw
}

func TestSharedFixtures_Manifest(t *testing.T) {
	var manifest struct {
		ContractVersion    int               `json:"contract_version"`
		APIVersion         HealthAPIVersion  `json:"api_version"`
		SchemaVersion      int               `json:"schema_version"`
		PublicIDAlphabet   string            `json:"public_id_alphabet"`
		PublicIDBodyLength int               `json:"public_id_body_length"`
		Files              map[string]string `json:"files"`
		Routes             []struct {
			Method        string `json:"method"`
			Path          string `json:"path"`
			SuccessStatus int    `json:"success_status"`
		} `json:"routes"`
	}
	readFixtureJSON(t, "manifest.json", &manifest)

	if manifest.ContractVersion != APIVersionCurrent {
		t.Fatalf("manifest contract_version = %d, want %d", manifest.ContractVersion, APIVersionCurrent)
	}
	if manifest.APIVersion != CurrentAPIVersionInfo() {
		t.Fatalf("manifest api_version = %+v, want %+v", manifest.APIVersion, CurrentAPIVersionInfo())
	}
	if manifest.SchemaVersion != SchemaVersionCurrent {
		t.Fatalf("manifest schema_version = %d, want %d", manifest.SchemaVersion, SchemaVersionCurrent)
	}
	if manifest.PublicIDAlphabet != CrockfordLowerAlphabet || manifest.PublicIDBodyLength != PublicIDBodyLen {
		t.Fatalf("manifest public ID rules mismatch")
	}
	if len(manifest.Routes) < 20 {
		t.Fatalf("expected full route catalog in manifest, got %d", len(manifest.Routes))
	}
	for name, rel := range manifest.Files {
		full := filepath.Join("..", "..", "..", "..", rel)
		if _, err := os.Stat(full); err != nil {
			t.Fatalf("manifest file %s (%s) missing: %v", name, rel, err)
		}
	}
}

func TestSharedFixtures_IDs(t *testing.T) {
	var fx struct {
		PublicIDs struct {
			Valid []struct {
				Kind string `json:"kind"`
				ID   string `json:"id"`
			} `json:"valid"`
			Invalid []struct {
				Kind   string `json:"kind"`
				ID     string `json:"id"`
				Reason string `json:"reason"`
			} `json:"invalid"`
		} `json:"public_ids"`
		PaneIDs struct {
			Valid   []string `json:"valid"`
			Invalid []struct {
				ID     string `json:"id"`
				Reason string `json:"reason"`
			} `json:"invalid"`
		} `json:"pane_ids"`
		OpIDs struct {
			Valid   []string `json:"valid"`
			Invalid []struct {
				ID     string `json:"id"`
				Reason string `json:"reason"`
			} `json:"invalid"`
		} `json:"op_ids"`
		PlanKeys struct {
			Valid []struct {
				PlanKey     string `json:"plan_key"`
				OrgSlug     string `json:"org_slug"`
				ProjectSlug string `json:"project_slug"`
			} `json:"valid"`
			Invalid []struct {
				PlanKey string `json:"plan_key"`
				Reason  string `json:"reason"`
			} `json:"invalid"`
		} `json:"plan_keys"`
	}
	readFixtureJSON(t, "ids.json", &fx)

	for _, tc := range fx.PublicIDs.Valid {
		kind, err := ParsePublicIDKind(tc.Kind)
		if err != nil {
			t.Fatalf("valid kind %q: %v", tc.Kind, err)
		}
		if err := ValidatePublicID(kind, tc.ID); err != nil {
			t.Errorf("valid %s id %q rejected: %v", tc.Kind, tc.ID, err)
		}
	}
	for _, tc := range fx.PublicIDs.Invalid {
		kind, err := ParsePublicIDKind(tc.Kind)
		if err != nil {
			t.Fatalf("invalid kind %q: %v", tc.Kind, err)
		}
		if err := ValidatePublicID(kind, tc.ID); err == nil {
			t.Errorf("invalid %s id %q (%s) unexpectedly accepted", tc.Kind, tc.ID, tc.Reason)
		}
	}
	for _, id := range fx.PaneIDs.Valid {
		if err := ValidatePaneID(id); err != nil {
			t.Errorf("valid pane id %q rejected: %v", id, err)
		}
	}
	for _, tc := range fx.PaneIDs.Invalid {
		if err := ValidatePaneID(tc.ID); err == nil {
			t.Errorf("invalid pane id %q (%s) unexpectedly accepted", tc.ID, tc.Reason)
		}
	}
	for _, id := range fx.OpIDs.Valid {
		if err := ValidateOpID(id); err != nil {
			t.Errorf("valid op id %q rejected: %v", id, err)
		}
	}
	for _, tc := range fx.OpIDs.Invalid {
		if err := ValidateOpID(tc.ID); err == nil {
			t.Errorf("invalid op id %q (%s) unexpectedly accepted", tc.ID, tc.Reason)
		}
	}
	for _, tc := range fx.PlanKeys.Valid {
		org, proj, err := ParsePlanKey(tc.PlanKey)
		if err != nil || org != tc.OrgSlug || proj != tc.ProjectSlug {
			t.Errorf("ParsePlanKey(%q) = (%q, %q, %v), want (%q, %q, nil)", tc.PlanKey, org, proj, err, tc.OrgSlug, tc.ProjectSlug)
		}
	}
	for _, tc := range fx.PlanKeys.Invalid {
		if err := ValidatePlanKey(tc.PlanKey); err == nil {
			t.Errorf("invalid plan_key %q (%s) unexpectedly accepted", tc.PlanKey, tc.Reason)
		}
	}
}

func TestSharedFixtures_Addresses(t *testing.T) {
	var fx struct {
		FormatValid []struct {
			Name                 string `json:"name"`
			Origin               string `json:"origin"`
			TabID                string `json:"tab_id"`
			ExpectedCanonicalURL string `json:"expected_canonical_url"`
			ExpectedDisplay      string `json:"expected_display"`
		} `json:"format_valid"`
		FormatInvalid []struct {
			Name   string `json:"name"`
			Origin string `json:"origin"`
			TabID  string `json:"tab_id"`
		} `json:"format_invalid"`
		ParseValid []struct {
			URL            string `json:"url"`
			ExpectedOrigin string `json:"expected_origin"`
			ExpectedTabID  string `json:"expected_tab_id"`
		} `json:"parse_valid"`
		ParseInvalid []struct {
			URL    string `json:"url"`
			Reason string `json:"reason"`
		} `json:"parse_invalid"`
	}
	readFixtureJSON(t, "addresses.json", &fx)

	for _, tc := range fx.FormatValid {
		t.Run("format_valid/"+tc.Name, func(t *testing.T) {
			addr, err := FormatTabAddress(tc.Origin, tc.TabID)
			if err != nil {
				t.Fatalf("FormatTabAddress(%q, %q) error: %v", tc.Origin, tc.TabID, err)
			}
			if addr.CanonicalURL != tc.ExpectedCanonicalURL {
				t.Fatalf("CanonicalURL = %q, want %q", addr.CanonicalURL, tc.ExpectedCanonicalURL)
			}
			if addr.Display() != tc.ExpectedDisplay {
				t.Fatalf("Display() = %q, want %q", addr.Display(), tc.ExpectedDisplay)
			}
		})
	}
	for _, tc := range fx.FormatInvalid {
		t.Run("format_invalid/"+tc.Name, func(t *testing.T) {
			if addr, err := FormatTabAddress(tc.Origin, tc.TabID); err == nil {
				t.Fatalf("FormatTabAddress(%q, %q) unexpectedly succeeded: %+v", tc.Origin, tc.TabID, addr)
			}
		})
	}
	for _, tc := range fx.ParseValid {
		origin, tabID, err := ParseCanonicalTabURL(tc.URL)
		if err != nil {
			t.Errorf("ParseCanonicalTabURL(%q) error: %v", tc.URL, err)
			continue
		}
		if origin != tc.ExpectedOrigin || tabID != tc.ExpectedTabID {
			t.Errorf("ParseCanonicalTabURL(%q) = (%q, %q), want (%q, %q)", tc.URL, origin, tabID, tc.ExpectedOrigin, tc.ExpectedTabID)
		}
	}
	for _, tc := range fx.ParseInvalid {
		if o, id, err := ParseCanonicalTabURL(tc.URL); err == nil {
			t.Errorf("ParseCanonicalTabURL(%q) (%s) unexpectedly succeeded: (%q, %q)", tc.URL, tc.Reason, o, id)
		}
	}
}

func TestSharedFixtures_APIVersion(t *testing.T) {
	var fx struct {
		ServerInfo   HealthAPIVersion `json:"server_info"`
		RequestCases []struct {
			Name           string   `json:"name"`
			Method         string   `json:"method"`
			Path           string   `json:"path"`
			Headers        []string `json:"headers"`
			ExpectedStatus int      `json:"expected_status"`
			ExpectedCode   string   `json:"expected_code"`
		} `json:"request_cases"`
		CompatibilityCases []struct {
			Name               string           `json:"name"`
			ClientMin          int              `json:"client_min"`
			ClientMax          int              `json:"client_max"`
			Server             HealthAPIVersion `json:"server"`
			ExpectOK           bool             `json:"expect_ok"`
			ExpectedNegotiated int              `json:"expected_negotiated"`
		} `json:"compatibility_cases"`
	}
	readFixtureJSON(t, "api-version.json", &fx)

	if fx.ServerInfo != CurrentAPIVersionInfo() {
		t.Fatalf("server_info = %+v, want %+v", fx.ServerInfo, CurrentAPIVersionInfo())
	}

	for _, tc := range fx.RequestCases {
		t.Run("req/"+tc.Name, func(t *testing.T) {
			h := http.Header{}
			for _, v := range tc.Headers {
				h.Add(HeaderAPIVersion, v)
			}
			status, apiErr := NegotiateAPIVersionRequest(tc.Method, tc.Path, h)
			if status != tc.ExpectedStatus {
				t.Fatalf("status = %d, want %d (err=%+v)", status, tc.ExpectedStatus, apiErr)
			}
			if tc.ExpectedStatus == 0 {
				if apiErr != nil {
					t.Fatalf("expected nil APIError, got %+v", apiErr)
				}
				return
			}
			if apiErr == nil || string(apiErr.Code) != tc.ExpectedCode {
				t.Fatalf("APIError = %+v, want code %q", apiErr, tc.ExpectedCode)
			}
		})
	}

	for _, tc := range fx.CompatibilityCases {
		t.Run("compat/"+tc.Name, func(t *testing.T) {
			got, err := CheckAPIVersionCompatibility(tc.ClientMin, tc.ClientMax, tc.Server)
			if tc.ExpectOK {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				if got != tc.ExpectedNegotiated {
					t.Fatalf("negotiated = %d, want %d", got, tc.ExpectedNegotiated)
				}
			} else if err == nil {
				t.Fatalf("expected incompatibility error, got negotiated=%d", got)
			}
		})
	}
}

func assertNoForbiddenKeys(t *testing.T, v any, forbidden map[string]bool, path string) {
	t.Helper()
	switch x := v.(type) {
	case map[string]any:
		for k, val := range x {
			if forbidden[k] {
				t.Errorf("forbidden private/legacy key %q found at %s", k, path+"."+k)
			}
			assertNoForbiddenKeys(t, val, forbidden, path+"."+k)
		}
	case []any:
		for _, item := range x {
			assertNoForbiddenKeys(t, item, forbidden, path+"[]")
		}
	}
}

func TestSharedFixtures_Workspace(t *testing.T) {
	var fx struct {
		WithOrigin           ReconciledWorkspace `json:"with_origin"`
		WithoutOrigin        ReconciledWorkspace `json:"without_origin"`
		ForbiddenPrivateKeys []string            `json:"forbidden_private_keys"`
	}
	raw := readFixtureJSON(t, "workspace.json", &fx)

	// Audit zero private/legacy keys anywhere in workspace.json.
	var generic map[string]any
	if err := json.Unmarshal(raw, &generic); err != nil {
		t.Fatal(err)
	}
	forbidden := make(map[string]bool, len(fx.ForbiddenPrivateKeys))
	for _, k := range fx.ForbiddenPrivateKeys {
		forbidden[k] = true
	}
	delete(generic, "forbidden_private_keys")
	assertNoForbiddenKeys(t, generic, forbidden, "workspace")

	// Validate with_origin workspace invariants.
	if fx.WithOrigin.Workspace == nil {
		t.Fatal("with_origin.workspace is nil")
	}
	if err := ValidateWorkspaceDoc(*fx.WithOrigin.Workspace); err != nil {
		t.Fatalf("ValidateWorkspaceDoc(with_origin) error: %v", err)
	}
	derived := DeriveSelection(*fx.WithOrigin.Workspace)
	if !reflect.DeepEqual(derived, fx.WithOrigin.Selection) {
		t.Fatalf("derived selection = %+v, want %+v", derived, fx.WithOrigin.Selection)
	}

	releasePage := fx.WithOrigin.Workspace.Pages["pg_3mx8k4qp9w2d"]
	if IsSoloPage(releasePage) {
		t.Fatalf("Release page should not be solo")
	}
	if tl := TopLeftPane(releasePage.Layout); tl == nil || tl.ID != "pane_01JXYZ00000000000000000001" {
		t.Fatalf("TopLeftPane(Release) = %+v", tl)
	}
	if len(AllTabIDs(releasePage.Layout)) != 4 {
		t.Fatalf("AllTabIDs(Release) = %v, want 4", AllTabIDs(releasePage.Layout))
	}
	if p := FindPaneByTab(releasePage.Layout, "tab_5dq9g4k8ns3a"); p == nil || p.ID != "pane_01JXYZ00000000000000000002" {
		t.Fatalf("FindPaneByTab(settings) = %+v", p)
	}

	scratchPage := fx.WithOrigin.Workspace.Pages["pg_6rv2t8yn4h5c"]
	if !IsSoloPage(scratchPage) {
		t.Fatalf("Scratch page should be solo")
	}

	// Validate without_origin workspace invariants (no canonical_url exposed).
	if fx.WithoutOrigin.Workspace == nil {
		t.Fatal("without_origin.workspace is nil")
	}
	if err := ValidateWorkspaceDoc(*fx.WithoutOrigin.Workspace); err != nil {
		t.Fatalf("ValidateWorkspaceDoc(without_origin) error: %v", err)
	}
	for id, tab := range fx.WithoutOrigin.Workspace.Tabs {
		if tab.CanonicalURL != "" {
			t.Fatalf("without_origin tab %s has unexpected canonical_url %q", id, tab.CanonicalURL)
		}
		if tab.Address().Display() != id {
			t.Fatalf("without_origin tab %s Display() = %q, want %q", id, tab.Address().Display(), id)
		}
	}
}

func TestSharedFixtures_Operations(t *testing.T) {
	var fx struct {
		UpdateWorkspace    struct{ Request UpdateWorkspaceReq } `json:"update_workspace"`
		SelectTab          struct{ Request SelectReq }          `json:"select_tab"`
		SelectPage         struct{ Request SelectReq }          `json:"select_page"`
		CreatePageSolo     struct{ Request CreatePageReq }      `json:"create_page_solo"`
		ReorderPages       struct{ Request ReorderPagesReq }    `json:"reorder_pages"`
		UpdatePage         struct{ Request UpdatePageReq }      `json:"update_page"`
		SetSplitWeights    struct{ Request SetSplitWeightsReq } `json:"set_split_weights"`
		ClosePage          struct{ Request ClosePageReq }       `json:"close_page"`
		CreateTabSolo      struct{ Request CreateTabReq }       `json:"create_tab_solo"`
		CreateTabTopLeft   struct{ Request CreateTabReq }       `json:"create_tab_top_left"`
		CreateTabFocused   struct{ Request CreateTabReq }       `json:"create_tab_focused"`
		CreateTabPane      struct{ Request CreateTabReq }       `json:"create_tab_pane"`
		UpdateTab          struct{ Request UpdateTabReq }       `json:"update_tab"`
		SplitTab           struct{ Request SplitTabReq }        `json:"split_tab"`
		MoveTabPageTopLeft struct{ Request MoveTabReq }         `json:"move_tab_to_page_top_left"`
		MoveTabNewPage     struct{ Request MoveTabReq }         `json:"move_tab_to_new_page"`
		MoveTabPane        struct{ Request MoveTabReq }         `json:"move_tab_to_tab_pane"`
		MoveTabSplit       struct{ Request MoveTabReq }         `json:"move_tab_to_split_tab"`
		CloseTab           struct {
			Request                CloseTabReq             `json:"request"`
			ExpectedBindingCleanup TabBindingCleanupResult `json:"expected_binding_cleanup"`
		} `json:"close_tab"`
		RespawnTab        struct{ Request RespawnTabReq }         `json:"respawn_tab"`
		ResolveTab        struct{ Response ResolvedTab }          `json:"resolve_tab"`
		OpLookup          struct{ Response OpLookupResp }         `json:"op_lookup"`
		BindPlan          struct{ Request BindPlanReq }           `json:"bind_plan"`
		UnbindPlan        struct{ Request UnbindPlanReq }         `json:"unbind_plan"`
		SetPlanOperator   struct{ Request SetPlanOperatorReq }    `json:"set_plan_operator"`
		ClearPlanOperator struct{ Request SetPlanOperatorReq }    `json:"clear_plan_operator"`
		SetHostOperator   struct{ Request SetHostOperatorReq }    `json:"set_host_operator"`
		ClearHostOperator struct{ Request SetHostOperatorReq }    `json:"clear_host_operator"`
		ListPlanBindings  struct{ Response ListPlanBindingsResp } `json:"list_plan_bindings"`
	}
	readFixtureJSON(t, "operations.json", &fx)

	if err := ValidateNewTabSpec(fx.CreatePageSolo.Request.Tab); err != nil {
		t.Fatalf("create_page_solo tab invalid: %v", err)
	}
	for name, req := range map[string]CreateTabReq{
		"solo":     fx.CreateTabSolo.Request,
		"top_left": fx.CreateTabTopLeft.Request,
		"focused":  fx.CreateTabFocused.Request,
		"tab_pane": fx.CreateTabPane.Request,
	} {
		if err := ValidatePlacement(req.Placement); err != nil {
			t.Errorf("create_tab_%s placement invalid: %v", name, err)
		}
		if err := ValidateNewTabSpec(req.Tab); err != nil {
			t.Errorf("create_tab_%s tab invalid: %v", name, err)
		}
		if err := ValidateOpID(req.OpID); err != nil {
			t.Errorf("create_tab_%s op_id invalid: %v", name, err)
		}
	}

	if err := ValidateNewTabSpec(fx.SplitTab.Request.Tab); err != nil {
		t.Fatalf("split_tab tab invalid: %v", err)
	}
	if _, err := ParseSplitDir(string(fx.SplitTab.Request.Dir)); err != nil {
		t.Fatalf("split_tab dir invalid: %v", err)
	}

	for name, req := range map[string]MoveTabReq{
		"page_top_left": fx.MoveTabPageTopLeft.Request,
		"new_page":      fx.MoveTabNewPage.Request,
		"tab_pane":      fx.MoveTabPane.Request,
		"split_tab":     fx.MoveTabSplit.Request,
	} {
		if err := ValidateMoveTarget(req.Target); err != nil {
			t.Errorf("move_tab_%s target invalid: %v", name, err)
		}
		if req.TargetHostID != "" {
			if err := ValidateHostID(req.TargetHostID); err != nil {
				t.Errorf("move_tab_%s target_host_id invalid: %v", name, err)
			}
		}
	}

	if len(fx.CloseTab.ExpectedBindingCleanup.ClearedOperatorPlanKeys) != 1 {
		t.Fatalf("close_tab expected_binding_cleanup mismatch")
	}
	if err := ValidateHostID(fx.ResolveTab.Response.HostID); err != nil {
		t.Fatalf("resolve_tab host_id: %v", err)
	}
	if _, _, err := ParseCanonicalTabURL(fx.ResolveTab.Response.CanonicalURL); err != nil {
		t.Fatalf("resolve_tab canonical_url: %v", err)
	}
	if _, err := ParseOpLookupStatus(string(fx.OpLookup.Response.Status)); err != nil {
		t.Fatalf("op_lookup status: %v", err)
	}

	if err := ValidatePlanKey(fx.BindPlan.Request.PlanKey); err != nil {
		t.Fatalf("bind_plan plan_key: %v", err)
	}
	if err := ValidateTabID(fx.BindPlan.Request.OperatorTabID); err != nil {
		t.Fatalf("bind_plan operator_tab_id: %v", err)
	}
	if err := ValidatePlanKey(fx.UnbindPlan.Request.PlanKey); err != nil {
		t.Fatalf("unbind_plan plan_key: %v", err)
	}
	if err := ValidateTabID(fx.SetPlanOperator.Request.OperatorTabID); err != nil {
		t.Fatalf("set_plan_operator tab_id: %v", err)
	}
	if fx.ClearPlanOperator.Request.OperatorTabID != "" {
		t.Fatalf("clear_plan_operator must have empty operator_tab_id")
	}
	if err := ValidateTabID(fx.SetHostOperator.Request.OperatorTabID); err != nil {
		t.Fatalf("set_host_operator tab_id: %v", err)
	}
	if fx.ClearHostOperator.Request.OperatorTabID != "" {
		t.Fatalf("clear_host_operator must have empty operator_tab_id")
	}
	for _, b := range fx.ListPlanBindings.Response.Bindings {
		if err := ValidatePlanBinding(b); err != nil {
			t.Errorf("list_plan_bindings binding invalid: %v", err)
		}
	}
	for _, l := range fx.ListPlanBindings.Response.IssueLinks {
		if err := ValidatePlanIssueLink(l); err != nil {
			t.Errorf("list_plan_bindings issue_link invalid: %v", err)
		}
	}
}

func TestSharedFixtures_Errors(t *testing.T) {
	var fx struct {
		Cases []struct {
			HTTPStatus int      `json:"http_status"`
			Body       APIError `json:"body"`
		} `json:"cases"`
	}
	readFixtureJSON(t, "errors.json", &fx)

	seenCodes := make(map[ErrorCode]bool, len(fx.Cases))
	for _, tc := range fx.Cases {
		code, err := ParseErrorCode(string(tc.Body.Code))
		if err != nil {
			t.Errorf("ParseErrorCode(%q) error: %v", tc.Body.Code, err)
			continue
		}
		if got := code.HTTPStatus(); got != tc.HTTPStatus {
			t.Errorf("code %q HTTPStatus() = %d, want %d", code, got, tc.HTTPStatus)
		}
		if tc.Body.Error == "" {
			t.Errorf("code %q has empty error message", code)
		}
		seenCodes[code] = true
	}

	// Ensure every closed ErrorCode is covered in errors.json.
	allCodes := []ErrorCode{
		ErrCodeInvalidRequest,
		ErrCodeInvalidAPIVersion,
		ErrCodeUnauthorized,
		ErrCodeNotFound,
		ErrCodeRevConflict,
		ErrCodeIdempotencyConflict,
		ErrCodeActiveWorkConfirmationRequired,
		ErrCodePlanAlreadyBound,
		ErrCodeStaleTarget,
		ErrCodeCrossHostMoveForbidden,
		ErrCodeForeignTab,
		ErrCodeIncompatibleAPIVersion,
		ErrCodeIncompatibleSchemaVersion,
		ErrCodeStoreCorrupt,
		ErrCodeIDReservationExhausted,
		ErrCodeEngineUnavailable,
	}
	for _, c := range allCodes {
		if !seenCodes[c] {
			t.Errorf("ErrorCode %q missing from configs/fixtures/grid-v2/errors.json", c)
		}
	}
}
