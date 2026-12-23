package api

import (
	"context"
	"crypto/subtle"
	"database/sql"
	"errors"
	"math"
	"net/http"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/FlukeJirayu/NOCT/internal/auth"
	"github.com/FlukeJirayu/NOCT/internal/store"
)

var (
	errSetupDone = errors.New("setup already done")
	setupDone    = Setup409ApplicationProblemPlusJSONResponse{Title: "Setup already done", Status: http.StatusConflict}
)

func (s *Server) Setup(ctx context.Context, req SetupRequestObject) (SetupResponseObject, error) {
	// This endpoint is public, so refuse before the costly hash. The transaction checks again.
	n, err := store.New(s.Store.R).CountUsers(ctx)
	if err != nil {
		return nil, err
	}
	if n > 0 {
		return setupDone, nil
	}
	// Until setup is done anyone who can reach the server could become its admin, so the
	// caller must prove they can read the server's log. Guesses are rate limited like logins.
	ip := clientIPFrom(ctx)
	wait, ok := s.Limiter.Reserve(ip)
	if !ok {
		secs := int(math.Ceil(wait.Seconds()))
		detail := "too many failed attempts"
		return Setup429ApplicationProblemPlusJSONResponse{TooManyRequestsApplicationProblemPlusJSONResponse{
			Body:    Problem{Title: "Too many requests", Status: http.StatusTooManyRequests, Detail: &detail},
			Headers: TooManyRequestsResponseHeaders{RetryAfter: &secs},
		}}, nil
	}
	failed := false
	defer func() { s.Limiter.Release(ip, failed) }()
	if s.SetupToken == "" || subtle.ConstantTimeCompare([]byte(req.Body.SetupToken), []byte(s.SetupToken)) != 1 {
		failed = true
		detail := "wrong setup token; it is in the server log"
		return Setup403ApplicationProblemPlusJSONResponse{Title: "Forbidden", Status: http.StatusForbidden, Detail: &detail}, nil
	}
	hash, err := auth.HashPassword(req.Body.Password)
	if err != nil {
		if errors.Is(err, bcrypt.ErrPasswordTooLong) {
			return Setup422ApplicationProblemPlusJSONResponse{ValidationErrorApplicationProblemPlusJSONResponse(passwordTooLong("password"))}, nil
		}
		return nil, err
	}
	var user store.User
	var cookie *http.Cookie
	// Count and insert in one write transaction so two concurrent setups cannot both succeed.
	err = s.Store.Tx(ctx, func(q *store.Queries) error {
		n, err := q.CountUsers(ctx)
		if err != nil {
			return err
		}
		if n > 0 {
			return errSetupDone
		}
		if user, err = q.CreateUser(ctx, store.CreateUserParams{Username: req.Body.Username, PasswordHash: hash, CreatedAt: time.Now().UnixMilli()}); err != nil {
			return err
		}
		cookie, err = s.Sessions.Create(ctx, q, user.ID)
		return err
	})
	if errors.Is(err, errSetupDone) {
		return setupDone, nil
	}
	if err != nil {
		return nil, err
	}
	c := cookie.String()
	return Setup201JSONResponse{Body: toUser(user), Headers: Setup201ResponseHeaders{SetCookie: &c}}, nil
}

func (s *Server) Login(ctx context.Context, req LoginRequestObject) (LoginResponseObject, error) {
	ip := clientIPFrom(ctx)
	wait, ok := s.Limiter.Reserve(ip)
	if !ok {
		secs := int(math.Ceil(wait.Seconds()))
		detail := "too many failed logins"
		return Login429ApplicationProblemPlusJSONResponse{TooManyRequestsApplicationProblemPlusJSONResponse{
			Body:    Problem{Title: "Too many requests", Status: http.StatusTooManyRequests, Detail: &detail},
			Headers: TooManyRequestsResponseHeaders{RetryAfter: &secs},
		}}, nil
	}

	failed := false
	defer func() { s.Limiter.Release(ip, failed) }()

	u, err := store.New(s.Store.R).GetUserByUsername(ctx, req.Body.Username)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	if !auth.CheckPassword(u.PasswordHash, req.Body.Password) { // empty hash for an unknown user
		failed = true
		detail := "invalid username or password"
		return Login401ApplicationProblemPlusJSONResponse{UnauthorizedApplicationProblemPlusJSONResponse{Title: "Unauthorized", Status: http.StatusUnauthorized, Detail: &detail}}, nil
	}

	cookie, err := s.Sessions.Create(ctx, s.Store.Queries, u.ID)
	if err != nil {
		return nil, err
	}
	c := cookie.String()
	return Login200JSONResponse{Body: toUser(u), Headers: Login200ResponseHeaders{SetCookie: &c}}, nil
}

