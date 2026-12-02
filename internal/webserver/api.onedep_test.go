package webserver

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/SwissOpenEM/Depositor/depositions/onedep"
	"github.com/gin-gonic/gin"
)

const testToken = "test-jwt"

// mockOneDep starts a fake OneDep server that answers POST /depositions/new
// with the given status and body, and hands the received request to inspect.
func mockOneDep(
	t *testing.T,
	status int,
	responseBody string,
	inspect func(t *testing.T, r *http.Request, body []byte),
) *DepositorWebServerImplementation {
	t.Helper()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/depositions/new" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
			return
		}
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("reading request body: %v", err)
		}
		if inspect != nil {
			inspect(t, r, body)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, responseBody)
	}))
	t.Cleanup(srv.Close)

	client, err := onedep.NewClientWithResponses(srv.URL)
	if err != nil {
		t.Fatalf("creating OneDep client: %v", err)
	}
	return &DepositorWebServerImplementation{OneDepClient: client}
}

func validCreateRequest() OneDepControllerCreateNewDepositionRequestObject {
	coordinates := true
	return OneDepControllerCreateNewDepositionRequestObject{
		Body: &RequestCreate{
			Country:     "Switzerland",
			Email:       "user@example.org",
			JwtToken:    testToken,
			Method:      "single",
			OrcidIds:    []string{"0000-0002-1825-0097"},
			Coordinates: &coordinates,
		},
	}
}

const depositionCreatedJSON = `{
	"id": "D_800001",
	"bmrb_id": "",
	"emdb_id": "EMD-12345",
	"pdb_id": "",
	"email": "user@example.org",
	"created": "2026-11-17T10:00:00Z",
	"last_login": "2026-11-17T10:00:00Z",
	"hold_exp_date": "",
	"site": "PDBe",
	"site_url": "https://example.org/D_800001",
	"status": "DEP",
	"title": "",
	"experiments": [{"type": "em", "subtype": "single", "coordinates": true}]
}`

func TestOneDepControllerCreateNewDeposition_Success(t *testing.T) {
	t.Parallel()

	server := mockOneDep(t, http.StatusCreated, depositionCreatedJSON, func(t *testing.T, r *http.Request, body []byte) {
		if got := r.Header.Get("Authorization"); got != "Bearer "+testToken {
			t.Errorf("Authorization = %q, want %q", got, "Bearer "+testToken)
		}
		if got := r.Header.Get("Content-Type"); got != "application/json" {
			t.Errorf("Content-Type = %q, want application/json", got)
		}

		var sent struct {
			Country     string           `json:"country"`
			Email       string           `json:"email"`
			Users       []string         `json:"users"`
			Experiments []map[string]any `json:"experiments"`
		}
		if err := json.Unmarshal(body, &sent); err != nil {
			t.Fatalf("request body is not valid JSON: %v (%s)", err, body)
		}
		if sent.Country != "Switzerland" || sent.Email != "user@example.org" {
			t.Errorf("country/email = %q/%q", sent.Country, sent.Email)
		}
		if len(sent.Users) != 1 || sent.Users[0] != "0000-0002-1825-0097" {
			t.Errorf("users = %v", sent.Users)
		}
		if len(sent.Experiments) != 1 {
			t.Fatalf("experiments = %v, want exactly one", sent.Experiments)
		}
		exp := sent.Experiments[0]
		if exp["type"] != "em" || exp["subtype"] != "single" || exp["coordinates"] != true {
			t.Errorf("experiment = %v, want em/single/coordinates=true", exp)
		}
	})

	response, err := server.OneDepControllerCreateNewDeposition(context.Background(), validCreateRequest())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	got, ok := response.(OneDepControllerCreateNewDeposition201JSONResponse)
	if !ok {
		t.Fatalf("response type = %T, want 201 response (%+v)", response, response)
	}
	if got.Id == nil || *got.Id != "D_800001" {
		t.Errorf("Id = %v, want D_800001", got.Id)
	}
	if got.EmdbId == nil || *got.EmdbId != "EMD-12345" {
		t.Errorf("EmdbId = %v, want EMD-12345", got.EmdbId)
	}
	if got.Created == nil || got.Created.UTC().Format("2006-01-02T15:04:05Z") != "2026-11-17T10:00:00Z" {
		t.Errorf("Created = %v, want 2026-11-17T10:00:00Z", got.Created)
	}
	if got.Status == nil || *got.Status != "DEP" {
		t.Errorf("Status = %v, want DEP", got.Status)
	}
	if got.Errors != nil {
		t.Errorf("Errors = %+v, want nil", got.Errors)
	}
}

