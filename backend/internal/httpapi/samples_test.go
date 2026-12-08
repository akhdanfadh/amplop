package httpapi

import (
	"context"
	"net/http"
	"strconv"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humagin"
	"github.com/gin-gonic/gin"

	"amplop/internal/util/access"
)

// The sample operations' paths, one per kind of operation.
const (
	samplePublicReadPath  = "/test/public-read"
	samplePublicWritePath = "/test/public-write"
	sampleEnrollmentPath  = "/test/enrollment-read"
	sampleMemberPath      = "/test/member-items/{id}"
	sampleAdminPath       = "/test/admin-write"
	sampleRedirectPath    = "/test/redirect"
)

// sampleTag groups the sample operations.
const sampleTag = "Samples"

// The sample operations' own problem types.
const (
	sampleRefusedType   = problemPrefix + "sample-refused"
	sampleWrongType     = problemPrefix + "sample-wrong"
	sampleThrottledType = problemPrefix + "sample-throttled"
	sampleNotFoundType  = problemPrefix + "sample-not-found"
	sampleRejectedType  = problemPrefix + "sample-rejected"
	sampleAdminOnlyType = problemPrefix + "sample-admin-only"
	sampleEnrollType    = problemPrefix + "sample-enroll"
)

// sampleBody is the body of each sample write.
type sampleBody struct {
	Name string `json:"name" maxLength:"40"`
}

// sampleItem is the path parameter of the member samples.
type sampleItem struct {
	ID int64 `path:"id" minimum:"1"`
}

// sampleRedirect is the redirect sample's input: strings only, which
// always parse, as an operation that skips parameter checks takes.
type sampleRedirect struct {
	Code  string `query:"code"`
	State string `query:"state"`
}

// sampleLanding is the redirect sample's answer.
type sampleLanding struct {
	Location string `header:"Location"`
}

// sampleResponses returns a problem response at each status in
// examples, described by its example's detail and showing that example.
func sampleResponses(api huma.API, examples map[int]*problem) map[string]*huma.Response {
	var statuses []int
	for status := range examples {
		statuses = append(statuses, status)
	}
	responses := problemResponses(api, statuses...)
	for status, example := range examples {
		response := responses[strconv.Itoa(status)]
		response.Description = example.Detail
		response.Content[problemContentType].Example = example
	}
	return responses
}

// sampleWrong, sampleRefused, sampleThrottled, sampleNotFound and
// sampleRejected are the samples' own problems.
func sampleRefused() *problem {
	return newProblem(http.StatusForbidden, sampleRefusedType, "Sample refused", "The sample refuses this.")
}

func sampleWrong() *problem {
	return newProblem(http.StatusUnauthorized, sampleWrongType, "Sample wrong", "The sample secret is wrong.")
}

func sampleThrottled() *problem {
	return newProblem(http.StatusTooManyRequests, sampleThrottledType, "Sample throttled", "Too many sample attempts.")
}

func sampleNotFound() *problem {
	return newProblem(http.StatusNotFound, sampleNotFoundType, "Sample not found", "No such sample item.")
}

func sampleRejected() *problem {
	return newProblem(http.StatusUnprocessableEntity, sampleRejectedType, "Sample rejected", "The sample rejects this name.",
		inputError{Location: "body.name", Message: "Enter another name."})
}

// sampleShared returns the shared problems with two sample refusals
// of an access check: one on administrator operations, one on member and
// administrator operations.
func sampleShared() []sharedProblem {
	a := &API{}
	a.AddRefusal(newProblem(http.StatusForbidden, sampleAdminOnlyType, "Sample administrators only", "Only an administrator may."),
		[]access.Level{access.Admin}, "The sample caller is no administrator.", "Sample administrator operations")
	a.AddRefusal(newProblem(http.StatusForbidden, sampleEnrollType, "Sample enrollment", "Enroll first."),
		[]access.Level{access.Member, access.Admin}, "The sample caller has not enrolled.", "Sample member operations")
	return sharedProblems(a.refusals)
}

