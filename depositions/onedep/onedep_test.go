package onedep

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

var wantPixelSpacing = [3]float32{1.25, 2.5, 3.75}

func mrcHeader(byteOrder binary.ByteOrder, stamp byte, mode uint32) []byte {
	header := make([]byte, headerSize)
	header[machineStamp] = stamp
	byteOrder.PutUint32(header[modeWord*wordSize:], mode)
	sampling := [3]uint32{8, 12, 16}
	cellDimensions := [3]float32{10, 30, 60}
	for i := range sampling {
		byteOrder.PutUint32(header[(samplingWord+i)*wordSize:], sampling[i])
		byteOrder.PutUint32(header[(cellDimWord+i)*wordSize:], math.Float32bits(cellDimensions[i]))
	}
	return header
}

func TestParseMRCPixelSpacing(t *testing.T) {
	for _, mode := range []uint32{0, 1, 2, 3, 4, 6, 12, 101} {
		for _, test := range []struct {
			name      string
			byteOrder binary.ByteOrder
			stamp     byte
		}{
			{name: "little_endian", byteOrder: binary.LittleEndian, stamp: 0x44},
			{name: "big_endian", byteOrder: binary.BigEndian, stamp: 0x11},
		} {
			t.Run(fmt.Sprintf("%s_mode_%d", test.name, mode), func(t *testing.T) {
				got, err := parseMRCPixelSpacing(bytes.NewReader(mrcHeader(test.byteOrder, test.stamp, mode)))
				if err != nil {
					t.Fatalf("parseMRCPixelSpacing() error = %v", err)
				}
				if got != wantPixelSpacing {
					t.Errorf("parseMRCPixelSpacing() = %v, want %v", got, wantPixelSpacing)
				}
			})
		}
	}
}

func TestParseMRCPixelSpacingRejectsInvalidHeaders(t *testing.T) {
	for _, test := range []struct {
		name   string
		header []byte
	}{
		{name: "incomplete", header: mrcHeader(binary.LittleEndian, 0x44, 2)[:headerSize-1]},
		{name: "unknown machine stamp", header: mrcHeader(binary.LittleEndian, 0, 2)},
		{name: "unsupported mode", header: mrcHeader(binary.LittleEndian, 0x44, 5)},
	} {
		t.Run(test.name, func(t *testing.T) {
			if _, err := parseMRCPixelSpacing(bytes.NewReader(test.header)); err == nil {
				t.Fatal("parseMRCPixelSpacing() expected an error")
			}
		})
	}
}

func TestGetMetaReadsGzippedHeaderAndRestoresPosition(t *testing.T) {
	var compressed bytes.Buffer
	writer := gzip.NewWriter(&compressed)
	if _, err := writer.Write(mrcHeader(binary.LittleEndian, 0x44, 2)); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}

	file, err := os.CreateTemp(t.TempDir(), "map-*.mrc.gz")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = file.Close() })
	if _, err := file.Write(compressed.Bytes()); err != nil {
		t.Fatal(err)
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		t.Fatal(err)
	}

	var depositionFile DepositionFile
	if err := depositionFile.getMeta(file, true); err != nil {
		t.Fatalf("getMeta() error = %v", err)
	}
	if depositionFile.PixelSpacing != wantPixelSpacing {
		t.Errorf("PixelSpacing = %v, want %v", depositionFile.PixelSpacing, wantPixelSpacing)
	}
	pos, err := file.Seek(0, io.SeekCurrent)
	if err != nil {
		t.Fatal(err)
	}
	if pos != 0 {
		t.Errorf("file position = %d, want 0", pos)
	}
}

// emd9865Dir holds EMDB entry EMD-9865 maps; they are gitignored, so tests skip when absent.
const emd9865Dir = "../../test/testdata/emd9865"

func openEMD9865(t *testing.T, name string) *os.File {
	t.Helper()
	file, err := os.Open(filepath.Join(emd9865Dir, name))
	if errors.Is(err, fs.ErrNotExist) {
		t.Skipf("test data %s not available", name)
	}
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = file.Close() })
	return file
}

