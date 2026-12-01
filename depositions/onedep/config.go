package onedep

import (
	"bytes"
	"mime/multipart"
)

// these constants are described in the definition of CCP4 format used for mrc files
const (
	headerSize    = 1024
	wordSize      = 4
	modeWord      = 3
	samplingWord  = 7
	cellDimWord   = 10
	machineStamp  = 212
	numberOfWords = 56
)

var FilesMandatorySpacing = []FileType{VoMap, AddMap, HalfMap, MaskMap}

type UserInput struct {
	Method      string   `json:"method"`
	Coordinates *bool    `json:"coordinates,omitempty"`
	Country     string   `json:"country"`
	Email       string   `json:"email"`
	Password    *string  `json:"password"`
	OrcidIds    []string `json:"orcidIds"`
	JwtToken    string   `json:"jwtToken"`
}

type FileUpload struct {
	Name    string   `json:"name"`
	Type    FileType `json:"type"`
	Contour float32  `json:"contour"`
	Details string   `json:"details"`
}

type DepositionFile struct {
	DId          string
	Id           int
	Name         string
	Type         FileType
	PixelSpacing [3]float32
	ContourLevel float32
	Details      string
}

type FileDepositionRequest struct {
	Body   *bytes.Buffer
	Writer *multipart.Writer
}
