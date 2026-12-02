package webserver

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"mime/multipart"
	"net/url"
	"os"
	"strings"

	"github.com/SwissOpenEM/Depositor/depositions/onedep"
	parser "github.com/osc-em/converter-OSCEM-to-mmCIF/parser"
)

type oneDepCIFForm struct {
	form     *multipart.Form
	token    string
	metadata map[string]any
}

type responseBody interface {
	~struct {
		Message *string `json:"message,omitempty"`
		Status  *string `json:"status,omitempty"`
	}
}

// deferRemove schedules a file removal, logging any errors
func deferRemove(path string) {
	if err := os.Remove(path); err != nil {
		log.Printf("Warning: failed to remove temporary file %s: %v", path, err)
	}
}

// deferRemoveForm removes the temporary files of a multipart form, logging any errors
func deferRemoveForm(form *multipart.Form) {
	if err := form.RemoveAll(); err != nil {
		log.Printf("Warning: failed to remove temporary form files: %v", err)
	}
}

// deferClose schedules a closer to be called, logging any errors
func deferClose(closer io.Closer, resourceName string) {
	if err := closer.Close(); err != nil {
		log.Printf("Warning: failed to close %s: %v", resourceName, err)
	}
}

// IsGzipped reports whether the reader holds gzip-compressed data
func IsGzipped(reader io.Reader) (bool, error) {
	var header [2]byte

	seeker, seekable := reader.(io.ReadSeeker)
	var position int64
	var err error
	if seekable {
		position, err = seeker.Seek(0, io.SeekCurrent)
		if err != nil {
			return false, fmt.Errorf("get reader position: %w", err)
		}
	}

	_, readErr := io.ReadFull(reader, header[:])
	if seekable {
		_, seekErr := seeker.Seek(position, io.SeekStart)
		readErr = errors.Join(readErr, seekErr)
	}
	if readErr != nil {
		return false, fmt.Errorf("read gzip header: %w", readErr)
	}

	return bytes.Equal(header[:], []byte{0x1f, 0x8b}), nil
}

// decompressGzipToFile decompresses a gzipped reader into the provided output file
func decompressGzipToFile(input io.Reader, output *os.File) error {
	gzipReader, err := gzip.NewReader(input)
	if err != nil {
		return fmt.Errorf("open gzip stream: %w", err)
	}

	_, copyErr := io.Copy(output, gzipReader)
	return errors.Join(copyErr, gzipReader.Close())
}

// isPDBFile checks if a filename represents a PDB file (handles both .pdb and .pdb.gz)
func isPDBFile(filename string) bool {
	return strings.HasSuffix(filename, ".pdb") || strings.HasSuffix(filename, ".pdb.gz")
}

// readOneDepCIFForm transfers ownership of the multipart form to the caller only on success.
func readOneDepCIFForm(body *multipart.Reader) (input *oneDepCIFForm, requestErr *onedep.Error) {
	if body == nil {
		return nil, &onedep.Error{Code: "invalid_request_body", Message: "request body is required"}
	}

	form, err := body.ReadForm(maxFormMemory)
	if err != nil {
		return nil, &onedep.Error{Code: "body_invalid", Message: "Failed to parse Form data."}
	}
	defer func() {
		if input == nil {
			deferRemoveForm(form)
		}
	}()

	token := url.Values(form.Value).Get("jwtToken")
	if token == "" {
		return nil, &onedep.Error{Code: "form_invalid", Message: "Missing JWT token for OneDep API."}
	}

	metadata, err := parseScientificMetadata(form)
	if err != nil {
		return nil, &onedep.Error{Code: "body_invalid", Message: err.Error()}
	}
	return &oneDepCIFForm{form: form, token: token, metadata: metadata}, nil
}

func getErrorResponse[T responseBody](
	status, message string,
) (T, error) {
	return T(ResponseType{
		Status:  &status,
		Message: &message,
	}), nil
}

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

func (i *DepositorWebServerImplementation) uploadOneDepCIF(ctx context.Context, depID, token, cifText, cifPath string, fileMetadata onedep.FileUpload) (*onedep.FileUploadResponse, *onedep.Error) {
	if err := parser.WriteCif(cifText, cifPath); err != nil {
		return nil, &onedep.Error{Code: "writing_cif_fails", Message: err.Error()}
	}

	uploadFile, err := os.Open(cifPath)
	if err != nil {
		return nil, &onedep.Error{Code: "cif_file_issue", Message: err.Error()}
	}
	defer deferClose(uploadFile, fileMetadata.Name)

	depositionFile := onedep.NewDepositionFile(depID, fileMetadata)
	uploadRequest, oneDepErr := depositionFile.PrepareDeposition()
	if oneDepErr != nil {
		return nil, oneDepErr
	}
	uploadRequest, oneDepErr = depositionFile.AddFileToRequest(uploadFile, uploadRequest)
	if oneDepErr != nil {
		return nil, oneDepErr
	}

	return depositionFile.UploadFile(ctx, i.OneDepClient, uploadRequest, token)
}
