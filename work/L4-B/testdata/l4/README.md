# L4 example inputs (invented values, not RODI data)

One `rodi.report-input.v1` file per vehicle. `_expect` is read only by
`internal/report/rules_test.go` (exact set of recommendation codes and the
overall status at ref date 2026-11-28); `rodi-grade l4` ignores it.

    go run ./cmd/rodi-grade l4 --in testdata/l4 --out out/l4 --ref-date 2026-11-28
