package onedep

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"mime/multipart"
	"net/http"
	"slices"

	"github.com/SwissOpenEM/Depositor/internal/core"
	openapi_types "github.com/oapi-codegen/runtime/types"
)

// CreateDeposition asks OneDep to create a new deposition for the given user input.
func CreateDeposition(ctx context.Context, client ClientWithResponsesInterface, userInput UserInput, config *core.Config) (*CreateDepositionResponse, *Error) {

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
		Country:     config.OneDepCountry,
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
			Message: unexpectedStatusMessage(statusCode, resp.Body),
		}
	}

	return resp, nil
}

func unexpectedStatusMessage(statusCode int, body []byte) string {
	return fmt.Sprintf("OneDep returned status %d: %s", statusCode, body)
}

// creates a new instance of DepositionFile
func NewDepositionFile(depositionID string, fileUpload FileUpload) *DepositionFile {
	fD := DepositionFile{depositionID,
		0,
		fileUpload.Name,
		fileUpload.Type,
		[3]float32{},
		fileUpload.Contour,
		fileUpload.Details}
	return &fD
}

// errFileRestore marks failures to restore the file position after reading metadata.
var errFileRestore = errors.New("failed to restore file position")

// reads the header of mrc files and extracts the pixel spacing, unpacks if was .gz file.
// The file position is restored on every return so the file can be uploaded afterwards.
func (fD *DepositionFile) getMeta(file multipart.File, gzipped bool) (err error) {
	start, err := file.Seek(0, io.SeekCurrent)
	if err != nil {
		return fmt.Errorf("%w: %v", errFileRestore, err)
	}
	defer func() {
		if _, seekErr := file.Seek(start, io.SeekStart); seekErr != nil {
			err = errors.Join(err, fmt.Errorf("%w: %v", errFileRestore, seekErr))
		}
	}()

	var reader io.Reader = file
	if gzipped {
		gzReader, gzErr := gzip.NewReader(file)
		if gzErr != nil {
			return fmt.Errorf("failed to decompress: %w", gzErr)
		}
		reader = gzReader
		defer func() {
			if closeErr := gzReader.Close(); closeErr != nil {
				err = errors.Join(err, fmt.Errorf("failed to close gzip reader: %w", closeErr))
			}
		}()
	}

	spacing, err := parseMRCPixelSpacing(reader)
	if err != nil {
		return err
	}
	fD.PixelSpacing = spacing
	return nil
}

// assigns specific values to DepositionFile, creates an instance for request body and multipart writer for file
func (fD *DepositionFile) PrepareDeposition() (*FileDepositionRequest, *Error) {
	body := new(bytes.Buffer)
	writer := multipart.NewWriter(body)
	fDreq := FileDepositionRequest{body, writer}

	err := fDreq.Writer.WriteField("name", fD.Name)
	if err != nil {
		return &fDreq, &Error{
			Code:    "request_body_issue",
			Message: err.Error(),
		}
	}

	err = fDreq.Writer.WriteField("type", string(fD.Type))
	if err != nil {
		return &fDreq, &Error{
			Code:    "request_body_issue",
			Message: err.Error(),
		}
	}
	return &fDreq, nil
}

// RequiresPixelSpacing reports whether this file type needs voxel spacing metadata.
func (fD *DepositionFile) RequiresPixelSpacing() bool {
	return slices.Contains(FilesMandatorySpacing, fD.Type)
}

// ReadHeaderIfMap extracts pixel spacing from the file header when required.
func (fD *DepositionFile) ReadHeaderIfMap(file multipart.File, extension string) *Error {
	if !fD.RequiresPixelSpacing() {
		return nil
	}

	var err error
	switch extension {
	case "gz":
		err = fD.getMeta(file, true)
	case "mrc", "ccp4":
		err = fD.getMeta(file, false)
	default:
		//TODO: fix logging
		log.Printf("failed to open header: %v extension is not implemented; please provide it in OneDep manually!", extension)
	}
	if errors.Is(err, errFileRestore) {
		return &Error{
			Code:    "request_file_issue",
			Message: err.Error(),
		}
	}
	if err != nil {
		//TODO: fix logging
		log.Printf("failed to extract pixel spacing: %v; please provide it in OneDep manually!", err)
	}
	return nil
}

