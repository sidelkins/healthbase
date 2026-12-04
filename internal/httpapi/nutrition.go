// SPDX-License-Identifier: AGPL-3.0-or-later

package httpapi

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/sidelkins/healthbase/internal/auth"
	"github.com/sidelkins/healthbase/internal/service"
)

// maxImportBytes caps an uploaded export. A JSON bundle can carry meal photos.
const maxImportBytes = 256 << 20

type ingestNutritionInput struct {
	Body service.NutritionIngest
}

type ingestNutritionOutput struct {
	Body service.NutritionIngestResult
}

type quickAddInput struct {
	Body service.NutritionQuickAdd
}

type quickAddOutput struct {
	Body service.NutritionQuickAddResult
}

type queryNutritionInput struct {
	From  string `query:"from" format:"date" doc:"First local day (YYYY-MM-DD), inclusive. Defaults to 6 days before to."`
	To    string `query:"to" format:"date" doc:"Last local day (YYYY-MM-DD), inclusive. Defaults to today, or 6 days after from."`
	Group string `query:"group" enum:"day,entry" default:"day" doc:"day returns totals per day; entry also lists each day's entries."`
}

type queryNutritionOutput struct {
	Body service.NutritionRange
}

type deleteNutritionInput struct {
	ID int64 `path:"id" minimum:"1" doc:"Id of the entry, as returned by ingest, quick add or queryNutrition."`
}

type importFile struct {
	File huma.FormFile `form:"file" required:"true" doc:"The export: opennutritracker-export.zip (JSON or CSV bundle), or a user_intake.json or user_intake.csv from it."`
}

type importONTInput struct {
	Prune   bool `query:"prune" doc:"Also delete entries imported from OpenNutriTracker earlier that the file no longer holds (deleted in the app), between the file's first and last day."`
	RawBody huma.MultipartFormFiles[importFile]
}

type importOutput struct {
	Body service.ImportResult
}

func registerNutrition(api huma.API, d Deps) {
	huma.Register(api, protect(auth.ScopeIngest, huma.Operation{
		OperationID: "ingestNutrition",
		Method:      http.MethodPost,
		Path:        "/v1/ingest/nutrition",
		Summary:     "Store nutrition entries",
		Description: "Stores a batch of foods or meals from one source. Energy is in kcal and macros in grams. " +
			"Re-sending is safe: an entry with an external_id updates the stored one, and an identical entry " +
			"without one is stored once. The raw request is kept in the ingest log for 30 days.",
		Tags: []string{tagIngest},
	}), func(ctx context.Context, in *ingestNutritionInput) (*ingestNutritionOutput, error) {
		res, err := d.Service.IngestNutrition(ctx, in.Body)
		if err != nil {
			return nil, apiError(ctx, d.Logger, err, inBody)
		}
		return &ingestNutritionOutput{Body: res}, nil
	})

	huma.Register(api, protect(auth.ScopeIngest, huma.Operation{
		OperationID: "quickAddNutrition",
		Method:      http.MethodPost,
		Path:        "/v1/nutrition/quick",
		Summary:     "Log something eaten just now",
		Description: "Logs one food or meal at the current time, for example from a shortcut or when the user tells an " +
			"agent what they ate. Give at least one of calories (kcal), protein_g, carbs_g or fat_g. Returns the stored " +
			"entry and the day's new totals. To log something eaten earlier, use ingestNutrition with logged_at.",
		Tags: []string{tagIngest},
	}), func(ctx context.Context, in *quickAddInput) (*quickAddOutput, error) {
		res, err := d.Service.QuickAddNutrition(ctx, in.Body)
		if err != nil {
			return nil, apiError(ctx, d.Logger, err, inBody)
		}
		return &quickAddOutput{Body: res}, nil
	})

	huma.Register(api, protect(auth.ScopeIngest, huma.Operation{
		OperationID: "deleteNutritionEntry",
		Method:      http.MethodDelete,
		Path:        "/v1/nutrition/{id}",
		Summary:     "Delete a nutrition entry",
		Description: "Removes one entry, for example a quick add with a typo. An entry from a file import comes " +
			"back on the next import unless it is also deleted in the app.",
		Tags:   []string{tagIngest},
		Errors: []int{http.StatusNotFound},
	}), func(ctx context.Context, in *deleteNutritionInput) (*struct{}, error) {
		if err := d.Service.DeleteNutritionEntry(ctx, in.ID); err != nil {
			return nil, apiError(ctx, d.Logger, err, inQuery)
		}
		return nil, nil
	})

	huma.Register(api, protect(auth.ScopeRead, huma.Operation{
		OperationID: "queryNutrition",
		Method:      http.MethodGet,
		Path:        "/v1/nutrition",
		Summary:     "Nutrition for a date range",
		Description: "Returns calories (kcal), protein, carbs and fat (g) for every local day in the range (default: " +
			"the last 7 days including today; at most 366 days), with totals and a daily average over the days that " +
			"have entries. With group=entry, each day also lists its entries. For today's progress towards the " +
			"goals use getStatusToday.",
		Tags: []string{tagRead},
	}), func(ctx context.Context, in *queryNutritionInput) (*queryNutritionOutput, error) {
		res, err := d.Service.QueryNutrition(ctx, service.NutritionQuery{From: in.From, To: in.To, Group: in.Group})
		if err != nil {
			return nil, apiError(ctx, d.Logger, err, inQuery)
		}
		return &queryNutritionOutput{Body: res}, nil
	})

	huma.Register(api, protect(auth.ScopeIngest, huma.Operation{
		OperationID: "importOpenNutriTracker",
		Method:      http.MethodPost,
		Path:        "/v1/import/opennutritracker",
		Summary:     "Import an OpenNutriTracker export",
		Description: "Imports the food diary from the zip OpenNutriTracker writes under Settings → Export / Import " +
			"App Data → Export (JSON or CSV). Importing the same file again changes nothing, and entries edited in " +
			"the app are updated. Entries are assigned to days using the app's \"day starts at\" setting from the " +
			"file and the configured time zone. The whole file is rejected if any entry doesn't parse.",
		Tags:         []string{tagIngest},
		MaxBodyBytes: maxImportBytes,
	}), func(ctx context.Context, in *importONTInput) (*importOutput, error) {
		f := in.RawBody.Data().File
		defer func() { _ = f.Close() }()
		res, err := d.Service.ImportOpenNutriTracker(ctx, f, f.Size, in.Prune)
		if err != nil {
			return nil, apiError(ctx, d.Logger, err, inBody)
		}
		return &importOutput{Body: res}, nil
	})
}
