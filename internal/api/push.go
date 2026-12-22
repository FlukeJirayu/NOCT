package api

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"unicode/utf8"

	"github.com/FlukeJirayu/NOCT/internal/runner"
	"github.com/FlukeJirayu/NOCT/internal/store"
)

const maxPushMsg = 255 // the message reaches the DB and every alert

// push handles both GET and POST /push/{token}. A wrong token and a paused
// monitor get the same 404, so the reply does not tell whether a token exists.
func (s *Server) push(ctx context.Context, token string, status, msg *string, ping *int) (bool, error) {
	row, err := store.New(s.Store.R).GetMonitorByPushToken(ctx, &token)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	m := "OK"
	if msg != nil {
		m = *msg
	}
	if utf8.RuneCountInString(m) > maxPushMsg {
		m = string([]rune(m)[:maxPushMsg])
	}
	err = s.Runner.Push(row.ID, val(status) != "down", m, ping)
	if errors.Is(err, runner.ErrNotFound) {
		return false, nil
	}
	return err == nil, err
}

func pushNotFound() Problem { return Problem{Title: "Not found", Status: http.StatusNotFound} }

func (s *Server) PushHeartbeat(ctx context.Context, req PushHeartbeatRequestObject) (PushHeartbeatResponseObject, error) {
	ok, err := s.push(ctx, req.Token, req.Params.Status, req.Params.Msg, req.Params.Ping)
	if err != nil {
		return nil, err
	}
	if !ok {
		return PushHeartbeat404ApplicationProblemPlusJSONResponse{NotFoundApplicationProblemPlusJSONResponse(pushNotFound())}, nil
	}
	return PushHeartbeat200JSONResponse{PushOkJSONResponse{Ok: true}}, nil
}

func (s *Server) PushHeartbeatPost(ctx context.Context, req PushHeartbeatPostRequestObject) (PushHeartbeatPostResponseObject, error) {
	ok, err := s.push(ctx, req.Token, req.Params.Status, req.Params.Msg, req.Params.Ping)
	if err != nil {
		return nil, err
	}
	if !ok {
		return PushHeartbeatPost404ApplicationProblemPlusJSONResponse{NotFoundApplicationProblemPlusJSONResponse(pushNotFound())}, nil
	}
	return PushHeartbeatPost200JSONResponse{PushOkJSONResponse{Ok: true}}, nil
}