func TestGetMetaWithEMD9865(t *testing.T) {
	for _, test := range []struct {
		file    string
		gzipped bool
		want    float32
	}{
		{file: "emd_9865.map.gz", gzipped: true, want: 0.495},
		{file: "emd_9865_half_map_1.map.gz", gzipped: true, want: 0.5},
		{file: "emd_9865_half_map_2.map.gz", gzipped: true, want: 0.5},
		{file: "emd_9865.map_mask.mrc", gzipped: false, want: 0.5},
		{file: "emd_9865_rawmap.map", gzipped: false, want: 0.5},
	} {
		t.Run(test.file, func(t *testing.T) {
			file := openEMD9865(t, test.file)

			var depositionFile DepositionFile
			if err := depositionFile.getMeta(file, test.gzipped); err != nil {
				t.Fatalf("getMeta() error = %v", err)
			}
			for i, got := range depositionFile.PixelSpacing {
				if math.Abs(float64(got-test.want)) > 1e-6 {
					t.Errorf("PixelSpacing[%d] = %v, want %v", i, got, test.want)
				}
			}
			pos, err := file.Seek(0, io.SeekCurrent)
			if err != nil {
				t.Fatal(err)
			}
			if pos != 0 {
				t.Errorf("file position = %d, want 0", pos)
			}
		})
	}
}

func TestGetMetaWithEMD9865RejectsWrongCompression(t *testing.T) {
	for _, test := range []struct {
		file    string
		gzipped bool
	}{
		{file: "emd_9865_rawmap.map", gzipped: true},
		{file: "emd_9865.map.gz", gzipped: false},
	} {
		t.Run(test.file, func(t *testing.T) {
			file := openEMD9865(t, test.file)

			var depositionFile DepositionFile
			err := depositionFile.getMeta(file, test.gzipped)
			if err == nil {
				t.Fatal("getMeta() expected an error")
			}
			if errors.Is(err, errFileRestore) {
				t.Fatalf("getMeta() unexpected restore error = %v", err)
			}
			if depositionFile.PixelSpacing != ([3]float32{}) {
				t.Errorf("PixelSpacing = %v, want unset", depositionFile.PixelSpacing)
			}
		})
	}
}

func TestReadHeaderIfMapWithEMD9865(t *testing.T) {
	for _, test := range []struct {
		name      string
		file      string
		fileType  FileType
		extension string
		want      float32
	}{
		{name: "primary map gz", file: "emd_9865.map.gz", fileType: VoMap, extension: "gz", want: 0.495},
		{name: "half map 1 gz", file: "emd_9865_half_map_1.map.gz", fileType: HalfMap, extension: "gz", want: 0.5},
		{name: "half map 2 gz", file: "emd_9865_half_map_2.map.gz", fileType: HalfMap, extension: "gz", want: 0.5},
		{name: "mask mrc", file: "emd_9865.map_mask.mrc", fileType: MaskMap, extension: "mrc", want: 0.5},
		{name: "additional map as ccp4", file: "emd_9865_rawmap.map", fileType: AddMap, extension: "ccp4", want: 0.5},
		{name: "unsupported map extension", file: "emd_9865_rawmap.map", fileType: AddMap, extension: "map"},
		{name: "type without mandatory spacing", file: "emd_9865.map_mask.mrc", fileType: AlignmentMaskMap, extension: "mrc"},
		{name: "undecodable header is ignored", file: "emd_9865.map.gz", fileType: VoMap, extension: "mrc"},
	} {
		t.Run(test.name, func(t *testing.T) {
			file := openEMD9865(t, test.file)

			depositionFile := DepositionFile{Name: test.file, Type: test.fileType}
			if oneDepErr := depositionFile.ReadHeaderIfMap(file, test.extension); oneDepErr != nil {
				t.Fatalf("ReadHeaderIfMap() error = %v", oneDepErr)
			}
			want := [3]float32{test.want, test.want, test.want}
			for i, got := range depositionFile.PixelSpacing {
				if math.Abs(float64(got-want[i])) > 1e-6 {
					t.Errorf("PixelSpacing = %v, want %v", depositionFile.PixelSpacing, want)
					break
				}
			}
			pos, err := file.Seek(0, io.SeekCurrent)
			if err != nil {
				t.Fatal(err)
			}
			if pos != 0 {
				t.Errorf("file position = %d, want 0", pos)
			}
		})
	}
}

