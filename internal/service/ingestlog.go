// SPDX-License-Identifier: AGPL-3.0-or-later

package service

import (
	"context"
	"fmt"

	"github.com/sidelkins/healthbase/internal/db"
)

// IngestRecord is one raw ingest request, kept for debugging payload formats.
type IngestRecord struct {
	Source      string
	Endpoint    string
	ContentType string
	Payload     []byte
	Result      string
}

// LogIngest stores rec in the ingest log, stamped with the current time.
func (s *Service) LogIngest(ctx context.Context, rec IngestRecord) error {
	if _, err := s.q.InsertIngestLog(ctx, db.InsertIngestLogParams{
		Source:      rec.Source,
		Endpoint:    rec.Endpoint,
		ReceivedAt:  db.FormatTime(s.clock.Now()),
		ContentType: rec.ContentType,
		Payload:     rec.Payload,
		Result:      rec.Result,
	}); err != nil {
		return fmt.Errorf("log ingest: %w", err)
	}
	return nil
}