func TestOneDepControllerCreateNewDeposition_OneDepErrors(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		status      int
		body        string
		want500     bool
		wantStatus  string
		wantMessage string
	}{
		{
			name:        "200 with error body (e.g. wrong country)",
			status:      http.StatusOK,
			body:        `{"code": "invalid_country", "message": "Country not recognised"}`,
			wantStatus:  "invalid_country",
			wantMessage: "Country not recognised",
		},
		{
			name:        "400 bad request",
			status:      http.StatusBadRequest,
			body:        `{"code": "bad_request", "message": "email is invalid"}`,
			wantStatus:  "bad_request",
			wantMessage: "email is invalid",
		},
		{
			name:        "404 not found",
			status:      http.StatusNotFound,
			body:        `{"code": "not_found", "message": "user not found"}`,
			wantStatus:  "not_found",
			wantMessage: "user not found",
		},
		{
			name:       "unexpected 500 from OneDep",
			status:     http.StatusInternalServerError,
			body:       `{"code": "boom", "message": "internal"}`,
			want500:    true,
			wantStatus: "unexpected_onedep_response",
		},
		{
			name:       "undecodable 201 body",
			status:     http.StatusCreated,
			body:       `not json`,
			want500:    false,
			wantStatus: "onedep_request_failed",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			server := mockOneDep(t, tt.status, tt.body, nil)
			response, err := server.OneDepControllerCreateNewDeposition(context.Background(), validCreateRequest())
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}

			var got ResponseType
			if tt.want500 {
				r, ok := response.(OneDepControllerCreateNewDeposition500JSONResponse)
				if !ok {
					t.Fatalf("response type = %T, want 500 response", response)
				}
				got = ResponseType(r)
			} else {
				r, ok := response.(OneDepControllerCreateNewDeposition400JSONResponse)
				if !ok {
					t.Fatalf("response type = %T, want 400 response", response)
				}
				got = ResponseType(r)
			}

			if got.Status == nil || *got.Status != tt.wantStatus {
				t.Errorf("Status = %v, want %q", got.Status, tt.wantStatus)
			}
			if tt.wantMessage != "" && (got.Message == nil || *got.Message != tt.wantMessage) {
				t.Errorf("Message = %v, want %q", got.Message, tt.wantMessage)
			}
		})
	}
}

func TestOneDepControllerCreateNewDeposition_InvalidInput(t *testing.T) {
	t.Parallel()

	invalidMethod := validCreateRequest()
	invalidMethod.Body.Method = "xray"

	tests := []struct {
		name       string
		request    OneDepControllerCreateNewDepositionRequestObject
		wantStatus string
	}{
		{name: "nil body", request: OneDepControllerCreateNewDepositionRequestObject{}, wantStatus: "invalid_request_body"},
		{name: "unsupported method", request: invalidMethod, wantStatus: "invalid_method"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			// OneDep must not be called for invalid input.
			server := mockOneDep(t, http.StatusCreated, depositionCreatedJSON, func(t *testing.T, _ *http.Request, _ []byte) {
				t.Error("OneDep was called for invalid input")
			})

			response, err := server.OneDepControllerCreateNewDeposition(context.Background(), tt.request)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			got, ok := response.(OneDepControllerCreateNewDeposition400JSONResponse)
			if !ok {
				t.Fatalf("response type = %T, want 400 response", response)
			}
			if got.Status == nil || *got.Status != tt.wantStatus {
				t.Errorf("Status = %v, want %q", got.Status, tt.wantStatus)
			}
		})
	}
}

func TestOneDepControllerCreateNewDeposition_OneDepUnreachable(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.NotFoundHandler())
	url := srv.URL
	srv.Close() // nothing listens on this URL anymore

	client, err := onedep.NewClientWithResponses(url)
	if err != nil {
		t.Fatal(err)
	}
	server := &DepositorWebServerImplementation{OneDepClient: client}

	response, err := server.OneDepControllerCreateNewDeposition(context.Background(), validCreateRequest())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	got, ok := response.(OneDepControllerCreateNewDeposition400JSONResponse)
	if !ok {
		t.Fatalf("response type = %T, want 400 response", response)
	}
	if got.Status == nil || *got.Status != "onedep_request_failed" {
		t.Errorf("Status = %v, want onedep_request_failed", got.Status)
	}
}

// mockOneDepProcess starts a fake OneDep server that answers
// POST /depositions/D_800001/process with the given status and body.
func mockOneDepProcess(t *testing.T, status int, responseBody string) *DepositorWebServerImplementation {
	t.Helper()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/depositions/D_800001/process" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
			return
		}
		if got := r.Header.Get("Authorization"); got != "Bearer "+testToken {
			t.Errorf("Authorization = %q, want %q", got, "Bearer "+testToken)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, responseBody)
	}))
	t.Cleanup(srv.Close)

	client, err := onedep.NewClientWithResponses(srv.URL)
	if err != nil {
		t.Fatalf("creating OneDep client: %v", err)
	}
	return &DepositorWebServerImplementation{OneDepClient: client}
}

func validProcessRequest() OneDepControllerProcessRequestObject {
	return OneDepControllerProcessRequestObject{
		DepID:        "D_800001",
		FormdataBody: &OneDepControllerProcessFormdataRequestBody{JwtToken: testToken},
	}
}

