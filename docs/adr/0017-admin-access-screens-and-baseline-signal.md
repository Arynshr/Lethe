# ADR-0017: Admin access screens, baseline-degradation signal, UI e2e job

Status: accepted by engineering delegation; human confirmation required (two new read routes, migration 0010, CI job).

## 1. Access screens (users and workers)
Strategy enable/disable already existed. Users and workers had create/revoke/rotate routes but **no list route**, so a usable
screen needed two new read-only routes (stop-and-ask):
- `GET /v1/users` (admin): id, email, role, enabled, system, created_at. Never a hash. Emails are PII and appear only here.
- `GET /v1/workers` (admin): identity, reported hardware hints, last seen, revoked flag. Never any token material.
Both are keyset-paginated (limit <= 200), admin-only (viewer/operator 403, anonymous 401, worker token 401), and tested to
contain no credential-shaped strings.
The Access screen follows each list's next cursor so records beyond the first page remain reachable.

Browser handling of secrets (the design to review):
1. A worker token (create or rotate response) lives only in component state, in a read-only input, with an explicit
   "I have stored it" dismissal. It is dropped on dismiss and on unmount (navigation, sign-out). Never in storage, a URL, the
   console, an error message or a list. No clipboard automation (a token left in the clipboard is a leak); copy by selection.
2. A new user's password is typed into a `type=password`, `autocomplete=new-password` field and **cleared synchronously when the
   form is submitted**, before the request settles, whether it succeeds or fails. The UI never keeps, echoes or stores it.
   Server-generated one-time passwords would be stronger but are a new secret flow, deliberately not introduced.
3. Rotate and revoke need a second click (they take effect immediately: the running worker is rejected on its next call).
4. Not offered because no API exists: changing a role, disabling a user, resetting a password. The page says so.
5. Hiding the page from non-admins is cosmetic; the server enforces every action.
Residual risk accepted: the admin's browser briefly holds a token or a password. This matches what login already does with a
password; a compromised browser session already holds the admin JWT, which can create the same worker or user.

## 2. Baseline-degradation signal for drift
For a labelled batch the server computes a Wilson 95% upper bound of the current model's batch accuracy (from accuracy and n;
the worker reports no interval to trust) and flags `degraded` when that bound is more than `BaselineDropMargin` = 5 points
below the model version's frozen baseline test accuracy. The margin is a platform constant, like the exactness tolerance.
- Degradation is a signal, never a rollback reason by itself: it yields `review` unless the paired current-vs-target
  comparison independently shows the target is better. It can never create a forget request (the ADR-0015 invariant tests
  were extended).
- No baseline, an unlabelled batch, a batch under 30 rows or an invalid baseline value: no signal, columns stay NULL.
  An invalid stored accuracy is rejected before writing the drift event so completion cannot violate migration 0010's check.
- Migration 0010: `baseline_accuracy`, `baseline_degraded` (nullable). Shown in the Drift panel.
- Limit: a point baseline from one frozen split; if the deployment distribution legitimately differs from the test split this
  will flag, which is the intended conservative behaviour (review, not action).

## 3. CI
`ui-e2e` is a separate job (`make demo-ui` against a real server, worker and Postgres, Chromium via Playwright). It was written
without being run on a runner that has browsers, so keep it out of the required checks until green once. Pins verified:
`upload-artifact` v4.6.2 resolved with `git ls-remote`.
