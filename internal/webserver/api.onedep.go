package webserver

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/SwissOpenEM/Depositor/depositions/onedep"
	parser "github.com/osc-em/converter-OSCEM-to-mmCIF/parser"
)

// mapJSON converts between types that share JSON property names.
func mapJSON[Out any](in any) (Out, error) {
	var out Out
	data, err := json.Marshal(in)
	if err != nil {
		return out, fmt.Errorf("encoding %T: %w", in, err)
	}
	if err := json.Unmarshal(data, &out); err != nil {
		return out, fmt.Errorf("decoding into %T: %w", out, err)
	}
	return out, nil
}

// mapDepositionResponse maps matching JSON properties, converting the errors array to its first entry.
func mapDepositionResponse(d *onedep.DepositionResponse) (DepositionResponse, error) {
	var firstError *OneDepError
	if d.Errors != nil && len(*d.Errors) > 0 {
		first := (*d.Errors)[0]
		firstError = &OneDepError{Code: &first.Code, Message: &first.Message}
	}

	return mapJSON[DepositionResponse](struct {
		*onedep.DepositionResponse
		Errors *OneDepError `json:"errors,omitempty"`
	}{
		DepositionResponse: d,
		Errors:             firstError,
	})
}

// OneDepControllerCreateNewDeposition implements [StrictServerInterface].
func (i *DepositorWebServerImplementation) OneDepControllerCreateNewDeposition(ctx context.Context, request OneDepControllerCreateNewDepositionRequestObject) (OneDepControllerCreateNewDepositionResponseObject, error) {

	if request.Body == nil {
		return getErrorResponse[OneDepControllerCreateNewDeposition400JSONResponse](
			"invalid_request_body",
			"request body is required",
		)
	}

	data, err := json.Marshal(request.Body)
	if err != nil {
		return getErrorResponse[OneDepControllerCreateNewDeposition500JSONResponse](
			"request_mapping_failed", "could not encode deposition input",
		)
	}

	var userInput onedep.UserInput
	if err := json.Unmarshal(data, &userInput); err != nil {
		return getErrorResponse[OneDepControllerCreateNewDeposition500JSONResponse](
			"request_mapping_failed", "could not decode deposition input",
		)
	}

	resp, oneDepErr := onedep.CreateDeposition(ctx, i.OneDepClient, userInput)
	if oneDepErr != nil {
		return getErrorResponse[OneDepControllerCreateNewDeposition400JSONResponse](
			oneDepErr.Code, oneDepErr.Message,
		)
	}

	if resp.JSON201 == nil {
		return getErrorResponse[OneDepControllerCreateNewDeposition500JSONResponse](
			"unexpected_onedep_response",
			fmt.Sprintf("OneDep returned status %d: %s", resp.StatusCode(), string(resp.Body)),
		)
	}

	deposition, err := mapDepositionResponse(resp.JSON201)
	if err != nil {
		return getErrorResponse[OneDepControllerCreateNewDeposition500JSONResponse](
			"response_mapping_failed", err.Error(),
		)
	}

	return OneDepControllerCreateNewDeposition201JSONResponse(deposition), nil
}

// OneDepControllerProcess implements [StrictServerInterface].
func (i *DepositorWebServerImplementation) OneDepControllerProcess(ctx context.Context, request OneDepControllerProcessRequestObject) (OneDepControllerProcessResponseObject, error) {

	if request.Body == nil {
		return getErrorResponse[OneDepControllerProcess400JSONResponse](
			"invalid_request_body",
			"request body is required",
		)
	}

	depID := request.DepID
	jwtToken := request.Body.JwtToken

	_, oneDepErr := onedep.ProcessDepositionFiles(ctx, i.OneDepClient, depID, jwtToken)
	if oneDepErr != nil {
		return getErrorResponse[OneDepControllerProcess400JSONResponse](
			oneDepErr.Code, oneDepErr.Message,
		)
	}

	return OneDepControllerProcess200JSONResponse{DepID: &depID}, nil
}

