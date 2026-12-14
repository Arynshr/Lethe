# ADR-0016: Decisions on the remaining roadmap

Status: proposed (engineering recommendation).

| Item | Decision | Reason |
|---|---|---|
| kNN template | KILL | The model artifact would contain raw training rows: a new sensitive data class in `models/`, and every old model version would keep forgotten rows. Contradicts the data-class table (SEC-DATA). |
| Ridge / regression task type | PARK | Needs its own metric catalogue, a regression analogue of forget/holdout accuracy, ASR and the hard rules. Largest item, weakest demonstration value; the platform is classification-centred end to end. |
| DB-versioned and user-defined profiles | PARK | File loading + immutable `default@1` already gives versioned, frozen profiles per job. A profile editor adds routes and a way to weaken the approval gate before there is a second consumer. If built: admin-only, immutable, hard rules tighten-only. |
| Attempt-governance table + parameter-change approval | PARK | Linked-repair attempts work and are capped; a second approval flow lands in the most security-critical code for unclear benefit. |
| Tombstone-only repair | PARK | Sound only when no forgotten ID is in `train` (structural). Needs a no-model-change promotion path through the approval transaction (dataset head + `applied_forget_seq` bump). |
| Job-budget-aware scheduling | PARK | No evidence of need beyond count-based admission at dev concurrency 1. |
| Model import | PARK | Needs API write access to `models/` (SEC-ART-06 gives the API write-only datasets/drift/repairs) plus a new untrusted-artifact ingress. |
| Frontend: chart library, wizards | STOP-AND-ASK | New dependencies. |
| Frontend: admin screens (users, workers, strategies) | BUILT (ADR-0017) | Strategies already existed. Users/workers needed two new read routes; secret-handling rules are in ADR-0017 for review. |
| Newton-step, GPU strategies, metrics endpoint, Phase 4 | DEFERRED | As in the roadmap; each needs its own ADR or security exception. |

## ADR-0010 review (artifact bytes, SEC-ART)
Accepted. Writer-only change; the reference loader rejects every structural attack tried (shape/offset amplification,
overlap, oversize header, trailing bytes). Copies are byte-identical.

Finding, now RESOLVED: readers accepted 50,000 tensors and F16/BOOL dtypes, so SEC-ART-02's tensor-count and dtype
allowlist was not enforced at read time. `bounded_load` (header <= 1 MiB, <= 256 tensors, dtypes equal to the writer's
five, rank <= 4, all checked before any tensor is materialised) is now in the three serialization copies and used at every
read site; a test fails if any module imports the unbounded loader. Total bytes remain bounded by the caller's input cap.
Note: 0-d arrays round-trip as shape (1,); irrelevant to models.
