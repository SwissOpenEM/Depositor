//go:build go1.26

//go:generate go run github.com/oapi-codegen/oapi-codegen/v2/cmd/oapi-codegen --config=cfg.yaml ../../api/openapi.yaml
package webserver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"mime/multipart"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/SwissOpenEM/Depositor/depositions/onedep"
	"github.com/SwissOpenEM/Depositor/internal/core"
	parser "github.com/osc-em/converter-OSCEM-to-mmCIF/parser"
)

// maxFormMemory is how much of a multipart form is kept in memory; the rest is stored in temporary files.
const maxFormMemory = 10 << 20

// pdbExtractScript converts PDB files to mmCIF; the path is relative to the working directory.
const pdbExtractScript = "scripts/bin/pdb_extract.py"

var _ StrictServerInterface = (*DepositorWebServerImplementation)(nil)

type DepositorWebServerImplementation struct {
	DataDir      string
	Version      string
	OneDepClient onedep.ClientWithResponsesInterface
	Config       *core.Config
}

func NewDepositorWebServer(version string, config *core.Config) (*DepositorWebServerImplementation, error) {
	client, err := onedep.NewClientWithResponses(
		config.OneDepBaseUrl,
		onedep.WithHTTPClient(&http.Client{
			Timeout: time.Duration(config.OneDepTimeout) * time.Second,
		}),
	)
	if err != nil {
		log.Fatal("OneDep client failed to initialize")
	}

	return &DepositorWebServerImplementation{
		Version:      version,
		DataDir:      config.DataDir,
		OneDepClient: client,
		Config:       config,
	}, nil
}

// OtherControllerGetVersion implements [StrictServerInterface].
func (i *DepositorWebServerImplementation) OtherControllerGetVersion(ctx context.Context, request OtherControllerGetVersionRequestObject) (OtherControllerGetVersionResponseObject, error) {
	return OtherControllerGetVersion200JSONResponse(i.Version), nil
}

// OtherControllerDownloadMetadata implements [StrictServerInterface].
func (i *DepositorWebServerImplementation) OtherControllerDownloadMetadata(ctx context.Context, request OtherControllerDownloadMetadataRequestObject) (OtherControllerDownloadMetadataResponseObject, error) {
	if request.Body == nil || *request.Body == nil {
		return getErrorResponse[OtherControllerDownloadMetadata400JSONResponse](
			"invalid_request_body",
			"Metadata body must be a JSON object",
		)
	}

	scientificMetadata := *request.Body

	// create a temporary cif file that will be used for a deposition
	finalCif, err := os.CreateTemp("", "metadata.cif")
	if err != nil {
		return getErrorResponse[OtherControllerDownloadMetadata400JSONResponse](
			"cif_creation_fails",
			"Failed to create a file to write cif file with metadata.",
		)
	}
	finalCifPath := finalCif.Name()
	defer deferRemove(finalCifPath)

	// WriteCif uses the path, so the initial file handle is not needed.
	if err := finalCif.Close(); err != nil {
		return getErrorResponse[OtherControllerDownloadMetadata400JSONResponse](
			"cif_close_fails",
			err.Error(),
		)
	}

	// convert OSCEM-JSON to mmCIF
	cifText, err := parser.EMDBconvert(
		scientificMetadata,
		"",
		filepath.Join(i.DataDir, "conversions.csv"),
		filepath.Join(i.DataDir, "mmcif_pdbx_v50.dic"),
	)
	if err != nil {
		return getErrorResponse[OtherControllerDownloadMetadata400JSONResponse](
			"conversion_to_cif_fails",
			err.Error(),
		)
	}
	err = parser.WriteCif(cifText, finalCifPath)
	if err != nil {
		return getErrorResponse[OtherControllerDownloadMetadata400JSONResponse](
			"writing_cif_fails",
			err.Error(),
		)
	}

	data, err := os.ReadFile(finalCifPath)
	if err != nil {
		return getErrorResponse[OtherControllerDownloadMetadata400JSONResponse](
			"reading_cif_fails",
			err.Error(),
		)
	}

	contentDisposition := `attachment; filename="metadata.cif"`
	return OtherControllerDownloadMetadata200ApplicationoctetStreamResponse{
		Body:          bytes.NewReader(data),
		ContentLength: int64(len(data)),
		Headers: OtherControllerDownloadMetadata200ResponseHeaders{
			ContentDisposition: &contentDisposition,
		},
	}, nil
}

