# Upstream convergence — Gatus

- Official upstream: https://github.com/TwiN/gatus
- Genuine maintained fork: https://github.com/X1pheR/gatus
- Baseline: v5.38.0 (d255d0cd4d69ce818574cfdb3a7e82407e6559d7)
- Existing upstream contribution: PR #1718 at 376b2a2366838f2186abee72b1ba1bad2b975fa4; no duplicate upstream PR.
- Scope: temporary backport only. No replacement monitoring service.
- Exit: adopt immutable official upstream artifact after the fix is released and persisted-state restart/reload tests plus deployment and rollback acceptance pass.
- Validation: real SQLite persisted success two hours old with a one-hour interval; baseline fails the two-second assertion; candidate detects overdue heartbeat immediately. First-ever endpoints and post-first-tick cadence retain upstream semantics.
- Production: official v5.38.0 remains installed; no downstream artifact has been accepted or deployed.

<!-- SDLC-UPSTREAM-REGISTER:1 -->
```json
{
  "schema_version": 1,
  "upstream": "TwiN/gatus",
  "baseline": "v5.38.0",
  "patches": [
    {
      "id": "GATUS-P01",
      "kind": "upstream",
      "scope": "Seed initial external endpoint heartbeat deadline from latest persisted receipt after restart/reload, using upstream PR #1718.",
      "local_commits": [
        "33b1a0aef35c4ba83b397170e1ffb6eb1e04d47f"
      ],
      "checked_on": "2026-12-12",
      "issue": "https://github.com/TwiN/gatus/issues/1237",
      "pr": "https://github.com/TwiN/gatus/pull/1718",
      "pr_state": "open"
    },
    {
      "id": "GATUS-D01",
      "kind": "distribution",
      "scope": "Temporary fork-only versioned GHCR amd64/arm64 release workflow and removal of upstream mutable alias and Docker Hub publication workflows; retain native test gate.",
      "local_commits": [
        "f50b26da1033015e7a2d091e39b642ca9c1778ab"
      ],
      "checked_on": "2026-12-12",
      "temporary": true,
      "depends_on": [
        "GATUS-P01"
      ],
      "exit_when": "Adopt official immutable artifact after upstream heartbeat correction and persisted-state restart/deployment acceptance; retire downstream distribution."
    }
  ]
}
```