func TestGetMetaRestoresPositionOnError(t *testing.T) {
	file, err := os.CreateTemp(t.TempDir(), "map-*.mrc.gz")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = file.Close() })
	if _, err := file.Write(make([]byte, 2048)); err != nil {
		t.Fatal(err)
	}
	const start = 100
	if _, err := file.Seek(start, io.SeekStart); err != nil {
		t.Fatal(err)
	}

	var depositionFile DepositionFile
	if err := depositionFile.getMeta(file, true); err == nil {
		t.Fatal("getMeta() expected an error for non-gzip data")
	}
	pos, err := file.Seek(0, io.SeekCurrent)
	if err != nil {
		t.Fatal(err)
	}
	if pos != start {
		t.Errorf("file position = %d, want %d", pos, start)
	}
}

type failingSeekFile struct {
	*os.File
	calls int
}

func (f *failingSeekFile) Seek(offset int64, whence int) (int64, error) {
	f.calls++
	if f.calls > 1 {
		return 0, errors.New("seek failed")
	}
	return f.File.Seek(offset, whence)
}

func TestReadHeaderIfMapPropagatesRestoreFailure(t *testing.T) {
	file, err := os.CreateTemp(t.TempDir(), "map-*.mrc")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = file.Close() })
	if _, err := file.Write(make([]byte, 1024)); err != nil {
		t.Fatal(err)
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		t.Fatal(err)
	}

	depositionFile := DepositionFile{Type: "vo-map"}
	if oneDepErr := depositionFile.ReadHeaderIfMap(&failingSeekFile{File: file}, "mrc"); oneDepErr == nil {
		t.Fatal("ReadHeaderIfMap() expected an error when the file position cannot be restored")
	}
}

func TestUploadFile(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/depositions/D_123/files/" {
			t.Errorf("request = %s %s, want POST /depositions/D_123/files/", r.Method, r.URL.Path)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer test-token" {
			t.Errorf("Authorization = %q, want Bearer test-token", got)
		}
		if err := r.ParseMultipartForm(1024); err != nil {
			t.Errorf("ParseMultipartForm() error = %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		defer func() { _ = r.MultipartForm.RemoveAll() }()
		if r.FormValue("name") != "map.mrc" || r.FormValue("type") != string(VoMap) {
			t.Errorf("unexpected form fields: %v", r.MultipartForm.Value)
		}
		file, header, err := r.FormFile("file")
		if err != nil {
			t.Errorf("FormFile() error = %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		defer func() { _ = file.Close() }()
		content, err := io.ReadAll(file)
		if err != nil {
			t.Errorf("reading uploaded file: %v", err)
		}
		if header.Filename != "map.mrc" || string(content) != "map content" {
			t.Errorf("uploaded file = %q, %q", header.Filename, content)
		}

		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_, _ = io.WriteString(w, `{"id":42,"name":"map.mrc","type":"vo-map","created":"2026-12-01","metadata":{},"errors":[],"warnings":[]}`)
	}))
	defer server.Close()

	client, err := NewClientWithResponses(server.URL, WithHTTPClient(server.Client()))
	if err != nil {
		t.Fatal(err)
	}
	depositionFile := DepositionFile{DId: "D_123", Name: "map.mrc", Type: VoMap}
	request, oneDepErr := depositionFile.PrepareDeposition()
	if oneDepErr != nil {
		t.Fatal(oneDepErr)
	}
	part, err := request.Writer.CreateFormFile("file", depositionFile.Name)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(part, "map content"); err != nil {
		t.Fatal(err)
	}
	if err := request.Writer.Close(); err != nil {
		t.Fatal(err)
	}

	got, oneDepErr := depositionFile.UploadFile(context.Background(), client, request, "test-token")
	if oneDepErr != nil {
		t.Fatalf("UploadFile() error = %v", oneDepErr)
	}
	want := &FileUploadResponse{
		Id: 42, Name: "map.mrc", Type: VoMap, Created: "2026-12-01",
		Metadata: &EMMapMetadata{},
		Errors:   []Error{},
		Warnings: []Error{},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("UploadFile() = %+v, want %+v", got, want)
	}
	if depositionFile.Id != want.Id {
		t.Errorf("stored file ID = %d, want %d", depositionFile.Id, want.Id)
	}
}