// OneDepControllerUploadFile implements [StrictServerInterface].
func (i *DepositorWebServerImplementation) OneDepControllerUploadFile(ctx context.Context, request OneDepControllerUploadFileRequestObject) (OneDepControllerUploadFileResponseObject, error) {
	badRequest := getErrorResponse[OneDepControllerUploadFile400JSONResponse]

	if request.Body == nil {
		return badRequest("invalid_request_body", "request body is required")
	}

	form, err := request.Body.ReadForm(maxFormMemory)
	if err != nil {
		return badRequest("form_invalid", "Failed to parse Form data.")
	}
	defer deferRemoveForm(form)

	files := form.File["file"]
	if len(files) == 0 {
		return badRequest("form_invalid", "Missing file to upload.")
	}
	upload := files[0]

	values := url.Values(form.Value)
	token := values.Get("jwtToken")
	if token == "" {
		return badRequest("form_invalid", "Missing JWT token for OneDep API.")
	}

	metadataJSON := values.Get("fileMetadata")
	if metadataJSON == "" {
		return badRequest("form_invalid", "Missing metadata for files information.")
	}

	var fileMetadata onedep.FileUpload
	if err := json.Unmarshal([]byte(metadataJSON), &fileMetadata); err != nil {
		return badRequest("JSON_invalid", fmt.Sprintf("error decoding JSON: %v", err))
	}
	if fileMetadata.Name == "" || fileMetadata.Type == "" {
		return badRequest("form_invalid", "File metadata must contain name and type.")
	}

	file, err := upload.Open()
	if err != nil {
		return badRequest("file_header_invalid", fmt.Sprintf("failed to open file header: %v", err))
	}
	defer deferClose(file, "uploaded file")

	depositionFile := onedep.NewDepositionFile(request.DepID, fileMetadata)
	uploadRequest, oneDepErr := depositionFile.PrepareDeposition()
	if oneDepErr != nil {
		return badRequest(oneDepErr.Code, oneDepErr.Message)
	}

	extension := strings.TrimPrefix(filepath.Ext(upload.Filename), ".")
	if oneDepErr := depositionFile.ReadHeaderIfMap(file, extension); oneDepErr != nil {
		return badRequest(oneDepErr.Code, oneDepErr.Message)
	}

	uploadRequest, oneDepErr = depositionFile.AddFileToRequest(file, uploadRequest)
	if oneDepErr != nil {
		return badRequest(oneDepErr.Code, oneDepErr.Message)
	}

	uploadedFile, oneDepErr := depositionFile.UploadFile(ctx, i.OneDepClient, uploadRequest, token)
	if oneDepErr != nil {
		return badRequest(oneDepErr.Code, oneDepErr.Message)
	}

	var response FileResponse
	if slices.Contains(onedep.FilesMandatorySpacing, fileMetadata.Type) {
		updatedFile, oneDepErr := depositionFile.AddMetadataToFile(ctx, i.OneDepClient, token)
		if oneDepErr != nil {
			return badRequest(oneDepErr.Code, oneDepErr.Message)
		}
		response, err = mapJSON[FileResponse](updatedFile)
	} else {
		response, err = mapJSON[FileResponse](uploadedFile)
	}
	if err != nil {
		return getErrorResponse[OneDepControllerUploadFile500JSONResponse](
			"response_mapping_failed", err.Error(),
		)
	}

	return OneDepControllerUploadFile200JSONResponse(response), nil
}

// OneDepControllerAddCoordinates combines coordinates with OSCEM metadata and uploads the mmCIF file to OneDep.
func (i *DepositorWebServerImplementation) OneDepControllerAddCoordinates(ctx context.Context, request OneDepControllerAddCoordinatesRequestObject) (OneDepControllerAddCoordinatesResponseObject, error) {
	badRequest := getErrorResponse[OneDepControllerAddCoordinates400JSONResponse]

	if request.Body == nil {
		return badRequest("invalid_request_body", "request body is required")
	}

	form, err := request.Body.ReadForm(maxFormMemory)
	if err != nil {
		return badRequest("body_invalid", "Failed to parse Form data.")
	}
	defer deferRemoveForm(form)

	token := url.Values(form.Value).Get("jwtToken")
	if token == "" {
		return badRequest("form_invalid", "Missing JWT token for OneDep API.")
	}

	scientificMetadata, err := parseScientificMetadata(form)
	if err != nil {
		return badRequest("body_invalid", err.Error())
	}

	files := form.File["file"]
	if len(files) == 0 {
		return badRequest("file_invalid", "Missing coordinates file.")
	}
	coordinates := files[0]

	// The converter selects the input format by extension, so keep the .cif suffix.
	cifFile, err := os.CreateTemp("", "coordinates-*.cif")
	if err != nil {
		return badRequest("file_invalid", fmt.Sprintf("failed to create cif file to combine metadata and coordinates: %v", err))
	}
	cifPath := cifFile.Name()
	defer deferRemove(cifPath)

	if err := saveCoordinates(coordinates, cifFile); err != nil {
		return badRequest("file_invalid", err.Error())
	}

	if isPDBFile(coordinates.Filename) {
		if err := convertPDBToCif(ctx, cifPath); err != nil {
			return badRequest("pdb_extract_fails", err.Error())
		}
	}

	cifText, err := parser.PDBconvertFromPath(
		scientificMetadata,
		"",
		filepath.Join(i.DataDir, "conversions.csv"),
		filepath.Join(i.DataDir, "mmcif_pdbx_v50.dic"),
		cifPath,
	)
	if err != nil {
		return badRequest("conversion_to_cif_fails", err.Error())
	}
	if err := parser.WriteCif(cifText, cifPath); err != nil {
		return badRequest("writing_cif_fails", err.Error())
	}

	uploadFile, err := os.Open(cifPath)
	if err != nil {
		return badRequest("cif_file_issue", err.Error())
	}
	defer deferClose(uploadFile, "coordinates cif file")

	depositionFile := onedep.NewDepositionFile(request.DepID, onedep.FileUpload{
		Name: "coordinates.cif",
		Type: onedep.CoCif,
	})
	uploadRequest, oneDepErr := depositionFile.PrepareDeposition()
	if oneDepErr != nil {
		return badRequest(oneDepErr.Code, oneDepErr.Message)
	}
	uploadRequest, oneDepErr = depositionFile.AddFileToRequest(uploadFile, uploadRequest)
	if oneDepErr != nil {
		return badRequest(oneDepErr.Code, oneDepErr.Message)
	}

	uploadedFile, oneDepErr := depositionFile.UploadFile(ctx, i.OneDepClient, uploadRequest, token)
	if oneDepErr != nil {
		return badRequest(oneDepErr.Code, oneDepErr.Message)
	}

	response, err := mapJSON[FileResponse](uploadedFile)
	if err != nil {
		return getErrorResponse[OneDepControllerAddCoordinates500JSONResponse](
			"response_mapping_failed", err.Error(),
		)
	}

	return OneDepControllerAddCoordinates200JSONResponse(response), nil
}