func TestOneDepControllerProcess_HTTPFormEncodings(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		body func(t *testing.T, token string) ([]byte, string)
	}{
		{
			name: "url encoded",
			body: func(t *testing.T, token string) ([]byte, string) {
				t.Helper()
				values := url.Values{}
				if token != "" {
					values.Set("jwtToken", token)
				}
				return []byte(values.Encode()), "application/x-www-form-urlencoded"
			},
		},
		{
			name: "multipart",
			body: func(t *testing.T, token string) ([]byte, string) {
				t.Helper()
				var body bytes.Buffer
				writer := multipart.NewWriter(&body)
				if token != "" {
					if err := writer.WriteField("jwtToken", token); err != nil {
						t.Fatalf("writing JWT token: %v", err)
					}
				}
				if err := writer.Close(); err != nil {
					t.Fatalf("closing multipart writer: %v", err)
				}
				return body.Bytes(), writer.FormDataContentType()
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			for _, token := range []string{testToken, ""} {
				name := "valid token"
				wantStatus := http.StatusOK
				if token == "" {
					name = "missing token"
					wantStatus = http.StatusBadRequest
				}
				t.Run(name, func(t *testing.T) {
					server := mockOneDepProcess(t, http.StatusOK, `{"status": "started", "action": "process"}`)
					router := gin.New()
					RegisterHandlers(router, NewStrictHandler(server, nil))

					body, contentType := tt.body(t, token)

					request := httptest.NewRequest(http.MethodPost, "/onedep/D_800001/process", bytes.NewReader(body))
					request.Header.Set("Content-Type", contentType)
					recorder := httptest.NewRecorder()
					router.ServeHTTP(recorder, request)
					if recorder.Code != wantStatus {
						t.Fatalf("status = %d, want %d; body: %s", recorder.Code, wantStatus, recorder.Body.String())
					}
				})
			}
		})
	}
}

func TestOneDepControllerProcess_Success(t *testing.T) {
	t.Parallel()

	server := mockOneDepProcess(t, http.StatusOK, `{"status": "started", "action": "process"}`)

	response, err := server.OneDepControllerProcess(context.Background(), validProcessRequest())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	got, ok := response.(OneDepControllerProcess200JSONResponse)
	if !ok {
		t.Fatalf("response type = %T, want 200 response (%+v)", response, response)
	}
	if got.DepID == nil || *got.DepID != "D_800001" {
		t.Errorf("DepID = %v, want D_800001", got.DepID)
	}
}

