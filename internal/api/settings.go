package api

import (
	"context"

	"github.com/FlukeJirayu/NOCT/internal/notify"
	"github.com/FlukeJirayu/NOCT/internal/store"
)

func (s *Server) GetSettings(ctx context.Context, _ GetSettingsRequestObject) (GetSettingsResponseObject, error) {
	language, err := store.New(s.Store.R).AlertLanguage(ctx)
	if err != nil {
		return nil, err
	}
	return GetSettings200JSONResponse(toSettings(language)), nil
}

func (s *Server) UpdateSettings(ctx context.Context, req UpdateSettingsRequestObject) (UpdateSettingsResponseObject, error) {
	in := req.Body.AlertLanguage
	if in == nil {
		return UpdateSettings422ApplicationProblemPlusJSONResponse{ValidationErrorApplicationProblemPlusJSONResponse(validation([]fieldError{{Message: "no known setting given"}}))}, nil
	}
	if err := s.Store.SetAlertLanguage(ctx, string(*in)); err != nil {
		return nil, err
	}
	return UpdateSettings200JSONResponse(toSettings(string(*in))), nil
}

func toSettings(language string) Settings {
	return Settings{AlertLanguage: AlertLanguage(language), AlertSample: notify.Sample(language)}
}
