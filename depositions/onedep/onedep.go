package onedep

import (
	"context"
	"fmt"
	"net/http"
	"slices"

	openapi_types "github.com/oapi-codegen/runtime/types"
)

// CreateDeposition asks OneDep to create a new deposition for the given user input.
func CreateDeposition(ctx context.Context, client ClientWithResponsesInterface, userInput UserInput) (*CreateDepositionResponse, *Error) {

	subtype := EMSubtype(userInput.Method)
	validSubtypes := []EMSubtype{Single, Helical, Subtomogram, Tomography}
	if !slices.Contains(validSubtypes, subtype) {
		return nil, &Error{
			Code: "invalid_method",
			Message: fmt.Sprintf(
				"unsupported deposition method %q; expected one of %v",
				userInput.Method, validSubtypes,
			),
		}

	}

	var experiment ExperimentTypeBase
	if err := experiment.FromEM(EM{
		Type:        Em,
		Subtype:     subtype,
		Coordinates: userInput.Coordinates,
	}); err != nil {
		return nil, &Error{
			Code:    "invalid_method",
			Message: err.Error(),
		}
	}

	body := CreateDepositionJSONRequestBody{
		Country:     userInput.Country,
		Email:       openapi_types.Email(userInput.Email),
		Experiments: []ExperimentTypeBase{experiment},
		Password:    userInput.Password,
		Users:       userInput.OrcidIds,
	}

	resp, err := client.CreateDepositionWithResponse(ctx, body, WithBearerToken(userInput.JwtToken))
	if err != nil {
		return nil, &Error{
			Code:    "onedep_request_failed",
			Message: err.Error(),
		}
	}

	if oneDepErr := getFirstError(resp.JSON200, resp.JSON400, resp.JSON404); oneDepErr != nil {
		return nil, oneDepErr
	}

	return resp, nil
}

// ProcessDepositionFiles asks OneDep to start processing the files uploaded to a deposition.
func ProcessDepositionFiles(ctx context.Context, client ClientWithResponsesInterface, depID string, token string) (*ProcessDepositionResponse, *Error) {

	resp, err := client.ProcessDepositionWithResponse(
		ctx,
		depID,
		nil, // no query parameters
		ProcessDepositionJSONRequestBody{},
		WithBearerToken(token),
	)
	if err != nil {
		return nil, &Error{
			Code:    "process_failed",
			Message: fmt.Sprintf("sending process request to OneDep: %v", err),
		}
	}

	if oneDepErr := getFirstError(resp.JSON400, resp.JSON404, getErrorIn200(resp.JSON200)); oneDepErr != nil {
		return nil, oneDepErr
	}

	statusCode := resp.StatusCode()
	if statusCode != http.StatusOK && statusCode != http.StatusCreated {
		return nil, &Error{
			Code:    "process_failed",
			Message: fmt.Sprintf("OneDep returned status %d: %s", statusCode, string(resp.Body)),
		}
	}

	return resp, nil
}