func TestOneDepControllerProcess_OneDepErrors(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		status      int
		body        string
		wantStatus  string
		wantMessage string
	}{
		{
			name:        "200 with error body (e.g. files missing)",
			status:      http.StatusOK,
			body:        `{"code": "missing_files", "message": "Required files were not uploaded"}`,
			wantStatus:  "missing_files",
			wantMessage: "Required files were not uploaded",
		},
		{
			name:        "400 bad request",
			status:      http.StatusBadRequest,
			body:        `{"code": "bad_request", "message": "invalid parameters"}`,
			wantStatus:  "bad_request",
			wantMessage: "invalid parameters",
		},
		{
			name:        "404 not found",
			status:      http.StatusNotFound,
			body:        `{"code": "not_found", "message": "deposition not found"}`,
			wantStatus:  "not_found",
			wantMessage: "deposition not found",
		},
		{
			name:        "unexpected 500 from OneDep",
			status:      http.StatusInternalServerError,
			body:        `{"code": "boom", "message": "internal"}`,
			wantStatus:  "process_failed",
			wantMessage: `OneDep returned status 500: {"code": "boom", "message": "internal"}`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			server := mockOneDepProcess(t, tt.status, tt.body)
			response, err := server.OneDepControllerProcess(context.Background(), validProcessRequest())
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}

			got, ok := response.(OneDepControllerProcess400JSONResponse)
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

func oneDepUploadRequest(t *testing.T, fields map[string]string, filename string, content []byte) OneDepControllerUploadFileRequestObject {
	t.Helper()

	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	for name, value := range fields {
		if err := writer.WriteField(name, value); err != nil {
			t.Fatal(err)
		}
	}
	if filename != "" {
		part, err := writer.CreateFormFile("file", filename)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := part.Write(content); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}

	return OneDepControllerUploadFileRequestObject{
		DepID: "D_800001",
		Body:  multipart.NewReader(&body, writer.Boundary()),
	}
}

func TestOneDepControllerUploadFile_Flow(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		name           string
		fileType       onedep.FileType
		gzipped        bool
		uploadStatus   int
		metadataStatus int
	}{
		{name: "non-map", fileType: onedep.FscXml, uploadStatus: http.StatusCreated},
		{name: "primary map", fileType: onedep.VoMap, uploadStatus: http.StatusCreated, metadataStatus: http.StatusOK},
		{name: "additional map", fileType: onedep.AddMap, uploadStatus: http.StatusCreated, metadataStatus: http.StatusOK},
		{name: "half map", fileType: onedep.HalfMap, uploadStatus: http.StatusCreated, metadataStatus: http.StatusOK},
		{name: "mask map", fileType: onedep.MaskMap, uploadStatus: http.StatusCreated, metadataStatus: http.StatusOK},
		{name: "gzipped map", fileType: onedep.VoMap, gzipped: true, uploadStatus: http.StatusCreated, metadataStatus: http.StatusOK},
		{name: "upload rejected", fileType: onedep.VoMap, uploadStatus: http.StatusBadRequest},
		{name: "metadata rejected", fileType: onedep.VoMap, uploadStatus: http.StatusCreated, metadataStatus: http.StatusBadRequest},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			content := make([]byte, 1024)
			content[212] = 0x44
			binary.LittleEndian.PutUint32(content[3*4:], 2)
			for axis, spacing := range []float32{1.25, 2.5, 3.75} {
				binary.LittleEndian.PutUint32(content[(7+axis)*4:], 1)
				binary.LittleEndian.PutUint32(content[(10+axis)*4:], math.Float32bits(spacing))
			}
			content = append(content, []byte("voxel data")...)
			filename := "source.mrc"
			if test.gzipped {
				var compressed bytes.Buffer
				writer := gzip.NewWriter(&compressed)
				if _, err := writer.Write(content); err != nil {
					t.Fatal(err)
				}
				if err := writer.Close(); err != nil {
					t.Fatal(err)
				}
				content = compressed.Bytes()
				filename += ".gz"
			}

			uploadCalls, metadataCalls := 0, 0
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodPost {
					t.Errorf("method = %s, want POST", r.Method)
				}
				if got := r.Header.Get("Authorization"); got != "Bearer "+testToken {
					t.Errorf("Authorization = %q, want Bearer %s", got, testToken)
				}
				w.Header().Set("Content-Type", "application/json")

				switch r.URL.Path {
				case "/depositions/D_800001/files/":
					uploadCalls++
					if err := r.ParseMultipartForm(maxFormMemory); err != nil {
						t.Errorf("parsing uploaded form: %v", err)
						w.WriteHeader(http.StatusBadRequest)
						return
					}
					defer deferRemoveForm(r.MultipartForm)
					if r.FormValue("name") != "submitted.mrc" || r.FormValue("type") != string(test.fileType) {
						t.Errorf("unexpected form fields: %v", r.MultipartForm.Value)
					}
					file, header, err := r.FormFile("file")
					if err != nil {
						t.Errorf("opening uploaded file: %v", err)
						w.WriteHeader(http.StatusBadRequest)
						return
					}
					defer deferClose(file, "test upload")
					gotContent, err := io.ReadAll(file)
					if err != nil {
						t.Errorf("reading uploaded file: %v", err)
					}
					if header.Filename != "submitted.mrc" || !bytes.Equal(gotContent, content) {
						t.Error("uploaded filename or content changed unexpectedly")
					}

					w.WriteHeader(test.uploadStatus)
					if test.uploadStatus == http.StatusBadRequest {
						_, _ = io.WriteString(w, `{"code":"rejected","message":"Rejected by OneDep"}`)
						return
					}
					_, _ = fmt.Fprintf(w, `{"id":42,"name":"submitted.mrc","type":%q,"created":"2026-12-01","warnings":[],"errors":[]}`, test.fileType)

				case "/depositions/D_800001/files/42/metadata":
					metadataCalls++
					if test.metadataStatus == 0 {
						t.Error("metadata must not be sent for this upload")
						w.WriteHeader(http.StatusBadRequest)
						return
					}
					var body onedep.UpdateFileMetadataJSONRequestBody
					if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
						t.Errorf("decoding metadata: %v", err)
					}
					if body.Description == nil || *body.Description != "Map description" {
						t.Errorf("description = %v, want Map description", body.Description)
					}
					if body.Voxel == nil {
						t.Error("missing voxel metadata")
					} else if body.Voxel.Contour != 0.75 || body.Voxel.Spacing.X != 1.25 || body.Voxel.Spacing.Y != 2.5 || body.Voxel.Spacing.Z != 3.75 {
						t.Errorf("unexpected voxel metadata: %+v", body.Voxel)
					}

					w.WriteHeader(test.metadataStatus)
					if test.metadataStatus == http.StatusBadRequest {
						_, _ = io.WriteString(w, `{"code":"rejected","message":"Rejected by OneDep"}`)
						return
					}
					_, _ = fmt.Fprintf(w, `{"id":42,"name":"submitted.mrc","type":%q,"created":"2026-12-01","metadata":{"description":"Map description"}}`, test.fileType)

				default:
					t.Errorf("unexpected request path: %s", r.URL.Path)
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			t.Cleanup(upstream.Close)

			client, err := onedep.NewClientWithResponses(upstream.URL)
			if err != nil {
				t.Fatal(err)
			}
			server := &DepositorWebServerImplementation{OneDepClient: client}
			request := oneDepUploadRequest(t, map[string]string{
				"jwtToken":     testToken,
				"fileMetadata": fmt.Sprintf(`{"name":"submitted.mrc","type":%q,"contour":0.75,"details":"Map description"}`, test.fileType),
			}, filename, content)

			response, err := server.OneDepControllerUploadFile(context.Background(), request)
			if err != nil {
				t.Fatal(err)
			}
			wantMetadataCalls := 0
			if test.metadataStatus != 0 {
				wantMetadataCalls = 1
			}
			if uploadCalls != 1 || metadataCalls != wantMetadataCalls {
				t.Errorf("upload/metadata calls = %d/%d, want 1/%d", uploadCalls, metadataCalls, wantMetadataCalls)
			}
			if test.uploadStatus == http.StatusBadRequest || test.metadataStatus == http.StatusBadRequest {
				got, ok := response.(OneDepControllerUploadFile400JSONResponse)
				if !ok {
					t.Fatalf("response type = %T, want 400 response", response)
				}
				if got.Status == nil || *got.Status != "rejected" || got.Message == nil || *got.Message != "Rejected by OneDep" {
					t.Errorf("unexpected error response: %+v", got)
				}
				return
			}

			got, ok := response.(OneDepControllerUploadFile200JSONResponse)
			if !ok {
				t.Fatalf("response type = %T, want 200 response", response)
			}
			if got.Id == nil || *got.Id != 42 || got.Name == nil || *got.Name != "submitted.mrc" || got.Type == nil || string(*got.Type) != string(test.fileType) {
				t.Errorf("unexpected file response: %+v", got)
			}
			if test.metadataStatus != 0 && (got.Metadata == nil || (*got.Metadata)["description"] != "Map description") {
				t.Errorf("metadata = %v, want updated description", got.Metadata)
			}
		})
	}
}

