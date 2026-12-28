package httpapi

import (
	"context"
	"net/http"
	"strconv"

	"github.com/danielgtaylor/huma/v2"
)

// registerHealth adds the health operations.
func registerHealth(api *API) {
	registerGetHealth(api)
	registerGetReady(api)
}

// healthOperation is the ID of the one operation that never answers 503
// updating.
const healthOperation = "getHealth"

const healthPath = "/health"

type healthStatus struct {
	Status string `json:"status" enum:"ok"`
}

// registerGetHealth adds the process-health check.
func registerGetHealth(api *API) {
	huma.Register(api.Public(), huma.Operation{
		OperationID:   healthOperation,
		Method:        http.MethodGet,
		Path:          healthPath,
		Summary:       "Check Health",
		Tags:          []string{tagHealth},
		Description:   "Answers while this process runs, also while it updates the database or stops. It does not check the database.",
		DefaultStatus: http.StatusOK,
	}, handleGetHealth)
}

// handleGetHealth reports that this process can answer HTTP requests.
func handleGetHealth(_ context.Context, _ *struct{}) (*Output[healthStatus], error) {
	return Data(healthStatus{Status: "ok"}), nil
}

const readyPath = "/ready"

type readyStatus struct {
	Status string `json:"status" enum:"ready"`
}

// registerGetReady adds the readiness check.
func registerGetReady(api *API) {
	responses := api.ProblemResponses(http.StatusServiceUnavailable)
	unavailable := responses[strconv.Itoa(http.StatusServiceUnavailable)]
	unavailable.Description = "This copy of amplop is stopping."
	unavailable.Content[ProblemContentType].Example = stoppingProblem()

	huma.Register(api.Public(), huma.Operation{
		OperationID:   "getReady",
		Method:        http.MethodGet,
		Path:          readyPath,
		Summary:       "Check Readiness",
		Tags:          []string{tagHealth},
		Description:   "Answers 200 from the end of this copy's start until it is asked to stop, and 503 before and after. It does not check the database.",
		DefaultStatus: http.StatusOK,
		Responses:     responses,
	}, api.handleGetReady)
}

const stoppingType = ProblemPrefix + "stopping"

// stoppingProblem returns the 503 of the ready check on a copy that is
// stopping.
func stoppingProblem() *Problem {
	return NewProblem(http.StatusServiceUnavailable, stoppingType, "Stopping", "This copy of amplop is stopping.")
}

// handleGetReady reports that this copy takes requests.
func (a *API) handleGetReady(context.Context, *struct{}) (*Output[readyStatus], error) {
	switch {
	case a.updating:
		return nil, retryLater(updatingProblem())
	case a.stopping.Load():
		return nil, retryLater(stoppingProblem())
	}
	return Data(readyStatus{Status: "ready"}), nil
}

// retryLater returns p with the Retry-After of a copy that is not ready.
func retryLater(p *Problem) error {
	return huma.ErrorWithHeaders(p, http.Header{RetryAfterHeader: {RetryAfterSeconds(notReadyRetry)}})
}