// OneDepControllerAddMetadata converts OSCEM metadata to mmCIF and uploads it to OneDep.
func (i *DepositorWebServerImplementation) OneDepControllerAddMetadata(ctx context.Context, request OneDepControllerAddMetadataRequestObject) (OneDepControllerAddMetadataResponseObject, error) {
	badRequest := getErrorResponse[OneDepControllerAddMetadata400JSONResponse]

	if request.Body == nil {
		return badRequest("invalid_request_body", "request body is required")
	}

	form, err := request.Body.ReadForm(maxFormMemory)
	if err != nil {
		return badRequest("body_invalid", "Failed to parse Form data.")
	}
	defer deferRemoveForm(form)

	token := url.Values(form.Value).Get("jwtToken")
	if token == "" {
		return badRequest("form_invalid", "Missing JWT token for OneDep API.")
	}

	scientificMetadata, err := parseScientificMetadata(form)
	if err != nil {
		return badRequest("body_invalid", err.Error())
	}

	cifFile, err := os.CreateTemp("", "metadata-*.cif")
	if err != nil {
		return badRequest("cif_creation_fails", "Failed to create a file to write cif file with metadata.")
	}
	cifPath := cifFile.Name()
	defer deferRemove(cifPath)

	if err := cifFile.Close(); err != nil {
		return badRequest("cif_close_fails", err.Error())
	}

	cifText, err := parser.EMDBconvert(
		scientificMetadata,
		"",
		filepath.Join(i.DataDir, "conversions.csv"),
		filepath.Join(i.DataDir, "mmcif_pdbx_v50.dic"),
	)
	if err != nil {
		return badRequest("conversion_to_cif_fails", err.Error())
	}
	if err := parser.WriteCif(cifText, cifPath); err != nil {
		return badRequest("writing_cif_fails", err.Error())
	}

	uploadFile, err := os.Open(cifPath)
	if err != nil {
		return badRequest("cif_file_issue", err.Error())
	}
	defer deferClose(uploadFile, "metadata cif file")

	depositionFile := onedep.NewDepositionFile(request.DepID, onedep.FileUpload{
		Name: "metadata.cif",
		Type: onedep.MdCif,
	})
	uploadRequest, oneDepErr := depositionFile.PrepareDeposition()
	if oneDepErr != nil {
		return badRequest(oneDepErr.Code, oneDepErr.Message)
	}
	uploadRequest, oneDepErr = depositionFile.AddFileToRequest(uploadFile, uploadRequest)
	if oneDepErr != nil {
		return badRequest(oneDepErr.Code, oneDepErr.Message)
	}

	uploadedFile, oneDepErr := depositionFile.UploadFile(ctx, i.OneDepClient, uploadRequest, token)
	if oneDepErr != nil {
		return badRequest(oneDepErr.Code, oneDepErr.Message)
	}

	response, err := mapJSON[FileResponse](uploadedFile)
	if err != nil {
		return getErrorResponse[OneDepControllerAddMetadata500JSONResponse](
			"response_mapping_failed", err.Error(),
		)
	}

	return OneDepControllerAddMetadata200JSONResponse(response), nil
}
