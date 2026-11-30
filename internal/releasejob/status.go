package releasejob

import (
	"encoding/json"
	"errors"
	"io"
)

type StatusQuery struct {
	SchemaVersion int    `json:"schema_version"`
	JobID         string `json:"job_id"`
	RequestSHA256 string `json:"request_sha256"`
}

func DecodeStatus(input io.Reader) (StatusQuery, error) {
	limited := &io.LimitedReader{R: input, N: 4097}
	d := json.NewDecoder(limited)
	d.DisallowUnknownFields()
	var q StatusQuery
	if err := d.Decode(&q); err != nil || !errors.Is(d.Decode(new(json.RawMessage)), io.EOF) ||
		limited.N <= 0 || q.SchemaVersion != MaintenanceSchemaVersion || !identifierPattern.MatchString(q.JobID) || !digestPattern.MatchString(q.RequestSHA256) {
		return StatusQuery{}, errors.New("invalid maintenance receipt selector")
	}
	return q, nil
}