func TestUploadFileErrors(t *testing.T) {
	for _, test := range []struct {
		name        string
		status      int
		contentType string
		body        string
		cancel      bool
		wantCode    string
		wantMessage string
	}{
		{name: "locked deposition", status: http.StatusOK, body: `{"code":"locked","message":"Deposition is locked"}`, wantCode: "locked", wantMessage: "Deposition is locked"},
		{name: "invalid request", status: http.StatusBadRequest, body: `{"code":"invalid_file","message":"Invalid file type"}`, wantCode: "invalid_file", wantMessage: "Invalid file type"},
		{name: "unexpected status", status: http.StatusInternalServerError, body: "server unavailable", wantCode: "failed_upload", wantMessage: "500: server unavailable"},
		{name: "malformed JSON", status: http.StatusCreated, body: "{", wantCode: "request_error", wantMessage: "uploading file to OneDep"},
		{name: "missing JSON response", status: http.StatusCreated, contentType: "text/plain", body: "created", wantCode: "decoding_error", wantMessage: "no JSON upload response"},
		{name: "canceled context", cancel: true, wantCode: "request_error", wantMessage: "context canceled"},
	} {
		t.Run(test.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				contentType := test.contentType
				if contentType == "" {
					contentType = "application/json"
				}
				w.Header().Set("Content-Type", contentType)
				w.WriteHeader(test.status)
				_, _ = io.WriteString(w, test.body)
			}))
			defer server.Close()

			client, err := NewClientWithResponses(server.URL, WithHTTPClient(server.Client()))
			if err != nil {
				t.Fatal(err)
			}
			depositionFile := DepositionFile{DId: "D_123", Id: 7, Name: "map.mrc", Type: VoMap}
			request, oneDepErr := depositionFile.PrepareDeposition()
			if oneDepErr != nil {
				t.Fatal(oneDepErr)
			}
			if err := request.Writer.Close(); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if test.cancel {
				cancel()
			}

			got, oneDepErr := depositionFile.UploadFile(ctx, client, request, "test-token")
			if oneDepErr == nil {
				t.Fatal("UploadFile() expected an error")
			}
			if oneDepErr.Code != test.wantCode || !strings.Contains(oneDepErr.Message, test.wantMessage) {
				t.Errorf("UploadFile() error = %+v, want code %q and message containing %q", oneDepErr, test.wantCode, test.wantMessage)
			}
			if got != nil || depositionFile.Id != 7 {
				t.Errorf("failed upload returned %+v and stored file ID %d", got, depositionFile.Id)
			}
		})
	}
}

