// Package api serves the plugin's HTTP routes under /plugins/{plugin_id}.
package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"runtime/debug"
	"time"

	"github.com/gorilla/mux"
	"github.com/mattermost/mattermost/server/public/model"
	"github.com/mattermost/mattermost/server/public/plugin"
	"github.com/mattermost/mattermost/server/public/pluginapi/experimental/bot/logger"

	"github.com/devgears-pro/mattermost-plugin-google-meet/server/meeting"
)

// Handler routes the requests the server forwards to the plugin's ServeHTTP hook.
type Handler struct {
	pluginAPI plugin.API
	meetings  *meeting.Service
	router    *mux.Router
}

// NewHandler serves the plugin's authenticated routes under /api/v1 and the OAuth callback.
func NewHandler(pluginAPI plugin.API, meetings *meeting.Service) *Handler {
	h := &Handler{pluginAPI: pluginAPI, meetings: meetings}
	h.router = h.initRouter()
	return h
}

func (h *Handler) initRouter() *mux.Router {
	router := mux.NewRouter()

	// The Mattermost server forwards plugin requests without the panic recovery,
	// body size limit, or security headers it applies to its own REST API.
	// logRequests comes first so it records the 500 written by recoverPanic.
	router.Use(h.logRequests, h.recoverPanic, limitRequestBody, setSecurityHeaders)

	// The OAuth callback is a top-level browser redirect from Google, so it cannot rely on a
	// Mattermost session header. It is protected by the one-time CSRF state checked by the
	// meeting service. Register it before the /api/v1 subrouter so it bypasses
	// MattermostAuthorizationRequired.
	router.HandleFunc("/api/v1/oauth/callback", h.handleOAuthCallback)

	apiRouter := router.PathPrefix("/api/v1").Subrouter()
	apiRouter.Use(h.MattermostAuthorizationRequired)

	// The server only checks CSRF tokens on non-GET requests, so anything that changes
	// state must use POST, PUT, PATCH or DELETE.
	apiRouter.HandleFunc("/start", h.handleStart).Methods(http.MethodPost)

	return router
}

type pluginContextKey struct{}

// ServeHTTP has the plugin hook's signature; the plugin's ServeHTTP passes its arguments straight through.
// The root URL is <siteUrl>/plugins/pro.devgears.google-meet/api/v1/.
func (h *Handler) ServeHTTP(c *plugin.Context, w http.ResponseWriter, r *http.Request) {
	h.router.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), pluginContextKey{}, c)))
}

// MattermostAuthorizationRequired can trust Mattermost-User-ID because the server sets it only after authenticating the request.
// Requests from other plugins arrive without a user ID and are rejected here; routes meant for
// them should check Mattermost-Plugin-ID against an allowlist instead.
func (h *Handler) MattermostAuthorizationRequired(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		userID := r.Header.Get("Mattermost-User-ID")
		if userID == "" {
			writeError(w, r, http.StatusUnauthorized, "Not authorized", nil)
			return
		}

		next.ServeHTTP(w, r)
	})
}

// maxRequestBodyBytes bounds how much of a request body a handler will read.
// Raise it for endpoints that legitimately accept larger payloads.
const maxRequestBodyBytes = 1 << 20 // 1 MiB

type loggerContextKey struct{}

// requestLogger returns the logger attached by logRequests, which tags every line with the requesting user.
func requestLogger(r *http.Request) logger.Logger {
	return r.Context().Value(loggerContextKey{}).(logger.Logger)
}

// logRequests attaches a request-scoped logger and logs every request at debug level,
// since the server doesn't log plugin requests.
func (h *Handler) logRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		log := logger.New(h.pluginAPI).With(logger.LogContext{
			"user_id": r.Header.Get("Mattermost-User-ID"),
		})
		r = r.WithContext(context.WithValue(r.Context(), loggerContextKey{}, log))
		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}

		next.ServeHTTP(rec, r)

		// The query string is omitted because it may carry OAuth codes, state or other secrets.
		log.With(logger.LogContext{
			"method":   r.Method,
			"path":     r.URL.Path,
			"status":   rec.status,
			"duration": time.Since(start).String(),
		}).Debugf("HTTP request")
	})
}

type statusRecorder struct {
	http.ResponseWriter
	status      int
	wroteHeader bool
}

// WriteHeader records only the first status, since later ones never reach the client.
func (r *statusRecorder) WriteHeader(status int) {
	if !r.wroteHeader {
		r.status = status
		r.wroteHeader = true
	}
	r.ResponseWriter.WriteHeader(status)
}

func (r *statusRecorder) Write(b []byte) (int, error) {
	r.wroteHeader = true
	return r.ResponseWriter.Write(b)
}

// Unwrap lets http.ResponseController reach the underlying writer.
func (r *statusRecorder) Unwrap() http.ResponseWriter {
	return r.ResponseWriter
}

