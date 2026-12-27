package mailapi

import (
	"net/http"

	"amplop/internal/infra/httpapi"
)

// The calls below prove that the lint rule failureWithoutCause
// (internal/gorules) still refuses a 5xx without its cause and a 4xx with
// one. Nothing runs them: golangci-lint reads them, and each carries an
// exception. When the rule stops matching one, nolintlint reports its
// exception as unused and the lint run fails. Repair the rule then, and
// keep the exception: make fix deletes an unused one, and the failure with
// it.
func _(err error) {
	_ = httpapi.NewProblem(http.StatusInternalServerError, "", "", "") //nolint:gocritic // The lowest 5xx, without its cause.
	_ = httpapi.NewFailure(nil, http.StatusBadGateway, "", "", "")     //nolint:gocritic // No cause to log.
	_ = httpapi.ServiceBusy(nil)                                       //nolint:gocritic // The same.
	_ = httpapi.NewFailure(err, 499, "", "", "")                       //nolint:gocritic // The highest 4xx, with a cause.
}