func TestOneDepControllerUploadFile_InvalidInput(t *testing.T) {
	t.Parallel()

	validMetadata := `{"name":"file.xml","type":"fsc-xml"}`
	request := func(metadata, token, filename string) OneDepControllerUploadFileRequestObject {
		return oneDepUploadRequest(t, map[string]string{
			"fileMetadata": metadata,
			"jwtToken":     token,
		}, filename, []byte("file content"))
	}
	for _, test := range []struct {
		name       string
		request    OneDepControllerUploadFileRequestObject
		wantStatus string
	}{
		{name: "nil body", wantStatus: "invalid_request_body"},
		{
			name: "malformed multipart",
			request: OneDepControllerUploadFileRequestObject{
				Body: multipart.NewReader(strings.NewReader("invalid multipart body"), "boundary"),
			},
			wantStatus: "form_invalid",
		},
		{name: "missing file", request: request(validMetadata, testToken, ""), wantStatus: "form_invalid"},
		{name: "missing token", request: request(validMetadata, "", "file.xml"), wantStatus: "form_invalid"},
		{name: "missing metadata", request: request("", testToken, "file.xml"), wantStatus: "form_invalid"},
		{name: "empty metadata", request: request("{}", testToken, "file.xml"), wantStatus: "form_invalid"},
		{name: "null metadata", request: request("null", testToken, "file.xml"), wantStatus: "form_invalid"},
		{name: "missing metadata type", request: request(`{"name":"file.xml"}`, testToken, "file.xml"), wantStatus: "form_invalid"},
		{name: "missing metadata name", request: request(`{"type":"fsc-xml"}`, testToken, "file.xml"), wantStatus: "form_invalid"},
		{name: "malformed metadata", request: request("{", testToken, "file.xml"), wantStatus: "JSON_invalid"},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			server := &DepositorWebServerImplementation{}
			response, err := server.OneDepControllerUploadFile(context.Background(), test.request)
			if err != nil {
				t.Fatal(err)
			}
			got, ok := response.(OneDepControllerUploadFile400JSONResponse)
			if !ok {
				t.Fatalf("response type = %T, want 400 response", response)
			}
			if got.Status == nil || *got.Status != test.wantStatus {
				t.Errorf("status = %v, want %s", got.Status, test.wantStatus)
			}
		})
	}
}