// registerSamples adds one operation of each kind the closing pass
// documents differently: a public read, a public write with its own 401,
// 403 and 429 (as sign-in has), an enrollment read, a member read and write with a path
// parameter and their own 404, an administrator write with its own 422,
// and a redirect that skips parameter checks.
func registerSamples(api huma.API) {
	public := map[string]any{accessKey: access.Public}
	security := []map[string][]string{{sessionSecuritySchemeName: {}}}
	read := func(context.Context, *struct{}) (*output[healthStatus], error) {
		return respondData(healthStatus{Status: "ok"}), nil
	}
	item := func(context.Context, *sampleItem) (*output[healthStatus], error) {
		return respondData(healthStatus{Status: "ok"}), nil
	}
	itemWrite := func(context.Context, *struct {
		sampleItem
		Body sampleBody
	}) (*output[healthStatus], error) {
		return respondData(healthStatus{Status: "ok"}), nil
	}
	write := func(context.Context, *struct{ Body sampleBody }) (*output[healthStatus], error) {
		return respondData(healthStatus{Status: "ok"}), nil
	}

	huma.Register(api, huma.Operation{
		OperationID: "readPublicSample", Method: http.MethodGet, Path: samplePublicReadPath,
		Tags: []string{sampleTag}, Metadata: public,
	}, read)
	huma.Register(api, huma.Operation{
		OperationID: "writePublicSample", Method: http.MethodPost, Path: samplePublicWritePath,
		Tags: []string{sampleTag}, Metadata: public, DefaultStatus: http.StatusCreated,
		Responses: sampleResponses(api, map[int]*problem{
			http.StatusUnauthorized:    sampleWrong(),
			http.StatusForbidden:       sampleRefused(),
			http.StatusTooManyRequests: sampleThrottled(),
		}),
	}, write)
	huma.Register(api, huma.Operation{
		OperationID: "readEnrollmentSample", Method: http.MethodGet, Path: sampleEnrollmentPath,
		Tags: []string{sampleTag}, Metadata: map[string]any{accessKey: access.Enrollment}, Security: security,
	}, read)
	huma.Register(api, huma.Operation{
		OperationID: "readMemberSample", Method: http.MethodGet, Path: sampleMemberPath,
		Tags: []string{sampleTag}, Metadata: map[string]any{accessKey: access.Member}, Security: security,
		Responses: sampleResponses(api, map[int]*problem{http.StatusNotFound: sampleNotFound()}),
	}, item)
	huma.Register(api, huma.Operation{
		OperationID: "writeMemberSample", Method: http.MethodPatch, Path: sampleMemberPath,
		Tags: []string{sampleTag}, Metadata: map[string]any{accessKey: access.Member}, Security: security,
		Responses: sampleResponses(api, map[int]*problem{http.StatusNotFound: sampleNotFound()}),
	}, itemWrite)
	huma.Register(api, huma.Operation{
		OperationID: "writeAdminSample", Method: http.MethodPut, Path: sampleAdminPath,
		Tags: []string{sampleTag}, Metadata: map[string]any{accessKey: access.Admin}, Security: security,
		Responses: sampleResponses(api, map[int]*problem{http.StatusUnprocessableEntity: sampleRejected()}),
	}, write)
	huma.Register(api, huma.Operation{
		OperationID: "redirectSample", Method: http.MethodGet, Path: sampleRedirectPath,
		Tags: []string{tagRedirects}, Metadata: public,
		DefaultStatus: http.StatusSeeOther, SkipValidateParams: true,
	}, func(context.Context, *sampleRedirect) (*sampleLanding, error) {
		return &sampleLanding{Location: "/"}, nil
	})
}

// sampleDoc returns the OpenAPI document of an API that holds only the
// sample operations, documented as [New] documents its operations, with
// the shared problems of [sampleShared].
func sampleDoc() *huma.OpenAPI {
	configureErrors()
	config := huma.DefaultConfig(schemaTitle, schemaVersion)
	config.Info.Description = errorDocs
	config.OpenAPI.Tags = []*huma.Tag{{Name: sampleTag, Description: "Operations of each kind, for tests."}}
	api := humagin.New(gin.New(), config)

	registerSamples(api)
	shared := sampleShared()
	documentSharedProblems(api, shared)
	requireRedirectLocations(api.OpenAPI())
	registerProblemTypes(api, shared)
	return api.OpenAPI()
}
