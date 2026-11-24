package webserver

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
)

func (i *DepositorWebServerImplementation) EmpiarControllerGetSchema(
	_ context.Context,
	_ EmpiarControllerGetSchemaRequestObject,
) (EmpiarControllerGetSchemaResponseObject, error) {

	schema, err := os.ReadFile(filepath.Join(i.DataDir, "empiar_deposition.schema.json"))

	if err != nil || len(schema) == 0 || !json.Valid(schema) {
		message := "could not read a valid EMPIAR schema"
		status := "read_schema_failed"
		return getErrorResponse[EmpiarControllerGetSchema500JSONResponse](
			status,
			message,
		)
	}

	encoded := base64.StdEncoding.EncodeToString(schema)
	return EmpiarControllerGetSchema200JSONResponse(encoded), nil
}