func TestOneDepControllerUploadFile_TemporaryFileCleanup(t *testing.T) {
	tempDir := t.TempDir()
	t.Setenv("TMPDIR", tempDir)

	request := oneDepUploadRequest(t, map[string]string{
		"fileMetadata": "{}",
		"jwtToken":     testToken,
	}, "large.mrc", make([]byte, maxFormMemory+1))

	server := &DepositorWebServerImplementation{}
	response, err := server.OneDepControllerUploadFile(context.Background(), request)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := response.(OneDepControllerUploadFile400JSONResponse); !ok {
		t.Fatalf("response type = %T, want 400 response", response)
	}
	files, err := os.ReadDir(tempDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 0 {
		t.Errorf("multipart temporary files were not removed: %v", files)
	}
}

func TestOneDepControllerAddCoordinates_Flow(t *testing.T) {
	t.Parallel()

	metadata, err := json.Marshal(loadSample(t))
	if err != nil {
		t.Fatal(err)
	}
	const coordinates = `data_model
#
loop_
_atom_site.id
_atom_site.Cartn_x
_atom_site.Cartn_y
_atom_site.Cartn_z
1 11.125 22.25 33.5
#
`

	for _, test := range []struct {
		name         string
		gzipped      bool
		uploadStatus int
	}{
		{name: "mmCIF", uploadStatus: http.StatusCreated},
		{name: "gzipped mmCIF", gzipped: true, uploadStatus: http.StatusCreated},
		{name: "upload rejected", uploadStatus: http.StatusBadRequest},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			content := []byte(coordinates)
			filename := "model.cif"
			if test.gzipped {
				var compressed bytes.Buffer
				writer := gzip.NewWriter(&compressed)
				if _, err := writer.Write(content); err != nil {
					t.Fatal(err)
				}
				if err := writer.Close(); err != nil {
					t.Fatal(err)
				}
				content = compressed.Bytes()
				filename += ".gz"
			}

			uploadCalls := 0
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				uploadCalls++
				if r.Method != http.MethodPost || r.URL.Path != "/depositions/D_800001/files/" {
					t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
					http.NotFound(w, r)
					return
				}
				if got := r.Header.Get("Authorization"); got != "Bearer "+testToken {
					t.Errorf("Authorization = %q, want Bearer %s", got, testToken)
				}
				if err := r.ParseMultipartForm(maxFormMemory); err != nil {
					t.Errorf("parsing uploaded form: %v", err)
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				defer deferRemoveForm(r.MultipartForm)
				if r.FormValue("name") != "coordinates.cif" || r.FormValue("type") != "co-cif" {
					t.Errorf("unexpected form fields: %v", r.MultipartForm.Value)
				}

				file, header, err := r.FormFile("file")
				if err != nil {
					t.Errorf("opening uploaded file: %v", err)
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				defer deferClose(file, "test coordinates upload")
				if header.Filename != "coordinates.cif" {
					t.Errorf("filename = %q, want coordinates.cif", header.Filename)
				}
				cif, err := io.ReadAll(file)
				if err != nil {
					t.Errorf("reading uploaded file: %v", err)
				}
				for _, want := range []string{
					"_atom_site.Cartn_x",
					"11.125",
					"22.25",
					"33.5",
					"_em_image_recording.average_exposure_time",
					"_em_software.name",
				} {
					if !strings.Contains(string(cif), want) {
						t.Errorf("uploaded mmCIF is missing %q", want)
					}
				}

				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(test.uploadStatus)
				if test.uploadStatus == http.StatusBadRequest {
					_, _ = io.WriteString(w, `{"code":"rejected","message":"Rejected by OneDep"}`)
					return
				}
				_, _ = io.WriteString(w, `{"id":42,"name":"coordinates.cif","type":"co-cif","created":"2026-12-01","warnings":[],"errors":[]}`)
			}))
			t.Cleanup(upstream.Close)

			client, err := onedep.NewClientWithResponses(upstream.URL)
			if err != nil {
				t.Fatal(err)
			}
			server := &DepositorWebServerImplementation{DataDir: repoDataDir, OneDepClient: client}
			upload := oneDepUploadRequest(t, map[string]string{
				"jwtToken":           testToken,
				"scientificMetadata": string(metadata),
			}, filename, content)

			response, err := server.OneDepControllerAddCoordinates(context.Background(), OneDepControllerAddCoordinatesRequestObject{
				DepID: upload.DepID,
				Body:  upload.Body,
			})
			if err != nil {
				t.Fatal(err)
			}
			if uploadCalls != 1 {
				t.Errorf("upload calls = %d, want 1", uploadCalls)
			}
			if test.uploadStatus == http.StatusBadRequest {
				got, ok := response.(OneDepControllerAddCoordinates400JSONResponse)
				if !ok {
					t.Fatalf("response type = %T, want 400 response", response)
				}
				if got.Status == nil || *got.Status != "rejected" || got.Message == nil || *got.Message != "Rejected by OneDep" {
					t.Errorf("unexpected error response: %+v", got)
				}
				return
			}

			got, ok := response.(OneDepControllerAddCoordinates200JSONResponse)
			if !ok {
				t.Fatalf("response type = %T, want 200 response", response)
			}
			if got.Id == nil || *got.Id != 42 || got.Name == nil || *got.Name != "coordinates.cif" || got.Type == nil || string(*got.Type) != "co-cif" {
				t.Errorf("unexpected file response: %+v", got)
			}
		})
	}
}

