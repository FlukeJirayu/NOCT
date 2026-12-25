package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"mime"
	"net/http"
	"net/netip"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/getkin/kin-openapi/openapi3filter"
	"github.com/getkin/kin-openapi/routers"

	"github.com/FlukeJirayu/NOCT/internal/auth"
	"github.com/FlukeJirayu/NOCT/internal/store"
)

// maxBodyBytes caps a request body. The largest legitimate one is a monitor whose HTTP
// check sends a custom body and headers, which the spec does not bound.
const maxBodyBytes = 1 << 20

// requireJSON answers 415 for a request body that is not application/json.
func requireJSON(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// /push ignores any body; cron tools often send a form body with POST.
		push := strings.HasPrefix(r.URL.Path, basePath+"/push/")
		if !push && r.ContentLength != 0 && r.Body != nil && r.Body != http.NoBody {
			mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
			if err != nil || mt != "application/json" {
				writeProblem(w, http.StatusUnsupportedMediaType, "Unsupported media type", "request body must be application/json")
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

// csrf requires X-Requested-With: fetch on writes that do not carry a bearer token.
// Browsers cannot add that header cross-site without a CORS preflight, which we never allow.
func csrf(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet, http.MethodHead, http.MethodOptions:
		default:
			_, bearer := auth.BearerToken(r)
			push := strings.HasPrefix(r.URL.Path, basePath+"/push/")
			if !bearer && !push && r.Header.Get("X-Requested-With") != "fetch" {
				writeProblem(w, http.StatusForbidden, "Forbidden", "missing X-Requested-With: fetch header")
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

// httpsRequired is the problem type of a refusal by needsHTTPS. The web UI matches on it.
const httpsRequired = "urn:noct:https-required"

// publicOperations is the one list of operations that work without a login. contract asks every
// other operation for a credential, also one that openapi.yaml calls public.
var publicOperations = map[string]bool{"GetHealth": true, "Setup": true, "Login": true, "PushHeartbeat": true,
	"PushHeartbeatPost": true, "GetPublicStatus": true}

// needsHTTPS lists the operations that carry a password, the setup token, a new API key or a
// configuration file, which can hold every secret.
// With an https PUBLIC_URL they are refused over plain http. oapi-codegen capitalizes the ids.
var needsHTTPS = map[string]bool{"Setup": true, "Login": true, "ChangePassword": true, "CreateApiKey": true,
	"ExportConfiguration": true, "ImportConfiguration": true}

// readOnlyKey is the problem type of a refusal because of the scope of the API key.
const readOnlyKey = "urn:noct:read-only-key"

var errReadOnlyKey = errors.New("read-only API key")

// refusalLog limits the log lines about refusals: one a minute for each source (a peer or an
// API key), so a scanner does not hide the reverse proxy, and maxRefusalSources a minute in all.
type refusalLog[K comparable] struct {
	mu   sync.Mutex
	last map[K]time.Time
}

const maxRefusalSources = 64

func (l *refusalLog[K]) allow(source K, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	maps.DeleteFunc(l.last, func(_ K, t time.Time) bool { return now.Sub(t) >= time.Minute })
	if _, seen := l.last[source]; seen || len(l.last) >= maxRefusalSources {
		return false
	}
	l.last[source] = now
	return true
}

// contract finds the operation in openapi.yaml, enforces its security requirement and
// validates the request against the schema, so handlers receive in-range input.
func (s *Server) contract(router routers.Router, next http.Handler) http.Handler {
	refusals := refusalLog[netip.Addr]{last: map[netip.Addr]time.Time{}}
	keyRefusals := refusalLog[string]{last: map[string]time.Time{}}
	opts := &openapi3filter.Options{AuthenticationFunc: openapi3filter.NoopAuthenticationFunc, MultiError: true}
	opts.WithCustomSchemaErrorFunc(schemaReason)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := context.WithValue(r.Context(), keyClientIP, s.Sessions.Config.ClientIP(r))
		ctx = context.WithValue(ctx, keyBaseURL, baseURL(s.Sessions.Config, r))

		rr := r.Clone(ctx)
		rr.URL.Path = strings.TrimPrefix(r.URL.Path, basePath)
		route, params, err := router.FindRoute(rr)
		// The router ignores a slash at the end too.
		if strings.TrimRight(rr.URL.Path, "/") == publicStatusPath {
			s.servePublicStatus(w, r)
			return
		}
		if err != nil {
			// Refuse here instead of passing the request on: the mux's "GET /x" patterns
			// also match HEAD, which would reach handlers without authentication.
			// The router returns a fresh RouteError each time, so compare the reason.
			if err.Error() == routers.ErrMethodNotAllowed.Error() {
				writeProblem(w, http.StatusMethodNotAllowed, "Method not allowed", "")
			} else {
				writeProblem(w, http.StatusNotFound, "Not found", "")
			}
			return
		}

		// Before authentication, so a refusal says nothing about the credentials and does not
		// count toward the login rate limit.
		if cfg := s.Sessions.Config; needsHTTPS[route.Operation.OperationID] && cfg.Secure() && !cfg.OverHTTPS(r) {
			if peer := auth.Peer(r); refusals.allow(peer, time.Now()) {
				trusted := cfg.Trusted(peer)
				msg := "refused a password or key over plain http: the peer is not in TRUSTED_PROXIES; if it is your reverse proxy, add its address"
				if trusted {
					msg = "refused a password or key over plain http: the trusted proxy did not send X-Forwarded-Proto: https"
				}
				s.Log.Warn(msg, "peer", peer.String(), "trusted", trusted,
					"x_forwarded_proto", fmt.Sprintf("%.32s", strings.Join(r.Header.Values("X-Forwarded-Proto"), ", ")))
			}
			typ := httpsRequired
			detail := "PUBLIC_URL is https, so this request must arrive over https. Open the https address. " +
				"If you did, make the reverse proxy send X-Forwarded-Proto: https, set TRUSTED_PROXIES to its address and restart Noct."
			writeProblemValue(w, Problem{Type: &typ, Title: "HTTPS required", Status: http.StatusForbidden, Detail: &detail})
			return
		}

		if !publicOperations[route.Operation.OperationID] {
			cookieOK, bearerOK := schemes(route)
			var err error
			if ctx, err = s.authenticate(w, r, ctx, cookieOK, bearerOK); err != nil {
				if errors.Is(err, auth.ErrNoSession) || errors.Is(err, auth.ErrNoKey) {
					writeProblem(w, http.StatusUnauthorized, "Unauthorized", "")
					return
				}
				if errors.Is(err, errReadOnlyKey) {
					if key := ownerFrom(ctx); keyRefusals.allow(key, time.Now()) {
						s.Log.Warn("refused a change by a read-only API key", "key_id", strings.TrimPrefix(key, "key:"),
							"method", r.Method, "operation", route.Operation.OperationID)
					}
					typ, detail := readOnlyKey, "This API key can only read. To change something, use a key with full access (scope write)."
					writeProblemValue(w, Problem{Type: &typ, Title: "Read-only API key", Status: http.StatusForbidden, Detail: &detail})
					return
				}
				s.Log.Error("authenticate", "request_id", requestIDFrom(ctx), "err", err)
				writeProblem(w, http.StatusInternalServerError, "Internal server error", "")
				return
			}
		}

		// The csrf rule for writes, for the one GET whose answer has every secret.
		if route.Operation.OperationID == "ExportConfiguration" && sessionTokenFrom(ctx) != "" && r.Header.Get("X-Requested-With") != "fetch" &&
			slices.ContainsFunc(r.URL.Query()["secrets"], func(v string) bool { return v != "false" }) {
			writeProblem(w, http.StatusForbidden, "Forbidden", "missing X-Requested-With: fetch header")
			return
		}

		// Validation buffers the whole body, and rewrites it when it fills in defaults; body keeps
		// what the client sent.
		var body bytes.Buffer
		rr.Body = io.NopCloser(io.TeeReader(http.MaxBytesReader(w, r.Body, maxBodyBytes), &body))
		if route.Operation.OperationID == "ImportConfiguration" {
			err = limitValues(rr)
		}
		if err == nil {
			err = openapi3filter.ValidateRequest(ctx, &openapi3filter.RequestValidationInput{
				Request:    rr,
				PathParams: params,
				Route:      route,
				Options:    opts,
			})
		}
		var tooLarge *http.MaxBytesError
		switch {
		case errors.As(err, &tooLarge):
			writeProblem(w, http.StatusRequestEntityTooLarge, "Request body too large", "request body must be at most 1 MiB")
			return
		case errors.Is(err, os.ErrDeadlineExceeded): // the server's ReadTimeout
			writeProblem(w, http.StatusRequestTimeout, "Request timeout", "request body was not received in time")
			return
		}
		if in := route.Operation.RequestBody; in != nil && body.Len() > 0 {
			dec := json.NewDecoder(&body)
			dec.UseNumber() // as validation does, or a number too large for a float64 ends the check
			schema := in.Value.Content["application/json"].Schema
			badKey, keyErr := checkKeys(dec, appendSchema(nil, schema), nil)
			if badKey != nil { // before err, which would only say that the real key is missing
				writeProblemValue(w, validation([]fieldError{*badKey}))
				return
			}
			if err == nil {
				err = keyErr
			}
		}
		if err != nil {
			writeProblemValue(w, validationProblem(err))
			return
		}
		r = r.WithContext(ctx)
		r.Body = rr.Body // validation read the shared body and left a fresh reader on rr
		next.ServeHTTP(w, r)
	})
}

// schemaReason is the text of a schema error. By default it has the whole schema in it, which
// nobody reads: a file of 1 MiB with only mistakes would take 20 s to refuse.
func schemaReason(err *openapi3.SchemaError) string { return err.Reason }

const (
	maxListItems  = 1000    // the largest maxItems in a configuration file
	maxFileValues = 200_000 // with field names; an exported file of 1 MiB has about 130,000
)

// limitValues refuses a configuration file with too many values before the schema sees it:
// validation takes over 1 KB for each wrong one, and 1 MiB has room for 500,000.
func limitValues(r *http.Request) error {
	b, err := io.ReadAll(r.Body)
	if err != nil {
		return err
	}
	r.Body = io.NopCloser(bytes.NewReader(b))
	d := json.NewDecoder(bytes.NewReader(b))
	var lists []int // the number of items so far of each open list, or -1 for an open object
	for total := 0; ; {
		tok, err := d.Token()
		if err != nil {
			return nil // the end, or a syntax error, which validation reports
		}
		if tok == json.Delim(']') || tok == json.Delim('}') {
			lists = lists[:len(lists)-1]
			continue
		}
		if total++; total > maxFileValues {
			return errors.New("the file has too many values")
		}
		if n := len(lists) - 1; n >= 0 && lists[n] >= 0 {
			if lists[n]++; lists[n] > maxListItems {
				return fmt.Errorf("a list has more than %d items", maxListItems)
			}
		}
		switch tok {
		case json.Delim('['):
			lists = append(lists, 0)
		case json.Delim('{'):
			lists = append(lists, -1)
		}
	}
}

// schemes reports which credentials the operation accepts (its own security list, or
// the spec default). An operation that accepts neither is refused, unless it is in publicOperations.
func schemes(route *routers.Route) (cookie, bearer bool) {
	sec := route.Spec.Security
	if route.Operation.Security != nil {
		sec = *route.Operation.Security
	}
	for _, req := range sec {
		_, c := req["cookieAuth"]
		_, b := req["bearerAuth"]
		cookie, bearer = cookie || c, bearer || b
	}
	return cookie, bearer
}

// authenticate checks the request's credential and puts the user, and the session token
// for cookies, into ctx. A bearer header is decisive: a bad key is refused even when a
// valid cookie is also sent, because csrf let the request through on that header alone.
// This is the one place that enforces the scope of a key: without scope write, only GET and
// HEAD pass, whatever the operation, so an operation added later is refused by default.
func (s *Server) authenticate(w http.ResponseWriter, r *http.Request, ctx context.Context, cookieOK, bearerOK bool) (context.Context, error) {
	if token, ok := auth.BearerToken(r); ok {
		k, err := s.Sessions.AuthenticateKey(ctx, token)
		if err != nil {
			return ctx, err
		}
		ctx = context.WithValue(ctx, keyCredential, apiKeyOwner(k.ID))
		readOnly := k.Scope != string(Write)
		if readOnly && r.Method != http.MethodGet && r.Method != http.MethodHead {
			return ctx, errReadOnlyKey
		}
		if !bearerOK {
			return ctx, auth.ErrNoKey
		}
		// Keys belong to the installation, which has one admin.
		uid, err := store.New(s.Store.R).FirstUserID(ctx)
		if err != nil {
			return ctx, err
		}
		return context.WithValue(context.WithValue(ctx, keyUserID, uid), keyReadOnly, readOnly), nil
	}
	if !cookieOK {
		return ctx, auth.ErrNoKey
	}
	uid, token, renew, err := s.Sessions.Authenticate(r)
	if err != nil {
		return ctx, err
	}
	if renew != nil {
		http.SetCookie(w, renew)
	}
	ctx = context.WithValue(context.WithValue(ctx, keyUserID, uid), keySessionToken, token)
	return context.WithValue(ctx, keyCredential, sessionOwner(token)), nil
}

// maxFieldErrors keeps the answer to a broken import file short; a form never has this many.
const maxFieldErrors = 100

// validationProblem maps kin-openapi errors to 422 with per-field errors, or 400 when
// the body or a parameter could not be parsed at all.
func validationProblem(err error) Problem {
	p := Problem{Title: "Validation failed", Status: http.StatusUnprocessableEntity}
	var fields []struct {
		Field   string `json:"field"`
		Message string `json:"message"`
	}
	add := func(field, msg string) {
		fields = append(fields, struct {
			Field   string `json:"field"`
			Message string `json:"message"`
		}{field, msg})
	}

	var walk func(err error, field string)
	walk = func(err error, field string) {
		var multi openapi3.MultiError
		var reqErr *openapi3filter.RequestError
		var schemaErr *openapi3.SchemaError
		var parseErr *openapi3filter.ParseError
		switch {
		case errors.As(err, &multi):
			for _, e := range multi {
				walk(e, field)
			}
		case errors.As(err, &parseErr):
			p.Title, p.Status = "Bad request", http.StatusBadRequest
			add(field, parseErr.Error())
		case errors.As(err, &reqErr):
			if reqErr.Parameter != nil {
				field = reqErr.Parameter.Name
			}
			if reqErr.Err == nil {
				add(field, reqErr.Reason)
				return
			}
			walk(reqErr.Err, field)
		case errors.As(err, &schemaErr):
			f := strings.Join(schemaErr.JSONPointer(), ".")
			if field != "" && f != "" {
				f = field + "." + f
			} else if f == "" {
				f = field
			}
			add(f, schemaErr.Reason)
		default:
			add(field, err.Error())
		}
	}
	walk(err, "")

	p.Errors = &[]struct {
		Field   string `json:"field"`
		Message string `json:"message"`
	}{}
	*p.Errors = append(*p.Errors, fields[:min(len(fields), maxFieldErrors)]...)
	return p
}
