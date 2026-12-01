package onedep

import (
	"encoding/binary"
	"fmt"
	"io"
	"math"
)

// supportedModes lists the MRC voxel data modes accepted for metadata extraction.
var supportedModes = map[uint32]struct{}{
	0: {}, 1: {}, 2: {}, 3: {}, 4: {}, 6: {}, 12: {}, 101: {},
}

// parseMRCPixelSpacing reads an MRC header and returns the pixel spacing in angstroms.
// See https://bio3d.colorado.edu/imod/betaDoc/mrc_format.txt
func parseMRCPixelSpacing(r io.Reader) ([3]float32, error) {
	var spacing [3]float32
	header := make([]byte, headerSize)
	if _, err := io.ReadFull(r, header); err != nil {
		return spacing, fmt.Errorf("failed to read complete header: %w", err)
	}

	var byteOrder binary.ByteOrder
	switch header[machineStamp] {
	case 0x44:
		byteOrder = binary.LittleEndian
	case 0x11:
		byteOrder = binary.BigEndian
	default:
		return spacing, fmt.Errorf("unrecognized MRC machine stamp: 0x%02x", header[machineStamp])
	}

	word := func(index int) uint32 {
		return byteOrder.Uint32(header[index*wordSize : (index+1)*wordSize])
	}

	mode := word(modeWord)
	if _, ok := supportedModes[mode]; !ok {
		return spacing, fmt.Errorf("mode in the header is not described in EM community: %d", mode)
	}

	for i := range spacing {
		cellDim := math.Float32frombits(word(cellDimWord + i))
		spacing[i] = cellDim / float32(word(samplingWord+i))
	}
	return spacing, nil
}
