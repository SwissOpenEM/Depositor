package onedep

type UserInput struct {
	Method      string   `json:"method"`
	Coordinates *bool    `json:"coordinates,omitempty"`
	Country     string   `json:"country"`
	Email       string   `json:"email"`
	Password    *string  `json:"password"`
	OrcidIds    []string `json:"orcidIds"`
	JwtToken    string   `json:"jwtToken"`
}

// getFirstError returns the first error OneDep reported, or nil if it reported none.
func getFirstError(candidates ...*Error) *Error {
	for _, candidate := range candidates {
		if candidate != nil {
			return candidate
		}
	}
	return nil
}

// getErrorIn200 returns the error OneDep reported in a 200 process response, or nil if the body holds none.
// OneDep answers a process request with status 200 both when processing started and when it failed.
func getErrorIn200(body *ProcessDeposition200JSONResponseBody) *Error {
	if body == nil {
		return nil
	}

	oneDepErr, err := body.AsError()
	if err != nil || oneDepErr.Code == "" {
		return nil
	}

	return &oneDepErr
}
