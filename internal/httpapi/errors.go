// SPDX-License-Identifier: AGPL-3.0-or-later

package httpapi

import (
	"context"
	"errors"
	"log/slog"

	"github.com/danielgtaylor/huma/v2"

	"github.com/sidelkins/healthbase/internal/auth"
	"github.com/sidelkins/healthbase/internal/domain"
	"github.com/sidelkins/healthbase/internal/service"
)

// Where the fields of a validation error came from, for error locations.
const (
	inBody  = "body"
	inQuery = "query"
)

// apiError converts a service error to an HTTP error: validation problems
// become 422 with one detail per field, missing things 404, and anything else
// a logged 500.
func apiError(ctx context.Context, logger *slog.Logger, err error, location string) error {
	var ve *domain.ValidationError
	if errors.As(err, &ve) {
		details := make([]error, len(ve.Fields))
		for i, f := range ve.Fields {
			details[i] = &huma.ErrorDetail{Location: location + "." + f.Field, Message: f.Message}
		}
		return huma.Error422UnprocessableEntity("validation failed", details...)
	}
	if errors.Is(err, service.ErrNotFound) {
		return huma.Error404NotFound(err.Error())
	}
	logger.ErrorContext(ctx, "request failed", slog.Any("error", err))
	return huma.Error500InternalServerError("internal error")
}

// actor names the authenticated token for the change log.
func actor(ctx context.Context) service.Actor {
	p, _ := auth.PrincipalFrom(ctx)
	return service.APIActor(p.Name)
}
