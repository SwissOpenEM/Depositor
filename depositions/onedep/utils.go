package onedep

import (
	"context"
	"net/http"
)

// withBearerToken adds the user's OneDep JWT to the outgoing request.
func WithBearerToken(token string) RequestEditorFn {
	return func(_ context.Context, req *http.Request) error {
		req.Header.Set("Authorization", "Bearer "+token)
		return nil
	}
}

// getFirstError returns the first error OneDep reported, or nil if it reported none.
func getFirstError(candidates ...*Error) *Error {
	for _, candidate := range candidates {
		if candidate != nil {
			return candidate
		}
	}
	return nil
}

// getErrorIn200 returns the error OneDep reported in a 200 process response, or nil if the body holds none.
// OneDep answers a process request with status 200 both when processing started and when it failed.
func getErrorIn200(body *ProcessDeposition200JSONResponseBody) *Error {
	if body == nil {
		return nil
	}

	oneDepErr, err := body.AsError()
	if err != nil || oneDepErr.Code == "" {
		return nil
	}

	return &oneDepErr
}
