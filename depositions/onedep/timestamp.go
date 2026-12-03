//go:generate go run github.com/oapi-codegen/oapi-codegen/v2/cmd/oapi-codegen --config=cfg.yaml openapi.yaml
package onedep

import (
	"encoding/json"
	"time"
)

// oneDepLocation is the timezone OneDep uses for timestamps that have no offset.
var oneDepLocation = time.UTC

// oneDep Server TimeZone in standard

// oneDepLayout is an RFC 3339-like layout without a timezone, as returned by OneDep.
const oneDepLayout = "2006-01-02T15:04:05.999999999"

// Timestamp accepts RFC 3339 and OneDep timestamps without a timezone (as UTC).
type Timestamp struct{ time.Time }

func SetTimeZone(loc *time.Location) {
	if loc != nil {
		oneDepLocation = loc
	}
}

func (t *Timestamp) UnmarshalJSON(data []byte) error {
	var s string
	if err := json.Unmarshal(data, &s); err != nil {
		return err
	}
	if s == "" {
		return nil
	}
	parsed, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		parsed, err = time.ParseInLocation(oneDepLayout, s, oneDepLocation)
	}
	if err != nil {
		return err
	}
	t.Time = parsed
	return nil
}
