package webserver

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// repoDataDir points to the real data directory shipped with the repository.
const repoDataDir = "../../data"

func newTestServer(dataDir string) *DepositorWebServerImplementation {
	return &DepositorWebServerImplementation{DataDir: dataDir}
}

func writeFile(t *testing.T, dir, name, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestEmpiarGetSchema_OK(t *testing.T) {
	t.Parallel()
	resp, err := newTestServer(repoDataDir).EmpiarControllerGetSchema(
		context.Background(), EmpiarControllerGetSchemaRequestObject{})
	if err != nil {
		t.Fatal(err)
	}
	ok, isOK := resp.(EmpiarControllerGetSchema200JSONResponse)
	if !isOK {
		t.Fatalf("expected 200 response, got %#v", resp)
	}
	decoded, err := base64.StdEncoding.DecodeString(string(ok))
	if err != nil {
		t.Fatalf("schema is not base64 encoded: %v", err)
	}
	if !json.Valid(decoded) {
		t.Fatal("decoded schema is not valid JSON")
	}
}

func TestEmpiarGetSchema_Errors(t *testing.T) {
	t.Parallel()
	cases := map[string]struct {
		create  bool
		content string
	}{
		"missing file": {create: false},
		"empty file":   {create: true, content: ""},
		"invalid json": {create: true, content: "{not json"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			if tc.create {
				writeFile(t, dir, "empiar_deposition.schema.json", tc.content)
			}

			resp, err := newTestServer(dir).EmpiarControllerGetSchema(
				context.Background(), EmpiarControllerGetSchemaRequestObject{})
			if err != nil {
				t.Fatal(err)
			}
			e, ok := resp.(EmpiarControllerGetSchema500JSONResponse)
			if !ok {
				t.Fatalf("expected 500 response, got %#v", resp)
			}
			if e.Status == nil || *e.Status != "read_schema_failed" {
				t.Errorf("unexpected status: %v", e.Status)
			}
		})
	}
}