// adds file to the multipart writer
func (fD *DepositionFile) AddFileToRequest(file multipart.File, fDreq *FileDepositionRequest) (*FileDepositionRequest, *Error) {
	//add file to the writer
	part, err := fDreq.Writer.CreateFormFile("file", fD.Name)
	if err != nil {
		return fDreq, &Error{
			Code:    "request_file_issue",
			Message: err.Error(),
		}
	}

	_, err = io.Copy(part, file)
	if err != nil {
		return fDreq, &Error{
			Code:    "request_file_issue",
			Message: err.Error(),
		}
	}

	err = fDreq.Writer.Close()
	if err != nil {
		return fDreq, &Error{
			Code:    "request_file_issue",
			Message: err.Error(),
		}
	}
	return fDreq, nil
}

// UploadFile sends a prepared multipart request to OneDep and stores the uploaded file ID.
func (fD *DepositionFile) UploadFile(ctx context.Context, client ClientWithResponsesInterface, fDreq *FileDepositionRequest, token string) (*FileUploadResponse, *Error) {

	resp, err := client.UploadDepositionFileWithBodyWithResponse(
		ctx,
		fD.DId,
		fDreq.Writer.FormDataContentType(),
		fDreq.Body,
		WithBearerToken(token),
	)
	if err != nil {
		return nil, &Error{
			Code:    "request_error",
			Message: fmt.Sprintf("uploading file to OneDep: %v", err),
		}
	}

	if oneDepErr := getFirstError(resp.JSON200, resp.JSON400); oneDepErr != nil {
		return nil, oneDepErr
	}

	if statusCode := resp.StatusCode(); statusCode != http.StatusCreated {
		return nil, &Error{
			Code:    "failed_upload",
			Message: unexpectedStatusMessage(statusCode, resp.Body),
		}
	}
	if resp.JSON201 == nil {
		return nil, &Error{
			Code:    "decoding_error",
			Message: "OneDep returned no JSON upload response",
		}
	}

	file := resp.JSON201
	fD.Id = file.Id

	return file, nil
}

// AddMetadataToFile sends the file's voxel metadata and description to OneDep.
func (fD *DepositionFile) AddMetadataToFile(ctx context.Context, client ClientWithResponsesInterface, token string) (FileResponse, *Error) {
	voxel := struct {
		Contour float32 `json:"contour"`
		Spacing struct {
			X float32 `json:"x"`
			Y float32 `json:"y"`
			Z float32 `json:"z"`
		} `json:"spacing"`
	}{
		Contour: fD.ContourLevel,
	}
	voxel.Spacing.X = fD.PixelSpacing[0]
	voxel.Spacing.Y = fD.PixelSpacing[1]
	voxel.Spacing.Z = fD.PixelSpacing[2]

	body := UpdateFileMetadataJSONRequestBody{
		Description: &fD.Details,
		Voxel:       &voxel,
	}

	resp, err := client.UpdateFileMetadataWithResponse(
		ctx,
		fD.DId,
		fD.Id,
		body,
		WithBearerToken(token),
	)
	if err != nil {
		return FileResponse{}, &Error{
			Code:    "request_error",
			Message: fmt.Sprintf("updating file metadata in OneDep: %v", err),
		}
	}

	if oneDepErr := getFirstError(resp.JSON400, resp.JSON404); oneDepErr != nil {
		return FileResponse{}, oneDepErr
	}

	if statusCode := resp.StatusCode(); statusCode != http.StatusOK {
		return FileResponse{}, &Error{
			Code:    "failed_upload",
			Message: unexpectedStatusMessage(statusCode, resp.Body),
		}
	}
	if resp.JSON200 == nil {
		return FileResponse{}, &Error{
			Code:    "decoding_error",
			Message: "OneDep returned no JSON metadata response",
		}
	}

	return *resp.JSON200, nil
}
