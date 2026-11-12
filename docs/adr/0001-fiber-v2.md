# ADR-0001: Fiber v2 as HTTP framework
- Context: `net/http`-specific security rules vs Fiber (fasthttp). Human-confirmed (C4).
- Decision: Fiber v2 through Phase 2; each SEC-API rule mapped in `docs/lethe_implementation.md` §6.1 and proven by test. v3 needs a new ADR.
- Consequences: buffer-reuse hazards (`Immutable: true`, copy values); Fiber types stay inside `api`/`workerapi`.
