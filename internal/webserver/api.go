//go:build go1.26

//go:generate go run github.com/oapi-codegen/oapi-codegen/v2/cmd/oapi-codegen --config=cfg.yaml ../../api/openapi.yaml
package webserver

import (
	"bytes"
	"context"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/SwissOpenEM/Depositor/depositions/onedep"
	"github.com/SwissOpenEM/Depositor/internal/core"
	parser "github.com/osc-em/converter-OSCEM-to-mmCIF/parser"
)

var _ StrictServerInterface = (*DepositorWebServerImplementation)(nil)

type DepositorWebServerImplementation struct {
	DataDir      string
	Version      string
	OneDepClient onedep.ClientWithResponsesInterface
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
