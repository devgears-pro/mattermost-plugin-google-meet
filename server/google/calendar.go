package google

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	calendarName           = "Mattermost Meet"
	eventSummary           = "Mattermost Meet"
	eventDuration          = 30 * time.Minute
	maxCalendarResponseLen = 1 << 20
)

// defaultRetryDelays is the bounded exponential backoff for pending conference data:
// 400ms, 800ms, 1600ms and 3200ms (about 6s total waiting).
var defaultRetryDelays = []time.Duration{
	400 * time.Millisecond,
	800 * time.Millisecond,
	1600 * time.Millisecond,
	3200 * time.Millisecond,
}

// CalendarClient calls the Google Calendar API with a shared access token.
type CalendarClient struct {
	BaseURL     string
	HTTPClient  *http.Client
	RetryDelays []time.Duration
	Sleep       func(context.Context, time.Duration) error
}

func (c *CalendarClient) baseURL() string {
	if c.BaseURL != "" {
		return strings.TrimRight(c.BaseURL, "/")
	}
	return CalendarAPIBaseURL
}

func (c *CalendarClient) httpClient() *http.Client {
	if c.HTTPClient != nil {
		return c.HTTPClient
	}
	return &http.Client{Timeout: defaultHTTPTimeout}
}

func (c *CalendarClient) retryDelays() []time.Duration {
	if c.RetryDelays != nil {
		return c.RetryDelays
	}
	return defaultRetryDelays
}

type httpStatusError struct {
	status int
}

func (e *httpStatusError) Error() string {
	return fmt.Sprintf("google calendar API returned HTTP %d", e.status)
}

// CreateCalendar creates the shared account's secondary calendar and returns its ID.
func (c *CalendarClient) CreateCalendar(ctx context.Context, accessToken string) (string, error) {
	requestBody := struct {
		Summary string `json:"summary"`
	}{Summary: calendarName}

	var response struct {
		ID string `json:"id"`
	}
	if err := c.doJSON(ctx, http.MethodPost, c.baseURL()+"/calendars", accessToken, requestBody, &response); err != nil {
		if statusErr, ok := errors.AsType[*httpStatusError](err); ok {
			if statusErr.status == http.StatusUnauthorized {
				return "", fmt.Errorf("%w: HTTP %d", ErrUnauthorized, statusErr.status)
			}
			return "", statusErr
		}
		return "", err
	}
	if strings.TrimSpace(response.ID) == "" {
		return "", errors.New("google calendar API returned an empty calendar ID")
	}
	return response.ID, nil
}

type eventDateTime struct {
	DateTime string `json:"dateTime"`
}

type attendee struct {
	Email string `json:"email"`
}

type conferenceSolutionKey struct {
	Type string `json:"type"`
}

type conferenceStatus struct {
	StatusCode string `json:"statusCode"`
}

type conferenceCreateRequest struct {
	RequestID             string                 `json:"requestId,omitempty"`
	ConferenceSolutionKey *conferenceSolutionKey `json:"conferenceSolutionKey,omitempty"`
	Status                *conferenceStatus      `json:"status,omitempty"`
}

type conferenceEntryPoint struct {
	EntryPointType string `json:"entryPointType"`
	URI            string `json:"uri"`
}

type conferenceData struct {
	CreateRequest *conferenceCreateRequest `json:"createRequest,omitempty"`
	EntryPoints   []conferenceEntryPoint   `json:"entryPoints,omitempty"`
}

type calendarEvent struct {
	ID             string          `json:"id"`
	HangoutLink    string          `json:"hangoutLink"`
	ConferenceData *conferenceData `json:"conferenceData,omitempty"`
}

func (e *calendarEvent) meetingURL() string {
	if e == nil {
		return ""
	}
	if e.HangoutLink != "" {
		return e.HangoutLink
	}
	if e.ConferenceData == nil {
		return ""
	}
	for _, entryPoint := range e.ConferenceData.EntryPoints {
		if entryPoint.EntryPointType == "video" && entryPoint.URI != "" {
			return entryPoint.URI
		}
	}
	return ""
}

func (e *calendarEvent) conferencePending() bool {
	return e != nil && e.ConferenceData != nil && e.ConferenceData.CreateRequest != nil &&
		e.ConferenceData.CreateRequest.Status != nil && e.ConferenceData.CreateRequest.Status.StatusCode == "pending"
}

func (e *calendarEvent) conferenceFailed() bool {
	return e != nil && e.ConferenceData != nil && e.ConferenceData.CreateRequest != nil &&
		e.ConferenceData.CreateRequest.Status != nil && e.ConferenceData.CreateRequest.Status.StatusCode == "failure"
}

type insertEventRequest struct {
	Summary                 string          `json:"summary"`
	Start                   eventDateTime   `json:"start"`
	End                     eventDateTime   `json:"end"`
	Attendees               []attendee      `json:"attendees,omitempty"`
	ConferenceData          *conferenceData `json:"conferenceData"`
	GuestsCanSeeOtherGuests bool            `json:"guestsCanSeeOtherGuests"`
	GuestsCanInviteOthers   bool            `json:"guestsCanInviteOthers"`
	GuestsCanModify         bool            `json:"guestsCanModify"`
}