func TestOneDepControllerAddCoordinates_InvalidInput(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		name        string
		token       string
		metadata    string
		filename    string
		wantStatus  string
		wantMessage string
	}{
		{name: "nil body", wantStatus: "invalid_request_body", wantMessage: "request body is required"},
		{name: "malformed multipart", wantStatus: "body_invalid", wantMessage: "Failed to parse Form data."},
		{name: "missing token", wantStatus: "form_invalid", wantMessage: "Missing JWT token for OneDep API."},
		{name: "missing metadata", token: testToken, wantStatus: "body_invalid", wantMessage: "Missing scientific metadata."},
		{name: "malformed metadata", token: testToken, metadata: "{", wantStatus: "body_invalid", wantMessage: "Failed to parse scientific metadata to JSON."},
		{name: "empty metadata", token: testToken, metadata: "{}", wantStatus: "body_invalid", wantMessage: "Missing scientific metadata."},
		{name: "null metadata", token: testToken, metadata: "null", wantStatus: "body_invalid", wantMessage: "Missing scientific metadata."},
		{name: "missing file", token: testToken, metadata: `{"instrument":{}}`, wantStatus: "file_invalid", wantMessage: "Missing coordinates file."},
		{name: "truncated gzip", token: testToken, metadata: `{"instrument":{}}`, filename: "model.cif.gz", wantStatus: "file_invalid", wantMessage: "failed to decompress file:"},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			fields := map[string]string{"jwtToken": test.token}
			if test.metadata != "" {
				fields["scientificMetadata"] = test.metadata
			}
			upload := oneDepUploadRequest(t, fields, test.filename, []byte{0x1f, 0x8b, 0x08})
			request := OneDepControllerAddCoordinatesRequestObject{DepID: upload.DepID, Body: upload.Body}
			switch test.name {
			case "nil body":
				request.Body = nil
			case "malformed multipart":
				request.Body = multipart.NewReader(strings.NewReader("invalid multipart body"), "boundary")
			}

			server := &DepositorWebServerImplementation{}
			response, err := server.OneDepControllerAddCoordinates(context.Background(), request)
			if err != nil {
				t.Fatal(err)
			}
			got, ok := response.(OneDepControllerAddCoordinates400JSONResponse)
			if !ok {
				t.Fatalf("response type = %T, want 400 response", response)
			}
			if got.Status == nil || *got.Status != test.wantStatus {
				t.Errorf("Status = %v, want %q", got.Status, test.wantStatus)
			}
			if got.Message == nil || !strings.HasPrefix(*got.Message, test.wantMessage) {
				t.Errorf("Message = %v, want prefix %q", got.Message, test.wantMessage)
			}
		})
	}
}

func TestOneDepControllerAddCoordinates_TemporaryFileCleanup(t *testing.T) {
	tempDir := t.TempDir()
	t.Setenv("TMPDIR", tempDir)

	upload := oneDepUploadRequest(t, map[string]string{
		"jwtToken":           testToken,
		"scientificMetadata": `{"instrument":{}}`,
	}, "model.pdb", make([]byte, maxFormMemory+1))

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	server := &DepositorWebServerImplementation{}
	response, err := server.OneDepControllerAddCoordinates(ctx, OneDepControllerAddCoordinatesRequestObject{
		DepID: upload.DepID,
		Body:  upload.Body,
	})
	if err != nil {
		t.Fatal(err)
	}
	got, ok := response.(OneDepControllerAddCoordinates400JSONResponse)
	if !ok {
		t.Fatalf("response type = %T, want 400 response", response)
	}
	if got.Status == nil || *got.Status != "pdb_extract_fails" {
		t.Errorf("Status = %v, want pdb_extract_fails", got.Status)
	}
	files, err := os.ReadDir(tempDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 0 {
		t.Errorf("temporary files were not removed: %v", files)
	}
}

func TestOneDepControllerAddMetadata_Flow(t *testing.T) {
	tempDir := t.TempDir()
	t.Setenv("TMPDIR", tempDir)

	metadata, err := json.Marshal(loadSample(t))
	if err != nil {
		t.Fatal(err)
	}

	for _, test := range []struct {
		name         string
		uploadStatus int
	}{
		{name: "success", uploadStatus: http.StatusCreated},
		{name: "upload rejected", uploadStatus: http.StatusBadRequest},
	} {
		t.Run(test.name, func(t *testing.T) {
			uploadCalls := 0
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				uploadCalls++
				if r.Method != http.MethodPost || r.URL.Path != "/depositions/D_800001/files/" {
					t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
					http.NotFound(w, r)
					return
				}
				if got := r.Header.Get("Authorization"); got != "Bearer "+testToken {
					t.Errorf("Authorization = %q, want Bearer %s", got, testToken)
				}
				if err := r.ParseMultipartForm(maxFormMemory); err != nil {
					t.Errorf("parsing uploaded form: %v", err)
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				defer deferRemoveForm(r.MultipartForm)
				if r.FormValue("name") != "metadata.cif" || r.FormValue("type") != "md-cif" {
					t.Errorf("unexpected form fields: %v", r.MultipartForm.Value)
				}

				file, header, err := r.FormFile("file")
				if err != nil {
					t.Errorf("opening uploaded file: %v", err)
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				defer deferClose(file, "test metadata upload")
				if header.Filename != "metadata.cif" {
					t.Errorf("filename = %q, want metadata.cif", header.Filename)
				}
				cif, err := io.ReadAll(file)
				if err != nil {
					t.Errorf("reading uploaded file: %v", err)
				}
				for _, want := range []string{
					"_em_image_recording.average_exposure_time",
					"_em_software.name",
				} {
					if !strings.Contains(string(cif), want) {
						t.Errorf("uploaded mmCIF is missing %q", want)
					}
				}

				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(test.uploadStatus)
				if test.uploadStatus == http.StatusBadRequest {
					_, _ = io.WriteString(w, `{"code":"rejected","message":"Rejected by OneDep"}`)
					return
				}
				_, _ = io.WriteString(w, `{"id":42,"name":"metadata.cif","type":"md-cif","created":"2026-12-01","warnings":[],"errors":[]}`)
			}))
			t.Cleanup(upstream.Close)

			client, err := onedep.NewClientWithResponses(upstream.URL)
			if err != nil {
				t.Fatal(err)
			}
			server := &DepositorWebServerImplementation{DataDir: repoDataDir, OneDepClient: client}
			upload := oneDepUploadRequest(t, map[string]string{
				"jwtToken":           testToken,
				"scientificMetadata": string(metadata),
			}, "", nil)

			response, err := server.OneDepControllerAddMetadata(context.Background(), OneDepControllerAddMetadataRequestObject{
				DepID: upload.DepID,
				Body:  upload.Body,
			})
			if err != nil {
				t.Fatal(err)
			}
			if uploadCalls != 1 {
				t.Errorf("upload calls = %d, want 1", uploadCalls)
			}
			files, err := os.ReadDir(tempDir)
			if err != nil {
				t.Fatal(err)
			}
			if len(files) != 0 {
				t.Errorf("temporary files were not removed: %v", files)
			}
			if test.uploadStatus == http.StatusBadRequest {
				got, ok := response.(OneDepControllerAddMetadata400JSONResponse)
				if !ok {
					t.Fatalf("response type = %T, want 400 response", response)
				}
				if got.Status == nil || *got.Status != "rejected" || got.Message == nil || *got.Message != "Rejected by OneDep" {
					t.Errorf("unexpected error response: %+v", got)
				}
				return
			}

			got, ok := response.(OneDepControllerAddMetadata200JSONResponse)
			if !ok {
				t.Fatalf("response type = %T, want 200 response", response)
			}
			if got.Id == nil || *got.Id != 42 || got.Name == nil || *got.Name != "metadata.cif" || got.Type == nil || string(*got.Type) != "md-cif" {
				t.Errorf("unexpected file response: %+v", got)
			}
		})
	}
}

