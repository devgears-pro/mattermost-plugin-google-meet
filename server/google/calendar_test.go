package google

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type recordedRequest struct {
	Method        string
	Path          string
	RawQuery      string
	Authorization string
	Body          []byte
}

type calendarTestServer struct {
	server   *httptest.Server
	mu       sync.Mutex
	requests []recordedRequest
}

func newCalendarTestServer(t *testing.T, handler func(w http.ResponseWriter, r *http.Request, body []byte)) *calendarTestServer {
	t.Helper()
	ts := &calendarTestServer{}
	ts.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read request body: %v", err)
		}
		ts.mu.Lock()
		ts.requests = append(ts.requests, recordedRequest{
			Method:        r.Method,
			Path:          r.URL.Path,
			RawQuery:      r.URL.RawQuery,
			Authorization: r.Header.Get("Authorization"),
			Body:          body,
		})
		ts.mu.Unlock()
		handler(w, r, body)
	}))
	t.Cleanup(ts.server.Close)
	return ts
}

func (ts *calendarTestServer) recorded() []recordedRequest {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	return append([]recordedRequest(nil), ts.requests...)
}

func (ts *calendarTestServer) client() *CalendarClient {
	return &CalendarClient{
		BaseURL:    ts.server.URL + "/calendar/v3",
		HTTPClient: ts.server.Client(),
	}
}

func writeJSONResponse(w http.ResponseWriter, status int, body string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, body)
}

func TestCreateCalendar(t *testing.T) {
	ts := newCalendarTestServer(t, func(w http.ResponseWriter, _ *http.Request, _ []byte) {
		writeJSONResponse(w, http.StatusOK, `{"id":"calendar-id@group.calendar.google.com","summary":"Mattermost Meet"}`)
	})

	id, err := ts.client().CreateCalendar(context.Background(), testAccessValue)

	require.NoError(t, err)
	assert.Equal(t, "calendar-id@group.calendar.google.com", id)
	requests := ts.recorded()
	require.Len(t, requests, 1)
	assert.Equal(t, http.MethodPost, requests[0].Method)
	assert.Equal(t, "/calendar/v3/calendars", requests[0].Path)
	assert.Equal(t, "Bearer "+testAccessValue, requests[0].Authorization)
	assert.JSONEq(t, `{"summary":"Mattermost Meet"}`, string(requests[0].Body))
}

func TestCreateCalendarErrors(t *testing.T) {
	t.Run("empty calendar ID", func(t *testing.T) {
		ts := newCalendarTestServer(t, func(w http.ResponseWriter, _ *http.Request, _ []byte) {
			writeJSONResponse(w, http.StatusOK, `{"summary":"Mattermost Meet"}`)
		})

		_, err := ts.client().CreateCalendar(context.Background(), testAccessValue)

		require.Error(t, err)
		assert.Contains(t, err.Error(), "empty calendar ID")
	})

	t.Run("unauthorized response is sentinel and hides body", func(t *testing.T) {
		ts := newCalendarTestServer(t, func(w http.ResponseWriter, _ *http.Request, _ []byte) {
			writeJSONResponse(w, http.StatusUnauthorized, `{"error":{"message":"secret upstream detail"}}`)
		})

		_, err := ts.client().CreateCalendar(context.Background(), testAccessValue)

		assert.ErrorIs(t, err, ErrUnauthorized)
		assert.NotContains(t, err.Error(), "secret upstream detail")
		assert.NotContains(t, err.Error(), testAccessValue)
	})

	t.Run("invalid JSON response", func(t *testing.T) {
		ts := newCalendarTestServer(t, func(w http.ResponseWriter, _ *http.Request, _ []byte) {
			writeJSONResponse(w, http.StatusOK, `{`)
		})

		_, err := ts.client().CreateCalendar(context.Background(), testAccessValue)

		require.EqualError(t, err, "invalid google calendar response")
	})
}