// InsertMeeting creates a 30-minute calendar event with a new Google Meet conference on the
// shared account's secondary calendar. The event is intentionally never deleted: invitees can
// join without the host only while the event exists. If Google returns conference data as
// pending (or without a link yet), it polls events.get with a bounded exponential backoff.
// Guest visibility, invitation and modification are disabled so attendees cannot see each
// other's emails or invite additional guests through Calendar.
func (c *CalendarClient) InsertMeeting(ctx context.Context, accessToken, calendarID string, attendeeEmails []string, start time.Time) (string, error) {
	requestID, err := NewUUID()
	if err != nil {
		return "", err
	}

	attendees := make([]attendee, 0, len(attendeeEmails))
	for _, email := range attendeeEmails {
		attendees = append(attendees, attendee{Email: email})
	}

	startTime := start.UTC()
	requestBody := insertEventRequest{
		Summary:                 eventSummary,
		Start:                   eventDateTime{DateTime: startTime.Format(time.RFC3339)},
		End:                     eventDateTime{DateTime: startTime.Add(eventDuration).Format(time.RFC3339)},
		Attendees:               attendees,
		GuestsCanSeeOtherGuests: false,
		GuestsCanInviteOthers:   false,
		GuestsCanModify:         false,
		ConferenceData: &conferenceData{
			CreateRequest: &conferenceCreateRequest{
				RequestID:             requestID,
				ConferenceSolutionKey: &conferenceSolutionKey{Type: "hangoutsMeet"},
			},
		},
	}

	query := url.Values{}
	query.Set("conferenceDataVersion", "1")
	query.Set("sendUpdates", "none")
	insertURL := fmt.Sprintf("%s/calendars/%s/events?%s", c.baseURL(), url.PathEscape(calendarID), query.Encode())

	var created calendarEvent
	if err := c.doJSON(ctx, http.MethodPost, insertURL, accessToken, requestBody, &created); err != nil {
		if statusErr, ok := errors.AsType[*httpStatusError](err); ok {
			if statusErr.status == http.StatusUnauthorized {
				return "", fmt.Errorf("%w: HTTP %d", ErrUnauthorized, statusErr.status)
			}
			return "", statusErr
		}
		return "", err
	}

	current := &created
	delays := c.retryDelays()
	for attempt := 0; ; attempt++ {
		if link := current.meetingURL(); link != "" && !current.conferencePending() {
			return link, nil
		}
		if current.conferenceFailed() {
			return "", ErrNoMeetingLink
		}
		if attempt >= len(delays) || current.ID == "" {
			if link := current.meetingURL(); link != "" {
				return link, nil
			}
			return "", ErrNoMeetingLink
		}
		if err := c.wait(ctx, delays[attempt]); err != nil {
			return "", fmt.Errorf("waiting for Google Meet conference data: %w", err)
		}
		next, err := c.getEvent(ctx, accessToken, calendarID, current.ID)
		if err != nil {
			return "", err
		}
		current = next
	}
}

func (c *CalendarClient) getEvent(ctx context.Context, accessToken, calendarID, eventID string) (*calendarEvent, error) {
	eventURL := fmt.Sprintf("%s/calendars/%s/events/%s", c.baseURL(), url.PathEscape(calendarID), url.PathEscape(eventID))
	var event calendarEvent
	if err := c.doJSON(ctx, http.MethodGet, eventURL, accessToken, nil, &event); err != nil {
		if statusErr, ok := errors.AsType[*httpStatusError](err); ok {
			return nil, statusErr
		}
		return nil, err
	}
	return &event, nil
}

func (c *CalendarClient) wait(ctx context.Context, delay time.Duration) error {
	if delay <= 0 {
		return nil
	}
	if c.Sleep != nil {
		return c.Sleep(ctx, delay)
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func (c *CalendarClient) doJSON(ctx context.Context, method, requestURL, accessToken string, requestBody, responseBody any) error {
	var bodyReader io.Reader
	if requestBody != nil {
		encoded, err := json.Marshal(requestBody)
		if err != nil {
			return fmt.Errorf("encode google calendar request: %w", err)
		}
		bodyReader = bytes.NewReader(encoded)
	}

	req, err := http.NewRequestWithContext(ctx, method, requestURL, bodyReader)
	if err != nil {
		return fmt.Errorf("build google calendar request: %w", err)
	}
	if accessToken == "" {
		return errors.New("missing google access token")
	}
	req.Header.Set("Authorization", "Bearer "+accessToken)
	req.Header.Set("Accept", "application/json")
	if requestBody != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := c.httpClient().Do(req)
	if err != nil {
		return fmt.Errorf("google calendar request failed: %w", err)
	}
	defer func() {
		_ = resp.Body.Close()
	}()

	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxCalendarResponseLen))
		return &httpStatusError{status: resp.StatusCode}
	}
	if responseBody == nil {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxCalendarResponseLen))
		return nil
	}

	limited := io.LimitReader(resp.Body, maxCalendarResponseLen)
	if err := json.NewDecoder(limited).Decode(responseBody); err != nil {
		return errors.New("invalid google calendar response")
	}
	return nil
}
