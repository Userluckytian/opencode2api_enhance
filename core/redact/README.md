# core/redact — provenance

Copied from [yetone/magpie](https://github.com/yetone/magpie) at commit
`59f2927197f8d026fa14d404f918fc1ae0823100` (2026-12-23):

- `internal/redact` → `core/redact` (MIT, see `LICENSE`)
- `internal/lazyre` → `core/lazyre` (MIT)
- `internal/steady` → `core/steady` (MIT)

Production files only (magpie's tests are not copied). Local changes:

1. Import paths point to `github.com/6Kmfi6HP/opencode2api/core/...`.
2. Go 1.22 compatibility: `strings.SplitSeq`/`FieldsSeq` → `strings.Split`/`Fields`,
   and `slices.Sorted(maps.Keys(m))` → a local `sortedMapKeys` helper.
3. No behavioral changes to masking rules, placeholder generation or restore.

Used by `core/redaction` (O2A's configuration/API adapter). Keep this notice and
`LICENSE` when updating the copied files.