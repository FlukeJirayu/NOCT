package api

import (
	"context"

	"github.com/FlukeJirayu/NOCT/internal/notify"
	"github.com/FlukeJirayu/NOCT/internal/store"
)

func (s *Server) GetSettings(ctx context.Context, _ GetSettingsRequestObject) (GetSettingsResponseObject, error) {
	out, err := s.settings(ctx)
	if err != nil {
		return nil, err
	}
	return GetSettings200JSONResponse(out), nil
}

func (s *Server) UpdateSettings(ctx context.Context, req UpdateSettingsRequestObject) (UpdateSettingsResponseObject, error) {
	refuse := func(field, message string) (UpdateSettingsResponseObject, error) {
		return UpdateSettings422ApplicationProblemPlusJSONResponse{ValidationErrorApplicationProblemPlusJSONResponse(validation([]fieldError{{Field: field, Message: message}}))}, nil
	}
	language, auto := req.Body.AlertLanguage, req.Body.DockerAutoMonitor
	if language == nil && auto == nil {
		return refuse("", "no known setting given")
	}
	if auto != nil && s.Docker == nil {
		return refuse("dockerAutoMonitor", "needs DOCKER_HOST")
	}
	before, err := s.autoMonitorMode(ctx)
	if err != nil {
		return nil, err
	}
	err = s.Store.Tx(ctx, func(q *store.Queries) error {
		if language != nil {
			if err := q.SetAlertLanguage(ctx, string(*language)); err != nil {
				return err
			}
		}
		if auto == nil {
			return nil
		}
		if before == DockerAutoMonitorOff && *auto != DockerAutoMonitorOff {
			if err := q.SetAutoMonitorBaseline(ctx); err != nil {
				return err
			}
		}
		return q.SetAutoMonitorMode(ctx, string(*auto))
	})
	if err != nil {
		return nil, err
	}
	out, err := s.settings(ctx)
	if err != nil {
		return nil, err
	}
	return UpdateSettings200JSONResponse(out), nil
}

func (s *Server) settings(ctx context.Context) (Settings, error) {
	language, err := store.New(s.Store.R).AlertLanguage(ctx)
	if err != nil {
		return Settings{}, err
	}
	auto, err := s.autoMonitorMode(ctx)
	if err != nil {
		return Settings{}, err
	}
	return Settings{
		AlertLanguage:     AlertLanguage(language),
		AlertSample:       notify.Sample(language),
		DockerAutoMonitor: auto,
		DockerConfigured:  s.Docker != nil,
	}, nil
}

// autoMonitorMode is the mode the watcher works in: the stored setting, and
// AutoMonitorDefault (DOCKER_AUTO_MONITOR) until one is stored. Off without Docker, and for
// a stored value this version does not know, so that it never creates monitors by mistake.
func (s *Server) autoMonitorMode(ctx context.Context) (DockerAutoMonitor, error) {
	if s.Docker == nil {
		return DockerAutoMonitorOff, nil
	}
	stored, err := store.New(s.Store.R).AutoMonitorMode(ctx)
	if err != nil {
		return DockerAutoMonitorOff, err
	}
	mode := DockerAutoMonitor(stored)
	if stored == "" {
		mode = s.AutoMonitorDefault
	}
	if !mode.Valid() {
		return DockerAutoMonitorOff, nil
	}
	return mode, nil
}
