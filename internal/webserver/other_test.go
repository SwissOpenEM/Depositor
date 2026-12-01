package webserver

import (
	"bytes"
	"compress/gzip"
	"errors"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type failingCloser struct {
	closed bool
	err    error
}

func (c *failingCloser) Close() error {
	c.closed = true
	return c.err
}

func TestDeferClose(t *testing.T) {
	var logOutput bytes.Buffer
	previousWriter := log.Writer()
	log.SetOutput(&logOutput)
	t.Cleanup(func() {
		log.SetOutput(previousWriter)
	})

	closeErr := errors.New("close failed")
	closer := &failingCloser{err: closeErr}

	deferClose(closer, "test resource")

	if !closer.closed {
		t.Fatal("Close was not called")
	}
	if got := logOutput.String(); !strings.Contains(got, "failed to close test resource: close failed") {
		t.Errorf("log output = %q", got)
	}
}

func TestIsGzipped(t *testing.T) {
	var compressed bytes.Buffer
	gzipWriter := gzip.NewWriter(&compressed)
	if _, err := gzipWriter.Write([]byte("coordinates")); err != nil {
		t.Fatal(err)
	}
	if err := gzipWriter.Close(); err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name  string
		input []byte
		want  bool
	}{
		{name: "gzip", input: compressed.Bytes(), want: true},
		{name: "plain", input: []byte("plain coordinates"), want: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			reader := bytes.NewReader(tt.input)
			got, err := IsGzipped(reader)
			if err != nil {
				t.Fatalf("IsGzipped() error = %v", err)
			}
			if got != tt.want {
				t.Errorf("IsGzipped() = %v, want %v", got, tt.want)
			}

			position, err := reader.Seek(0, io.SeekCurrent)
			if err != nil {
				t.Fatal(err)
			}
			if position != 0 {
				t.Errorf("reader position = %d, want 0", position)
			}
		})
	}
}

func TestIsGzippedPreservesCurrentPosition(t *testing.T) {
	reader := bytes.NewReader([]byte("x\x1f\x8bremainder"))
	if _, err := reader.Seek(1, io.SeekStart); err != nil {
		t.Fatal(err)
	}

	got, err := IsGzipped(reader)
	if err != nil {
		t.Fatal(err)
	}
	if !got {
		t.Fatal("IsGzipped() = false, want true")
	}

	position, err := reader.Seek(0, io.SeekCurrent)
	if err != nil {
		t.Fatal(err)
	}
	if position != 1 {
		t.Errorf("reader position = %d, want 1", position)
	}
}

func TestIsGzippedRejectsShortInput(t *testing.T) {
	_, err := IsGzipped(bytes.NewReader([]byte{0x1f}))
	if err == nil {
		t.Fatal("IsGzipped() error = nil, want an error")
	}
}

func TestDecompressGzipToFile(t *testing.T) {
	const contents = "data_coordinates\n"

	var compressed bytes.Buffer
	gzipWriter := gzip.NewWriter(&compressed)
	if _, err := io.WriteString(gzipWriter, contents); err != nil {
		t.Fatal(err)
	}
	if err := gzipWriter.Close(); err != nil {
		t.Fatal(err)
	}

	output, err := os.Create(filepath.Join(t.TempDir(), "coordinates.cif"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = output.Close()
	})

	if err := decompressGzipToFile(&compressed, output); err != nil {
		t.Fatalf("decompressGzipToFile() error = %v", err)
	}
	if _, err := output.Seek(0, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	got, err := io.ReadAll(output)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != contents {
		t.Errorf("decompressed contents = %q, want %q", got, contents)
	}
}

func TestDecompressGzipToFileRejectsInvalidData(t *testing.T) {
	tests := []struct {
		name  string
		input []byte
	}{
		{name: "invalid header", input: []byte("not gzip")},
		{name: "truncated stream", input: []byte{0x1f, 0x8b, 0x08}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			output, err := os.Create(filepath.Join(t.TempDir(), "coordinates.cif"))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				_ = output.Close()
			})

			if err := decompressGzipToFile(bytes.NewReader(tt.input), output); err == nil {
				t.Fatal("decompressGzipToFile() error = nil, want an error")
			}
		})
	}
}

func TestIsPDBFile(t *testing.T) {
	tests := []struct {
		name     string
		filename string
		want     bool
	}{
		{name: "plain PDB", filename: "coordinates.pdb", want: true},
		{name: "gzipped PDB", filename: "coordinates.pdb.gz", want: true},
		{name: "plain mmCIF", filename: "coordinates.cif", want: false},
		{name: "gzipped mmCIF", filename: "coordinates.cif.gz", want: false},
		{name: "missing extension separator", filename: "coordinatespdb", want: false},
		{name: "trailing extension", filename: "coordinates.pdb.gz.bak", want: false},
		{name: "uppercase extension", filename: "coordinates.PDB", want: false},
		{name: "empty filename", filename: "", want: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := isPDBFile(tt.filename); got != tt.want {
				t.Errorf("isPDBFile(%q) = %t, want %t", tt.filename, got, tt.want)
			}
		})
	}
}
