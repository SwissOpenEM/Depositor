package webserver

import (
	"bytes"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"log"
	"mime/multipart"
	"os"
	"strings"
)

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

type responseBody interface {
	~struct {
		Message *string `json:"message,omitempty"`
		Status  *string `json:"status,omitempty"`
	}
}

func getErrorResponse[T responseBody](
	status, message string,
) (T, error) {
	return T(ResponseType{
		Status:  &status,
		Message: &message,
	}), nil
}