func TestInsertMeetingPayloadAndLink(t *testing.T) {
	start := time.Date(2026, 12, 24, 12, 34, 56, 789, time.UTC)
	ts := newCalendarTestServer(t, func(w http.ResponseWriter, r *http.Request, _ []byte) {
		assert.Equal(t, http.MethodPost, r.Method)
		assert.NotEmpty(t, r.URL.Query().Get("sendUpdates"))
		assert.Equal(t, "1", r.URL.Query().Get("conferenceDataVersion"))
		assert.Equal(t, "none", r.URL.Query().Get("sendUpdates"))
		writeJSONResponse(w, http.StatusOK, `{"id":"event-1","hangoutLink":"https://meet.google.com/abc-defg-hij","conferenceData":{"createRequest":{"status":{"statusCode":"success"}}}}`)
	})

	link, err := ts.client().InsertMeeting(
		context.Background(),
		testAccessValue,
		"calendar-id@group.calendar.google.com",
		[]string{"alice@example.com", "bob@example.com"},
		start,
	)

	require.NoError(t, err)
	assert.Equal(t, "https://meet.google.com/abc-defg-hij", link)

	requests := ts.recorded()
	require.Len(t, requests, 1)
	req := requests[0]
	assert.Equal(t, http.MethodPost, req.Method)
	assert.Equal(t, "/calendar/v3/calendars/calendar-id@group.calendar.google.com/events", req.Path)
	assert.Equal(t, "Bearer "+testAccessValue, req.Authorization)

	var payload struct {
		Summary                 string                    `json:"summary"`
		Start                   struct{ DateTime string } `json:"start"`
		End                     struct{ DateTime string } `json:"end"`
		Attendees               []struct{ Email string }  `json:"attendees"`
		GuestsCanSeeOtherGuests bool                      `json:"guestsCanSeeOtherGuests"`
		GuestsCanInviteOthers   bool                      `json:"guestsCanInviteOthers"`
		GuestsCanModify         bool                      `json:"guestsCanModify"`
		ConferenceData          struct {
			CreateRequest struct {
				RequestID             string                `json:"requestId"`
				ConferenceSolutionKey struct{ Type string } `json:"conferenceSolutionKey"`
			} `json:"createRequest"`
		} `json:"conferenceData"`
	}
	require.NoError(t, json.Unmarshal(req.Body, &payload))
	assert.Equal(t, "Mattermost Meet", payload.Summary)
	assert.Equal(t, "2026-12-24T12:34:56Z", payload.Start.DateTime)
	assert.Equal(t, "2026-12-24T13:04:56Z", payload.End.DateTime)
	require.Len(t, payload.Attendees, 2)
	assert.Equal(t, "alice@example.com", payload.Attendees[0].Email)
	assert.Equal(t, "bob@example.com", payload.Attendees[1].Email)
	assert.Regexp(t, regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`), payload.ConferenceData.CreateRequest.RequestID)
	assert.Equal(t, "hangoutsMeet", payload.ConferenceData.CreateRequest.ConferenceSolutionKey.Type)
	assert.False(t, payload.GuestsCanSeeOtherGuests)
	assert.False(t, payload.GuestsCanInviteOthers)
	assert.False(t, payload.GuestsCanModify)
	assert.Contains(t, string(req.Body), `"guestsCanSeeOtherGuests":false`)
	assert.Contains(t, string(req.Body), `"guestsCanInviteOthers":false`)
	assert.Contains(t, string(req.Body), `"guestsCanModify":false`)

	for _, recorded := range requests {
		assert.NotEqual(t, http.MethodDelete, recorded.Method, "calendar events must never be deleted")
	}
}

func TestInsertMeetingUsesVideoEntryPointFallback(t *testing.T) {
	ts := newCalendarTestServer(t, func(w http.ResponseWriter, _ *http.Request, _ []byte) {
		writeJSONResponse(w, http.StatusOK, `{"id":"event-1","conferenceData":{"createRequest":{"status":{"statusCode":"success"}},"entryPoints":[{"entryPointType":"phone","uri":"tel:+123"},{"entryPointType":"video","uri":"https://meet.google.com/xyz-1234-abc"}]}}`)
	})

	link, err := ts.client().InsertMeeting(context.Background(), testAccessValue, "cal-1", []string{"alice@example.com"}, time.Now())

	require.NoError(t, err)
	assert.Equal(t, "https://meet.google.com/xyz-1234-abc", link)
}

func TestInsertMeetingRetriesPendingConference(t *testing.T) {
	var eventGets int
	ts := newCalendarTestServer(t, func(w http.ResponseWriter, r *http.Request, _ []byte) {
		switch r.Method {
		case http.MethodPost:
			writeJSONResponse(w, http.StatusOK, `{"id":"event-1","conferenceData":{"createRequest":{"status":{"statusCode":"pending"}}}}`)
		case http.MethodGet:
			eventGets++
			if eventGets == 1 {
				writeJSONResponse(w, http.StatusOK, `{"id":"event-1","conferenceData":{"createRequest":{"status":{"statusCode":"pending"}}}}`)
				return
			}
			writeJSONResponse(w, http.StatusOK, `{"id":"event-1","hangoutLink":"https://meet.google.com/abc-defg-hij","conferenceData":{"createRequest":{"status":{"statusCode":"success"}}}}`)
		default:
			t.Fatalf("unexpected method %s", r.Method)
		}
	})

	var delays []time.Duration
	client := ts.client()
	client.Sleep = func(_ context.Context, delay time.Duration) error {
		delays = append(delays, delay)
		return nil
	}

	link, err := client.InsertMeeting(context.Background(), testAccessValue, "cal-1", []string{"alice@example.com"}, time.Now())

	require.NoError(t, err)
	assert.Equal(t, "https://meet.google.com/abc-defg-hij", link)
	assert.Equal(t, 2, eventGets)
	assert.Equal(t, []time.Duration{400 * time.Millisecond, 800 * time.Millisecond}, delays)

	requests := ts.recorded()
	require.Len(t, requests, 3)
	assert.Equal(t, http.MethodPost, requests[0].Method)
	assert.Equal(t, http.MethodGet, requests[1].Method)
	assert.Equal(t, "/calendar/v3/calendars/cal-1/events/event-1", requests[1].Path)
	assert.Equal(t, http.MethodGet, requests[2].Method)
	for _, recorded := range requests {
		assert.NotEqual(t, http.MethodDelete, recorded.Method)
	}
}

func TestInsertMeetingPendingRetriesExhausted(t *testing.T) {
	ts := newCalendarTestServer(t, func(w http.ResponseWriter, _ *http.Request, _ []byte) {
		writeJSONResponse(w, http.StatusOK, `{"id":"event-1","conferenceData":{"createRequest":{"status":{"statusCode":"pending"}}}}`)
	})

	var delays []time.Duration
	client := ts.client()
	client.Sleep = func(_ context.Context, delay time.Duration) error {
		delays = append(delays, delay)
		return nil
	}

	link, err := client.InsertMeeting(context.Background(), testAccessValue, "cal-1", []string{"alice@example.com"}, time.Now())

	assert.ErrorIs(t, err, ErrNoMeetingLink)
	assert.Empty(t, link)
	assert.Equal(t, []time.Duration{
		400 * time.Millisecond,
		800 * time.Millisecond,
		1600 * time.Millisecond,
		3200 * time.Millisecond,
	}, delays)
	require.Len(t, ts.recorded(), 5) // insert + four GET retries, about 6s total backoff
}

func TestInsertMeetingReturnsLinkAfterRetriesEvenIfPending(t *testing.T) {
	var eventGets int
	ts := newCalendarTestServer(t, func(w http.ResponseWriter, r *http.Request, _ []byte) {
		if r.Method == http.MethodPost {
			writeJSONResponse(w, http.StatusOK, `{"id":"event-1","conferenceData":{"createRequest":{"status":{"statusCode":"pending"}}}}`)
			return
		}
		eventGets++
		writeJSONResponse(w, http.StatusOK, `{"id":"event-1","hangoutLink":"https://meet.google.com/abc-defg-hij","conferenceData":{"createRequest":{"status":{"statusCode":"pending"}}}}`)
	})

	client := ts.client()
	client.RetryDelays = []time.Duration{0}

	link, err := client.InsertMeeting(context.Background(), testAccessValue, "cal-1", nil, time.Now())

	require.NoError(t, err)
	assert.Equal(t, "https://meet.google.com/abc-defg-hij", link)
	assert.Equal(t, 1, eventGets)
}

func TestInsertMeetingFailureStatusDoesNotRetry(t *testing.T) {
	ts := newCalendarTestServer(t, func(w http.ResponseWriter, _ *http.Request, _ []byte) {
		writeJSONResponse(w, http.StatusOK, `{"id":"event-1","conferenceData":{"createRequest":{"status":{"statusCode":"failure"}}}}`)
	})

	link, err := ts.client().InsertMeeting(context.Background(), testAccessValue, "cal-1", nil, time.Now())

	assert.ErrorIs(t, err, ErrNoMeetingLink)
	assert.Empty(t, link)
	assert.Len(t, ts.recorded(), 1)
}

func TestInsertMeetingMissingEventIDAndLink(t *testing.T) {
	ts := newCalendarTestServer(t, func(w http.ResponseWriter, _ *http.Request, _ []byte) {
		writeJSONResponse(w, http.StatusOK, `{"conferenceData":{"createRequest":{"status":{"statusCode":"success"}}}}`)
	})

	link, err := ts.client().InsertMeeting(context.Background(), testAccessValue, "cal-1", nil, time.Now())

	assert.ErrorIs(t, err, ErrNoMeetingLink)
	assert.Empty(t, link)
}

func TestInsertMeetingHTTPErrors(t *testing.T) {
	t.Run("unauthorized during insert is sentinel", func(t *testing.T) {
		ts := newCalendarTestServer(t, func(w http.ResponseWriter, _ *http.Request, _ []byte) {
			writeJSONResponse(w, http.StatusUnauthorized, `{"error":{"message":"secret detail"}}`)
		})

		_, err := ts.client().InsertMeeting(context.Background(), testAccessValue, "cal-1", nil, time.Now())

		assert.ErrorIs(t, err, ErrUnauthorized)
		assert.NotContains(t, err.Error(), "secret detail")
	})

	t.Run("server error is generic", func(t *testing.T) {
		ts := newCalendarTestServer(t, func(w http.ResponseWriter, _ *http.Request, _ []byte) {
			writeJSONResponse(w, http.StatusInternalServerError, `{"error":{"message":"secret detail"}}`)
		})

		_, err := ts.client().InsertMeeting(context.Background(), testAccessValue, "cal-1", nil, time.Now())

		require.Error(t, err)
		assert.NotErrorIs(t, err, ErrUnauthorized)
		assert.Contains(t, err.Error(), "HTTP 500")
		assert.NotContains(t, err.Error(), "secret detail")
		assert.NotContains(t, err.Error(), testAccessValue)
	})

	t.Run("unauthorized during pending GET is not treated as insert unauthorized", func(t *testing.T) {
		ts := newCalendarTestServer(t, func(w http.ResponseWriter, r *http.Request, _ []byte) {
			if r.Method == http.MethodPost {
				writeJSONResponse(w, http.StatusOK, `{"id":"event-1","conferenceData":{"createRequest":{"status":{"statusCode":"pending"}}}}`)
				return
			}
			writeJSONResponse(w, http.StatusUnauthorized, `{}`)
		})
		client := ts.client()
		client.RetryDelays = []time.Duration{0}

		_, err := client.InsertMeeting(context.Background(), testAccessValue, "cal-1", nil, time.Now())

		require.Error(t, err)
		assert.False(t, errors.Is(err, ErrUnauthorized), "a GET failure after insert must not trigger a second insert")
	})
}

func TestInsertMeetingWaitContextCanceled(t *testing.T) {
	ts := newCalendarTestServer(t, func(w http.ResponseWriter, _ *http.Request, _ []byte) {
		writeJSONResponse(w, http.StatusOK, `{"id":"event-1","conferenceData":{"createRequest":{"status":{"statusCode":"pending"}}}}`)
	})
	ctx, cancel := context.WithCancel(context.Background())
	client := ts.client()
	client.RetryDelays = []time.Duration{time.Millisecond}
	client.Sleep = func(ctx context.Context, _ time.Duration) error {
		cancel()
		return ctx.Err()
	}

	_, err := client.InsertMeeting(ctx, testAccessValue, "cal-1", nil, time.Now())

	require.Error(t, err)
	assert.ErrorIs(t, err, context.Canceled)
	assert.Len(t, ts.recorded(), 1)
}

func TestInsertMeetingRejectsEmptyAccessToken(t *testing.T) {
	ts := newCalendarTestServer(t, func(http.ResponseWriter, *http.Request, []byte) {
		t.Fatal("server must not be called without an access token")
	})

	_, err := ts.client().InsertMeeting(context.Background(), "", "cal-1", nil, time.Now())

	require.Error(t, err)
	assert.True(t, strings.Contains(err.Error(), "missing google access token"))
}