func TestAddMetadataToFile(t *testing.T) {
	for _, test := range []struct {
		name     string
		spacing  [3]float32
		contour  float32
		details  string
		wantBody string
	}{
		{
			name:     "map metadata",
			spacing:  [3]float32{1.25, 2.5, 3.75},
			contour:  0.75,
			details:  "Primary map",
			wantBody: `{"voxel":{"spacing":{"x":1.25,"y":2.5,"z":3.75},"contour":0.75},"description":"Primary map"}`,
		},
		{
			name:     "zero values",
			wantBody: `{"voxel":{"spacing":{"x":0,"y":0,"z":0},"contour":0},"description":""}`,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			var wantBody map[string]any
			if err := json.Unmarshal([]byte(test.wantBody), &wantBody); err != nil {
				t.Fatal(err)
			}

			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodPost || r.URL.Path != "/depositions/D_123/files/7/metadata" {
					t.Errorf("request = %s %s, want POST /depositions/D_123/files/7/metadata", r.Method, r.URL.Path)
				}
				if got := r.Header.Get("Authorization"); got != "Bearer test-token" {
					t.Errorf("Authorization = %q, want Bearer test-token", got)
				}
				if got := r.Header.Get("Content-Type"); got != "application/json" {
					t.Errorf("Content-Type = %q, want application/json", got)
				}
				var body map[string]any
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Errorf("decoding metadata request: %v", err)
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				if !reflect.DeepEqual(body, wantBody) {
					t.Errorf("metadata body = %#v, want %#v", body, wantBody)
				}

				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, `{"id":42,"name":"map.mrc","type":"vo-map","created":"2026-12-01","metadata":{"description":"Updated map"}}`)
			}))
			defer server.Close()

			client, err := NewClientWithResponses(server.URL, WithHTTPClient(server.Client()))
			if err != nil {
				t.Fatal(err)
			}
			depositionFile := DepositionFile{
				DId:          "D_123",
				Id:           7,
				Name:         "map.mrc",
				Type:         VoMap,
				PixelSpacing: test.spacing,
				ContourLevel: test.contour,
				Details:      test.details,
			}

			got, oneDepErr := depositionFile.AddMetadataToFile(context.Background(), client, "test-token")
			if oneDepErr != nil {
				t.Fatalf("AddMetadataToFile() error = %v", oneDepErr)
			}
			description := "Updated map"
			want := FileResponse{
				Id: 42, Name: "map.mrc", Type: VoMap, Created: "2026-12-01",
				Metadata: &EMMapMetadata{Description: &description},
			}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("AddMetadataToFile() = %+v, want %+v", got, want)
			}
			if depositionFile.Id != 7 || depositionFile.DId != "D_123" {
				t.Errorf("metadata update changed IDs to %q/%d", depositionFile.DId, depositionFile.Id)
			}
		})
	}
}

func TestAddMetadataToFileErrors(t *testing.T) {
	for _, test := range []struct {
		name        string
		status      int
		contentType string
		body        string
		cancel      bool
		wantCode    string
		wantMessage string
	}{
		{name: "invalid metadata", status: http.StatusBadRequest, body: `{"code":"invalid_metadata","message":"Invalid voxel spacing"}`, wantCode: "invalid_metadata", wantMessage: "Invalid voxel spacing"},
		{name: "missing file", status: http.StatusNotFound, body: `{"code":"file_not_found","message":"File not found"}`, wantCode: "file_not_found", wantMessage: "File not found"},
		{name: "unexpected status", status: http.StatusInternalServerError, body: "server unavailable", wantCode: "failed_upload", wantMessage: "500: server unavailable"},
		{name: "created is not success", status: http.StatusCreated, body: `{"id":42}`, wantCode: "failed_upload", wantMessage: `201: {"id":42}`},
		{name: "malformed JSON", status: http.StatusOK, body: "{", wantCode: "request_error", wantMessage: "updating file metadata in OneDep"},
		{name: "missing JSON response", status: http.StatusOK, contentType: "text/plain", body: "updated", wantCode: "decoding_error", wantMessage: "no JSON metadata response"},
		{name: "canceled context", cancel: true, wantCode: "request_error", wantMessage: "context canceled"},
	} {
		t.Run(test.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				contentType := test.contentType
				if contentType == "" {
					contentType = "application/json"
				}
				w.Header().Set("Content-Type", contentType)
				w.WriteHeader(test.status)
				_, _ = io.WriteString(w, test.body)
			}))
			defer server.Close()

			client, err := NewClientWithResponses(server.URL, WithHTTPClient(server.Client()))
			if err != nil {
				t.Fatal(err)
			}
			depositionFile := DepositionFile{DId: "D_123", Id: 7, Name: "map.mrc", Type: VoMap}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if test.cancel {
				cancel()
			}

			got, oneDepErr := depositionFile.AddMetadataToFile(ctx, client, "test-token")
			if oneDepErr == nil {
				t.Fatal("AddMetadataToFile() expected an error")
			}
			if oneDepErr.Code != test.wantCode || !strings.Contains(oneDepErr.Message, test.wantMessage) {
				t.Errorf("AddMetadataToFile() error = %+v, want code %q and message containing %q", oneDepErr, test.wantCode, test.wantMessage)
			}
			if !reflect.DeepEqual(got, FileResponse{}) || depositionFile.Id != 7 || depositionFile.DId != "D_123" {
				t.Errorf("failed metadata update returned %+v and stored IDs %q/%d", got, depositionFile.DId, depositionFile.Id)
			}
		})
	}
}
