package apiresource

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"

	"github.com/portpowered/portos-cli/internal/api"
	"github.com/portpowered/portos-cli/internal/exitcode"
)

// DecodeQuery reads one query object. An unknown field is refused, so a misspelled condition
// cannot widen the set of endpoints it selects.
func DecodeQuery(raw string) (*api.Query, error) {
	decoder := json.NewDecoder(bytes.NewReader([]byte(raw)))
	decoder.DisallowUnknownFields()
	var query *api.Query
	if err := decoder.Decode(&query); err != nil {
		return nil, exitcode.NewInvalidArgument(fmt.Errorf("the query must be a JSON query object such as {\"match\":{\"key\":\"type\",\"value\":\"LIGHT\"}}: %w", err))
	}
	if query == nil {
		return nil, exitcode.NewInvalidArgument(errors.New("the query must be a JSON object, not null"))
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return nil, exitcode.NewInvalidArgument(errors.New("the query must be one JSON object with nothing after it"))
	}
	return query, nil
}
