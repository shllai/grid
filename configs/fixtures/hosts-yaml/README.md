# Shared `hosts.yaml` Cross-Language Fixtures

This directory holds the shared fixture suites exercised by both Go (`app/backend/internal/hosts`) and Electron (`app/desktop/src/hosts-yaml.ts`).

## Version 2 Shared Suite (`v2-cases.json`)

`v2-cases.json` and the `v2-*.yaml` files define the contract for `docs/specs/hosts.md#shared-registry-format-version-2`:

- `parse_valid`: valid v2 documents (verified hosts with `default_host` and `cache`, offline unverified entries without `host_id`, duplicate cached display labels, cache loss, dangling `default_host`, Go 4-space indentation, empty lists, quoted scalars/comments).
- `parse_invalid`: rejected documents (embedded URL credentials, forbidden credential keys anywhere, remote HTTP, loopback HTTP/HTTPS, non-canonical origins, invalid `host_id` / `default_host` / `cache` keys, duplicate `url` or `host_id`, unknown v2 fields, tabs/malformed YAML, unsupported schema versions including `version: 0`, `version: 3`, and missing version).
- `legacy_import`: safe v1 import cases (direct HTTPS entries preserved as unverified v2 entries; remote HTTP and loopback/SSH records dropped and surfaced in `legacy_issues`; legacy `default_host` kept visible for review without retargeting commands and resolved only when unambiguous and verified; credential-bearing v1 files rejected without modifying disk).
- `lookups`: selector resolution (`host_id`, `url`, bare `*.ts.net`, unambiguous verified label, ambiguous duplicate label rejection, unverified host label rejection, cache-loss resilience, dangling default rejection, unresolved legacy default fail-closed rejection).
- `mutations`: atomic read-modify-write invariants (offline add, verified add, verify offline entry, identity mismatch rejection, confirmed identity replacement clearing `default_host`, explicit URL change verified with same `host_id`, URL change rejected on identity mismatch / URL collision / remote HTTP, `host_id` collision, cache refresh reflecting cleared values, `default_host` set/clear/remove, mixed-version `version: 3` and corrupt-file non-overwrite safety).

## Legacy Version 1 Suite (`cases.json`)

`cases.json` and the three `v1-*.yaml` files are retained during the parallel Go/Electron cutover wave so existing v1 desktop tests remain green until Electron switches to `v2-cases.json`.