// OtherControllerDownloadCoordinatesWithMetadata implements [StrictServerInterface].
func (i *DepositorWebServerImplementation) OtherControllerDownloadCoordinatesWithMetadata(ctx context.Context, request OtherControllerDownloadCoordinatesWithMetadataRequestObject) (OtherControllerDownloadCoordinatesWithMetadataResponseObject, error) {
	badRequest := getErrorResponse[OtherControllerDownloadCoordinatesWithMetadata400JSONResponse]

	if request.Body == nil {
		return badRequest("body_invalid", "Failed to parse Form data.")
	}
	form, err := request.Body.ReadForm(maxFormMemory)
	if err != nil {
		return badRequest("body_invalid", "Failed to parse Form data.")
	}
	defer deferRemoveForm(form)

	scientificMetadata, err := parseScientificMetadata(form)
	if err != nil {
		return badRequest("body_invalid", err.Error())
	}

	uploads := form.File["file"]
	if len(uploads) == 0 {
		return badRequest("file_invalid", "Missing coordinates file.")
	}
	coordinates := uploads[0]

	// The name must end in .cif: the converter chooses how to read the file by its extension.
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

	contentDisposition := `attachment; filename="metadata.cif"`
	return OtherControllerDownloadCoordinatesWithMetadata200ApplicationoctetStreamResponse{
		Body:          strings.NewReader(cifText),
		ContentLength: int64(len(cifText)),
		Headers: OtherControllerDownloadCoordinatesWithMetadata200ResponseHeaders{
			ContentDisposition: &contentDisposition,
		},
	}, nil
}

// parseScientificMetadata reads the OSCEM metadata from the "scientificMetadata" form field.
func parseScientificMetadata(form *multipart.Form) (map[string]any, error) {
	values := form.Value["scientificMetadata"]
	if len(values) == 0 {
		return nil, errors.New("Missing scientific metadata.")
	}

	var scientificMetadata map[string]any
	if err := json.Unmarshal([]byte(values[0]), &scientificMetadata); err != nil {
		return nil, errors.New("Failed to parse scientific metadata to JSON.")
	}
	if len(scientificMetadata) == 0 {
		return nil, errors.New("Missing scientific metadata.")
	}
	return scientificMetadata, nil
}

// saveCoordinates writes the uploaded coordinates, decompressed if necessary, to cifFile and closes it.
func saveCoordinates(coordinates *multipart.FileHeader, cifFile *os.File) error {
	defer deferClose(cifFile, "temporary cif file")

	upload, err := coordinates.Open()
	if err != nil {
		return fmt.Errorf("failed to open file header: %w", err)
	}
	defer deferClose(upload, "multipart file")

	gzipped, err := IsGzipped(upload)
	if err != nil {
		return fmt.Errorf("failed to open cif file to read coordinates: %w", err)
	}
	if gzipped {
		if err := decompressGzipToFile(upload, cifFile); err != nil {
			return fmt.Errorf("failed to decompress file: %w", err)
		}
		return nil
	}

	// IsGzipped may have read ahead, so copy from the start.
	if _, err := upload.Seek(0, io.SeekStart); err != nil {
		return fmt.Errorf("failed to rewind coordinates file: %w", err)
	}
	if _, err := io.Copy(cifFile, upload); err != nil {
		return fmt.Errorf("failed to copy coordinates to temporary cif file: %w", err)
	}
	return nil
}

// convertPDBToCif converts the PDB file at path to mmCIF in place, using pdb_extract.
func convertPDBToCif(ctx context.Context, path string) error {
	command := exec.CommandContext(ctx, pdbExtractScript, "-EM", "-iPDB", path, "-o", path)
	output, err := command.CombinedOutput()
	if err != nil {
		return fmt.Errorf("pdb_extract failed: %w\n%s", err, output)
	}
	return nil
}
