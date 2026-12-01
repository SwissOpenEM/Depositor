package webserver

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/SwissOpenEM/Depositor/internal/core"
)

// coordinatesRequest builds a multipart request with the given text fields and,
// if fileName is not empty, a coordinates file of that name.
func coordinatesRequest(t *testing.T, fields map[string]string, fileName string) OtherControllerDownloadCoordinatesWithMetadataRequestObject {
	t.Helper()

	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	for name, value := range fields {
		if err := writer.WriteField(name, value); err != nil {
			t.Fatalf("writing %s field: %v", name, err)
		}
	}
	if fileName != "" {
		filePart, err := writer.CreateFormFile("file", fileName)
		if err != nil {
			t.Fatalf("creating file part: %v", err)
		}
		if _, err := io.WriteString(filePart, "data_test\n"); err != nil {
			t.Fatalf("writing file part: %v", err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("closing multipart writer: %v", err)
	}

	req := httptest.NewRequest(http.MethodPost, "/pdb", &body)
	req.Header.Set("Content-Type", writer.FormDataContentType())
	reader, err := req.MultipartReader()
	if err != nil {
		t.Fatalf("creating multipart reader: %v", err)
	}
	return OtherControllerDownloadCoordinatesWithMetadataRequestObject{Body: reader}
}

func loadSample(t *testing.T) OtherControllerDownloadMetadataJSONBody {
	t.Helper()
	raw, err := os.ReadFile("../../test/testdata/oscem_sample.json")
	if err != nil {
		t.Fatal(err)
	}
	var body OtherControllerDownloadMetadataJSONBody
	if err := json.Unmarshal(raw, &body); err != nil {
		t.Fatal(err)
	}
	return body
}

func TestNewDepositorWebServer(t *testing.T) {
	t.Parallel()

	dataDir := t.TempDir()
	server, err := NewDepositorWebServer("test-version", &core.Config{DataDir: dataDir})
	if err != nil {
		t.Fatalf("NewDepositorWebServer() error = %v", err)
	}
	if server.Version != "test-version" {
		t.Errorf("Version = %q, want %q", server.Version, "test-version")
	}
	if server.DataDir != dataDir {
		t.Errorf("DataDir = %q, want %q", server.DataDir, dataDir)
	}
}

func TestOtherControllerGetVersion(t *testing.T) {
	t.Parallel()

	server := &DepositorWebServerImplementation{Version: "test-version"}
	response, err := server.OtherControllerGetVersion(
		context.Background(),
		OtherControllerGetVersionRequestObject{},
	)
	if err != nil {
		t.Fatalf("OtherControllerGetVersion() error = %v", err)
	}

	got, ok := response.(OtherControllerGetVersion200JSONResponse)
	if !ok {
		t.Fatalf("response type = %T, want OtherControllerGetVersion200JSONResponse", response)
	}
	if string(got) != "test-version" {
		t.Errorf("response = %q, want %q", got, "test-version")
	}
}

func TestEmpiarCreateMetadataJSON_InvalidBody(t *testing.T) {
	t.Parallel()
	var nilMap OtherControllerDownloadMetadataJSONBody
	cases := map[string]*OtherControllerDownloadMetadataJSONBody{
		"nil pointer": nil,
		"nil map":     &nilMap,
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			resp, err := newTestServer(repoDataDir).OtherControllerDownloadMetadata(
				context.Background(), OtherControllerDownloadMetadataRequestObject{Body: body})
			if err != nil {
				t.Fatal(err)
			}
			e, ok := resp.(OtherControllerDownloadMetadata400JSONResponse)
			if !ok {
				t.Fatalf("expected 400 response, got %#v", resp)
			}
			if e.Status == nil || *e.Status != "invalid_request_body" {
				t.Errorf("unexpected status: %v", e.Status)
			}
		})
	}
}

func TestEmpiarCreateMetadataJSON_OK(t *testing.T) {
	t.Parallel()
	body := loadSample(t)

	resp, err := newTestServer(repoDataDir).OtherControllerDownloadMetadata(
		context.Background(), OtherControllerDownloadMetadataRequestObject{Body: &body})
	if err != nil {
		t.Fatal(err)
	}
	ok, isOK := resp.(OtherControllerDownloadMetadata200ApplicationoctetStreamResponse)
	if !isOK {
		t.Fatalf("expected 200 response, got %#v", resp)
	}

	data, err := io.ReadAll(ok.Body)
	if err != nil {
		t.Fatal(err)
	}
	if len(data) == 0 {
		t.Fatal("empty CIF output")
	}
	if int64(len(data)) != ok.ContentLength {
		t.Errorf("ContentLength %d does not match body length %d", ok.ContentLength, len(data))
	}
	cif := string(data)
	if !strings.HasPrefix(cif, "data_") {
		t.Errorf("CIF output does not start with a data block:\n%s", cif)
	}
	for _, want := range []string{
		"_em_image_recording.average_exposure_time",
		"_em_image_scans.dimension_width",
		"_em_imaging.mode",
		"_em_software.name",
	} {
		if !strings.Contains(cif, want) {
			t.Errorf("CIF output missing %q:\n%s", want, cif)
		}
	}
	cd := ok.Headers.ContentDisposition
	if cd == nil || *cd != `attachment; filename="metadata.cif"` {
		t.Errorf("unexpected Content-Disposition: %v", cd)
	}
}

func TestOtherControllerDownloadCoordinatesWithMetadata_InvalidInput(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		request     OtherControllerDownloadCoordinatesWithMetadataRequestObject
		wantStatus  string
		wantMessage string
	}{
		{
			name:        "nil body",
			request:     OtherControllerDownloadCoordinatesWithMetadataRequestObject{},
			wantStatus:  "body_invalid",
			wantMessage: "Failed to parse Form data.",
		},
		{
			name:        "missing metadata field",
			request:     coordinatesRequest(t, nil, "model.cif"),
			wantStatus:  "body_invalid",
			wantMessage: "Missing scientific metadata.",
		},
		{
			name:        "metadata is not JSON",
			request:     coordinatesRequest(t, map[string]string{"scientificMetadata": "{not json"}, "model.cif"),
			wantStatus:  "body_invalid",
			wantMessage: "Failed to parse scientific metadata to JSON.",
		},
		{
			name:        "empty metadata object",
			request:     coordinatesRequest(t, map[string]string{"scientificMetadata": "{}"}, "model.cif"),
			wantStatus:  "body_invalid",
			wantMessage: "Missing scientific metadata.",
		},
		{
			name:        "missing file",
			request:     coordinatesRequest(t, map[string]string{"scientificMetadata": `{"instrument": {}}`}, ""),
			wantStatus:  "file_invalid",
			wantMessage: "Missing coordinates file.",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			response, err := newTestServer(repoDataDir).OtherControllerDownloadCoordinatesWithMetadata(
				context.Background(), tt.request)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			got, ok := response.(OtherControllerDownloadCoordinatesWithMetadata400JSONResponse)
			if !ok {
				t.Fatalf("response type = %T, want 400 response", response)
			}
			if got.Status == nil || *got.Status != tt.wantStatus {
				t.Errorf("Status = %v, want %q", got.Status, tt.wantStatus)
			}
			if got.Message == nil || *got.Message != tt.wantMessage {
				t.Errorf("Message = %v, want %q", got.Message, tt.wantMessage)
			}
		})
	}
}