func (s *Server) Logout(ctx context.Context, _ LogoutRequestObject) (LogoutResponseObject, error) {
	cookie, err := s.Sessions.Delete(ctx, sessionTokenFrom(ctx))
	if err != nil {
		return nil, err
	}
	if token := sessionTokenFrom(ctx); token != "" {
		owner := sessionOwner(token)
		s.Hub.Revoke(func(o string) bool { return o == owner })
	}
	c := cookie.String()
	return Logout204Response{Headers: Logout204ResponseHeaders{SetCookie: &c}}, nil
}

// ChangePassword is cookie-only in the spec. Wrong current passwords count toward the
// login rate limit, so a stolen session cannot be used to guess the password.
func (s *Server) ChangePassword(ctx context.Context, req ChangePasswordRequestObject) (ChangePasswordResponseObject, error) {
	ip := clientIPFrom(ctx)
	wait, ok := s.Limiter.Reserve(ip)
	if !ok {
		secs := int(math.Ceil(wait.Seconds()))
		return ChangePassword429ApplicationProblemPlusJSONResponse{TooManyRequestsApplicationProblemPlusJSONResponse{
			Body:    Problem{Title: "Too many requests", Status: http.StatusTooManyRequests},
			Headers: TooManyRequestsResponseHeaders{RetryAfter: &secs},
		}}, nil
	}
	failed := false
	defer func() { s.Limiter.Release(ip, failed) }()

	uid, token := userIDFrom(ctx), sessionTokenFrom(ctx)
	u, err := store.New(s.Store.R).GetUser(ctx, uid)
	if err != nil {
		return nil, err
	}
	if !auth.CheckPassword(u.PasswordHash, req.Body.CurrentPassword) {
		failed = true
		return ChangePassword422ApplicationProblemPlusJSONResponse{ValidationErrorApplicationProblemPlusJSONResponse(validation([]fieldError{{Field: "currentPassword", Message: "incorrect password"}}))}, nil
	}
	hash, err := auth.HashPassword(req.Body.NewPassword)
	if errors.Is(err, bcrypt.ErrPasswordTooLong) {
		return ChangePassword422ApplicationProblemPlusJSONResponse{ValidationErrorApplicationProblemPlusJSONResponse(passwordTooLong("newPassword"))}, nil
	}
	if err != nil {
		return nil, err
	}
	err = s.Store.Tx(ctx, func(q *store.Queries) error {
		if err := q.UpdatePasswordHash(ctx, store.UpdatePasswordHashParams{PasswordHash: hash, ID: uid}); err != nil {
			return err
		}
		return q.DeleteOtherSessions(ctx, store.DeleteOtherSessionsParams{UserID: uid, TokenHash: auth.Hash(token)})
	})
	if err != nil {
		return nil, err
	}
	keep := sessionOwner(token)
	s.Hub.Revoke(func(o string) bool { return strings.HasPrefix(o, "session:") && o != keep })
	return ChangePassword204Response{}, nil
}

func (s *Server) GetMe(ctx context.Context, _ GetMeRequestObject) (GetMeResponseObject, error) {
	u, err := store.New(s.Store.R).GetUser(ctx, userIDFrom(ctx))
	if err != nil {
		return nil, err
	}
	return GetMe200JSONResponse(toUser(u)), nil
}

func passwordTooLong(field string) Problem {
	return validation([]fieldError{{Field: field, Message: "must be at most 72 bytes"}})
}

func toUser(u store.User) User {
	return User{Id: u.ID, Username: u.Username, CreatedAt: time.UnixMilli(u.CreatedAt).UTC()}
}
