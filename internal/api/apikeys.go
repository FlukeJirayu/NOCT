package api

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/FlukeJirayu/NOCT/internal/auth"
	"github.com/FlukeJirayu/NOCT/internal/store"
)

func (s *Server) ListApiKeys(ctx context.Context, _ ListApiKeysRequestObject) (ListApiKeysResponseObject, error) {
	rows, err := store.New(s.Store.R).ListApiKeys(ctx)
	if err != nil {
		return nil, err
	}
	items := make([]ApiKey, 0, len(rows))
	for _, k := range rows {
		items = append(items, toApiKey(k))
	}
	return ListApiKeys200JSONResponse{Items: items}, nil
}

func (s *Server) CreateApiKey(ctx context.Context, req CreateApiKeyRequestObject) (CreateApiKeyResponseObject, error) {
	name := strings.TrimSpace(req.Body.Name)
	if name == "" {
		return CreateApiKey422ApplicationProblemPlusJSONResponse{ValidationErrorApplicationProblemPlusJSONResponse(validation([]fieldError{{Field: "name", Message: "must not be blank"}}))}, nil
	}
	now := time.Now()
	var exp *int64
	if req.Body.ExpiresAt != nil {
		if !req.Body.ExpiresAt.After(now) {
			return CreateApiKey422ApplicationProblemPlusJSONResponse{ValidationErrorApplicationProblemPlusJSONResponse(validation([]fieldError{{Field: "expiresAt", Message: "must be in the future"}}))}, nil
		}
		exp = new(req.Body.ExpiresAt.UnixMilli())
	}
	token, prefix, tokenHash, err := auth.NewKey()
	if err != nil {
		return nil, err
	}
	scope := Write
	if req.Body.Scope != nil {
		scope = *req.Body.Scope
	}
	k, err := s.Store.CreateApiKey(ctx, store.CreateApiKeyParams{Name: name, Prefix: prefix, TokenHash: tokenHash, CreatedAt: now.UnixMilli(), ExpiresAt: exp, Scope: string(scope)})
	if err != nil {
		return nil, err
	}
	a := toApiKey(k)
	return CreateApiKey201JSONResponse{Id: a.Id, Name: a.Name, Prefix: a.Prefix, Scope: a.Scope, CreatedAt: a.CreatedAt, ExpiresAt: a.ExpiresAt, LastUsedAt: a.LastUsedAt, Token: token}, nil
}

func (s *Server) DeleteApiKey(ctx context.Context, req DeleteApiKeyRequestObject) (DeleteApiKeyResponseObject, error) {
	n, err := s.Store.DeleteApiKey(ctx, req.ApiKeyId)
	if err != nil {
		return nil, err
	}
	if n == 0 {
		return DeleteApiKey404ApplicationProblemPlusJSONResponse{NotFoundApplicationProblemPlusJSONResponse{Title: "API key not found", Status: http.StatusNotFound}}, nil
	}
	owner := apiKeyOwner(req.ApiKeyId)
	s.Hub.Revoke(func(o string) bool { return o == owner })
	return DeleteApiKey204Response{}, nil
}

func toApiKey(k store.ApiKey) ApiKey {
	return ApiKey{Id: k.ID, Name: k.Name, Prefix: k.Prefix, Scope: ApiKeyScope(k.Scope), CreatedAt: time.UnixMilli(k.CreatedAt).UTC(), ExpiresAt: msTime(k.ExpiresAt), LastUsedAt: msTime(k.LastUsedAt)}
}

func msTime(ms *int64) *time.Time {
	if ms == nil {
		return nil
	}
	return new(time.UnixMilli(*ms).UTC())
}