// recoverPanic stops a panicking handler from crashing the plugin process.
// The server deactivates a plugin that crashes repeatedly.
func (h *Handler) recoverPanic(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		defer func() {
			if panicVal := recover(); panicVal != nil {
				requestLogger(r).With(logger.LogContext{
					"path":  r.URL.Path,
					"panic": fmt.Sprint(panicVal),
					"stack": string(debug.Stack()),
				}).Errorf("Recovered from panic in HTTP handler")
				// Once the response has started, an error body would be appended to it.
				if !rec.wroteHeader {
					http.Error(w, "Internal server error", http.StatusInternalServerError)
				}
			}
		}()

		next.ServeHTTP(rec, r)
	})
}

func limitRequestBody(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, maxRequestBodyBytes)
		next.ServeHTTP(w, r)
	})
}

func setSecurityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		next.ServeHTTP(w, r)
	})
}

type startRequest struct {
	ChannelID string `json:"channel_id"`
}

type startResponse struct {
	MeetingURL string `json:"meeting_url"`
}

func (h *Handler) handleStart(w http.ResponseWriter, r *http.Request) {
	var body startRequest
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, r, http.StatusBadRequest, "Request body must be valid JSON", nil)
		return
	}
	if !model.IsValidId(body.ChannelID) {
		writeError(w, r, http.StatusBadRequest, "Invalid channel ID", nil)
		return
	}

	meetingURL, err := h.meetings.Start(pluginContext(r), r.URL.Path, r.Header.Get("Mattermost-User-ID"), body.ChannelID)
	if err != nil {
		writeMeetingError(w, r, err, "Failed to start a Google Meet call")
		return
	}

	writeJSON(w, r, http.StatusOK, startResponse{MeetingURL: meetingURL})
}

const (
	callbackSuccessHTML = `<!doctype html>
<html lang="en">
<head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1"><title>Google Meet connected</title></head>
<body><h1>Google Meet is connected</h1><p>You can close this tab and return to Mattermost.</p></body>
</html>
`
	callbackDeniedHTML = `<!doctype html>
<html lang="en">
<head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1"><title>Google Meet authorization cancelled</title></head>
<body><h1>Google authorization was cancelled</h1><p>You can close this tab and run <code>/meet connect</code> again in Mattermost.</p></body>
</html>
`
	callbackFailureHTML = `<!doctype html>
<html lang="en">
<head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1"><title>Google Meet connection failed</title></head>
<body><h1>Couldn’t connect the Google account</h1><p>Ask a Mattermost system administrator to check the Google Meet plugin settings and logs, then run <code>/meet connect</code> again.</p></body>
</html>
`
)

func (h *Handler) handleOAuthCallback(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	query := r.URL.Query()
	err := h.meetings.HandleOAuthCallback(pluginContext(r), r.URL.Path, query.Get("state"), query.Get("code"), query.Get("error"))
	if err != nil {
		requestLogger(r).WithError(err).Errorf("Google OAuth callback failed")
		status := http.StatusInternalServerError
		body := callbackFailureHTML
		if errors.Is(err, meeting.ErrInvalidOAuthState) || errors.Is(err, meeting.ErrOAuthDenied) {
			status = http.StatusBadRequest
		}
		if errors.Is(err, meeting.ErrOAuthDenied) {
			body = callbackDeniedHTML
		}
		writeHTML(w, status, body)
		return
	}

	writeHTML(w, http.StatusOK, callbackSuccessHTML)
}

func writeHTML(w http.ResponseWriter, status int, body string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Frame-Options", "DENY")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, body)
}

// writeMeetingError turns meeting errors into responses. Unexpected errors are logged and
// replaced with a generic message, since they can hold internal details.
func writeMeetingError(w http.ResponseWriter, r *http.Request, err error, failure string) {
	switch {
	case errors.Is(err, meeting.ErrInvalidChannel):
		writeError(w, r, http.StatusBadRequest, "Invalid channel ID", nil)
	case errors.Is(err, meeting.ErrForbidden):
		writeError(w, r, http.StatusForbidden, "You don't have permission to post in this channel", nil)
	case errors.Is(err, meeting.ErrChannelNotFound):
		writeError(w, r, http.StatusNotFound, "Channel not found", nil)
	case errors.Is(err, meeting.ErrNotConfigured):
		writeError(w, r, http.StatusServiceUnavailable, meeting.NotConfiguredMessage, nil)
	default:
		writeError(w, r, http.StatusInternalServerError, failure, err)
	}
}

// pluginContext returns the session details ServeHTTP received, for audit records.
func pluginContext(r *http.Request) *plugin.Context {
	c, _ := r.Context().Value(pluginContextKey{}).(*plugin.Context)
	return c
}

type errorResponse struct {
	Error string `json:"error"`
}

// writeError sends a message that is safe to show users and logs err, which may hold
// internal details such as SQL errors or upstream responses, only on the server.
func writeError(w http.ResponseWriter, r *http.Request, status int, message string, err error) {
	if err != nil {
		requestLogger(r).WithError(err).Errorf("%s", message)
	}
	writeJSON(w, r, status, errorResponse{Error: message})
}

func writeJSON(w http.ResponseWriter, r *http.Request, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(body); err != nil {
		requestLogger(r).WithError(err).Warnf("Failed to write response")
	}
}