func TestOneDepControllerAddMetadata_InvalidInput(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		name        string
		token       string
		metadata    string
		wantStatus  string
		wantMessage string
	}{
		{name: "nil body", wantStatus: "invalid_request_body", wantMessage: "request body is required"},
		{name: "malformed multipart", wantStatus: "body_invalid", wantMessage: "Failed to parse Form data."},
		{name: "missing token", wantStatus: "form_invalid", wantMessage: "Missing JWT token for OneDep API."},
		{name: "missing metadata", token: testToken, wantStatus: "body_invalid", wantMessage: "Missing scientific metadata."},
		{name: "malformed metadata", token: testToken, metadata: "{", wantStatus: "body_invalid", wantMessage: "Failed to parse scientific metadata to JSON."},
		{name: "empty metadata", token: testToken, metadata: "{}", wantStatus: "body_invalid", wantMessage: "Missing scientific metadata."},
		{name: "null metadata", token: testToken, metadata: "null", wantStatus: "body_invalid", wantMessage: "Missing scientific metadata."},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			fields := map[string]string{"jwtToken": test.token}
			if test.metadata != "" {
				fields["scientificMetadata"] = test.metadata
			}
			upload := oneDepUploadRequest(t, fields, "", nil)
			request := OneDepControllerAddMetadataRequestObject{DepID: upload.DepID, Body: upload.Body}
			switch test.name {
			case "nil body":
				request.Body = nil
			case "malformed multipart":
				request.Body = multipart.NewReader(strings.NewReader("invalid multipart body"), "boundary")
			}

			server := &DepositorWebServerImplementation{}
			response, err := server.OneDepControllerAddMetadata(context.Background(), request)
			if err != nil {
				t.Fatal(err)
			}
			got, ok := response.(OneDepControllerAddMetadata400JSONResponse)
			if !ok {
				t.Fatalf("response type = %T, want 400 response", response)
			}
			if got.Status == nil || *got.Status != test.wantStatus {
				t.Errorf("Status = %v, want %q", got.Status, test.wantStatus)
			}
			if got.Message == nil || *got.Message != test.wantMessage {
				t.Errorf("Message = %v, want %q", got.Message, test.wantMessage)
			}
		})
	}
}

func TestOneDepControllerAddMetadata_MultipartFileCleanup(t *testing.T) {
	tempDir := t.TempDir()
	t.Setenv("TMPDIR", tempDir)

	upload := oneDepUploadRequest(t, map[string]string{
		"jwtToken":           testToken,
		"scientificMetadata": "{}",
	}, "unused.bin", make([]byte, maxFormMemory+1))

	server := &DepositorWebServerImplementation{}
	response, err := server.OneDepControllerAddMetadata(context.Background(), OneDepControllerAddMetadataRequestObject{
		DepID: upload.DepID,
		Body:  upload.Body,
	})
	if err != nil {
		t.Fatal(err)
	}
	got, ok := response.(OneDepControllerAddMetadata400JSONResponse)
	if !ok {
		t.Fatalf("response type = %T, want 400 response", response)
	}
	if got.Status == nil || *got.Status != "body_invalid" {
		t.Errorf("Status = %v, want body_invalid", got.Status)
	}
	files, err := os.ReadDir(tempDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 0 {
		t.Errorf("temporary files were not removed: %v", files)
	}
}
