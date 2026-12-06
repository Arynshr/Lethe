// Package api is the only package that touches Fiber types (instructions.md §7).
package api

import (
	"errors"
	"log/slog"
	"net/http"

	"github.com/gofiber/fiber/v2"

	"lethe/contracts"
	"lethe/control-plane/internal/auth"
	"lethe/control-plane/internal/policy"
	"lethe/control-plane/internal/registry"
	"lethe/control-plane/internal/scheduler"
	"lethe/control-plane/internal/store"
	"lethe/control-plane/internal/workerapi"
)

type envelope struct {
	Code      string `json:"code"`
	Message   string `json:"message"`
	RequestID string `json:"request_id"`
}

var messages = map[string]string{
	"invalid_credentials": "invalid credentials", "unauthorized": "authentication required", "forbidden": "not allowed",
	"not_found": "not found", "method_not_allowed": "method not allowed", "validation_failed": "request validation failed",
	"unsupported_media_type": "unsupported media type", "payload_too_large": "payload too large", "conflict": "conflict",
	"stale_attempt": "stale attempt", "hardware_unavailable": "external hardware required: no eligible worker has the required hardware",
	"rate_limited": "too many requests", "admission_rejected": "admission limit reached, retry later",
	"service_unavailable": "service unavailable", "internal": "internal error", "unsupported": "unsupported",
	"invalid_result": "result rejected", "base_moved": "the model's current version changed since this repair was created",
	"plan_denied": "plan denied", "policy_indeterminate": "policy could not decide; denied", "policy_denied": "denied by policy",
	"no_eligible_strategy": "no enabled strategy can satisfy this request", "forgotten_id_reintroduced": "dataset has tombstones; append refused",
	"artifact_corrupt": "artifact checksum mismatch", "max_runtime_exceeded": "max runtime exceeded",
	"duplicate_attempt": "an identical repair attempt already exists", "attempt_budget_exhausted": "repair attempt budget exhausted",
	"strategy_ineligible": "the selected strategy is not eligible for this model",
}

// classify maps any error to a stable code; it is the single place error text is decided (SEC-API-07).
func classify(err error) string {
	var fe *fiber.Error
	switch {
	case errors.Is(err, auth.ErrInvalidCredentials):
		return "invalid_credentials"
	case errors.Is(err, auth.ErrInvalidToken), errors.Is(err, auth.ErrRevokedToken):
		return "unauthorized"
	case errors.Is(err, auth.ErrThrottled), errors.Is(err, auth.ErrBusy):
		return "rate_limited"
	case errors.Is(err, registry.ErrForbidden), errors.Is(err, policy.ErrSelfApproval):
		return "forbidden"
	case errors.Is(err, policy.ErrIndeterminate):
		return "policy_indeterminate"
	case errors.Is(err, policy.ErrDenied):
		return "policy_denied"
	case errors.Is(err, policy.ErrBaseMoved):
		return "base_moved"
	case errors.Is(err, policy.ErrNoStrategy):
		return "no_eligible_strategy"
	case errors.Is(err, policy.ErrDuplicateAttempt):
		return "duplicate_attempt"
	case errors.Is(err, policy.ErrAttemptBudget):
		return "attempt_budget_exhausted"
	case errors.Is(err, policy.ErrStrategyIneligible):
		return "strategy_ineligible"
	case errors.Is(err, store.ErrTombstones):
		return "forgotten_id_reintroduced"
	case errors.Is(err, workerapi.ErrPlanDenied):
		return "plan_denied"
	case errors.Is(err, policy.ErrNotPending):
		return "conflict"
	case errors.Is(err, registry.ErrValidation), errors.Is(err, workerapi.ErrInvalidPayload), errors.Is(err, store.ErrBadCursor),
		errors.Is(err, store.ErrBadKey), errors.Is(err, store.ErrTooSlow), errors.Is(err, errBadRequest):
		return "validation_failed"
	case errors.Is(err, errUnsupportedMedia):
		return "unsupported_media_type"
	case errors.Is(err, store.ErrTooLarge):
		return "payload_too_large"
	case errors.Is(err, store.ErrNotFound):
		return "not_found"
	case errors.Is(err, store.ErrCorrupt):
		return "artifact_corrupt"
	case errors.Is(err, workerapi.ErrStaleAttempt):
		return "stale_attempt"
	case errors.Is(err, workerapi.ErrInvalidResult):
		return "invalid_result"
	case errors.Is(err, workerapi.ErrUnsupported):
		return "unsupported"
	case errors.Is(err, store.ErrConflict), errors.Is(err, registry.ErrIdemMismatch), errors.Is(err, workerapi.ErrOutstandingClaim):
		return "conflict"
	case errors.Is(err, scheduler.ErrAdmission):
		return "admission_rejected"
	case errors.Is(err, scheduler.ErrHardwareUnavailable):
		return "hardware_unavailable"
	case store.IsUnavailable(err):
		return "service_unavailable"
	case errors.As(err, &fe):
		switch fe.Code {
		case http.StatusNotFound:
			return "not_found"
		case http.StatusMethodNotAllowed:
			return "method_not_allowed"
		case http.StatusRequestEntityTooLarge:
			return "payload_too_large"
		case http.StatusUnsupportedMediaType:
			return "unsupported_media_type"
		case http.StatusServiceUnavailable:
			return "service_unavailable"
		case http.StatusBadRequest, http.StatusRequestHeaderFieldsTooLarge, http.StatusRequestURITooLong:
			return "validation_failed"
		}
	}
	return "internal"
}

// errorHandler is Fiber's ErrorHandler and the central mapper.
func errorHandler(enums contracts.Enums, log *slog.Logger) fiber.ErrorHandler {
	return func(c *fiber.Ctx, err error) error {
		code := classify(err)
		spec, ok := enums.Errors[code]
		if !ok {
			code, spec = "internal", enums.Errors["internal"]
		}
		if code == "internal" {
			log.Error("request.error", "request_id", rid(c), "route", c.Route().Path, "err_type", errType(err))
		}
		if code == "payload_too_large" {
			c.Set(fiber.HeaderConnection, "close") // do not parse an unread oversize body as the next request
		}
		return c.Status(spec.HTTP).JSON(envelope{Code: code, Message: messages[code], RequestID: rid(c)})
	}
}

func errType(err error) string {
	var fe *fiber.Error
	if errors.As(err, &fe) {
		return "fiber.Error"
	}
	return "other"
}

var (
	errBadRequest       = errors.New("bad request")
	errUnsupportedMedia = errors.New("unsupported media type")
)
