// Copyright (c) 2015-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

import {setSiteURL, startMeeting} from 'client';
import manifest from 'manifest';

// The client only reads ok, status and json(); fetch is mocked, so the rest of Response isn't needed.
function mockResponse(body: unknown, status = 200): Response {
    return {
        ok: status >= 200 && status < 300,
        status,
        json: async () => body,
    } as unknown as Response;
}

function mockInvalidJSONResponse(status: number): Response {
    return {
        ok: false,
        status,
        json: async () => {
            throw new SyntaxError('Unexpected token');
        },
    } as unknown as Response;
}

const meetingURL = 'https://meet.google.com/abc-defg-hij';
const pluginStartURL = `/plugins/${manifest.id}/api/v1/start`;

const fetchMock = jest.fn<ReturnType<typeof fetch>, Parameters<typeof fetch>>();

beforeAll(() => {
    Object.defineProperty(globalThis, 'fetch', {value: fetchMock, writable: true});
});

beforeEach(() => {
    setSiteURL(undefined);
    fetchMock.mockReset();
});

test('startMeeting posts the channel and trimmed topic to the plugin endpoint', async () => {
    fetchMock.mockResolvedValue(mockResponse({meeting_url: meetingURL}));

    const result = await startMeeting('channel-id', '  Weekly sync  ');

    expect(result).toBe(meetingURL);
    expect(fetchMock).toHaveBeenCalledWith(
        pluginStartURL,
        expect.objectContaining({
            method: 'post',
            body: JSON.stringify({channel_id: 'channel-id', topic: 'Weekly sync'}),
        }),
    );
});

test('startMeeting omits an empty topic and keeps the SiteURL path', async () => {
    setSiteURL('https://chat.example.com/mattermost/');
    fetchMock.mockResolvedValue(mockResponse({meeting_url: meetingURL}));

    await startMeeting('channel-id', '   ');

    expect(fetchMock).toHaveBeenCalledWith(
        `/mattermost${pluginStartURL}`,
        expect.objectContaining({
            body: JSON.stringify({channel_id: 'channel-id'}),
        }),
    );
});

test('startMeeting includes the session CSRF token header for POST requests', async () => {
    const token = 'test-csrf-token';
    document.cookie = `MMCSRF=${token}`;
    try {
        fetchMock.mockResolvedValue(mockResponse({meeting_url: meetingURL}));

        await startMeeting('channel-id');

        expect(fetchMock).toHaveBeenCalledWith(
            pluginStartURL,
            expect.objectContaining({
                method: 'post',
                headers: expect.objectContaining({'X-CSRF-Token': token}),
            }),
        );
    } finally {
        document.cookie = 'MMCSRF=; expires=Thu, 01 Jan 1970 00:00:00 GMT';
    }
});

test('startMeeting uses the server error message from a failed response', async () => {
    fetchMock.mockResolvedValue(mockResponse({error: 'No Google Meet room is configured for this channel'}, 400));

    await expect(startMeeting('channel-id')).rejects.toThrow('No Google Meet room is configured for this channel');
});

test('startMeeting falls back to the HTTP status when the error body is not JSON', async () => {
    fetchMock.mockResolvedValue(mockInvalidJSONResponse(502));

    await expect(startMeeting('channel-id')).rejects.toThrow('Request failed with status 502');
});

test('startMeeting rejects malformed success responses', async () => {
    fetchMock.mockResolvedValue(mockResponse({unexpected: true}));

    await expect(startMeeting('channel-id')).rejects.toThrow('Invalid response from the Google Meet plugin');
});

test('startMeeting propagates network failures', async () => {
    fetchMock.mockRejectedValue(new TypeError('Failed to fetch'));

    await expect(startMeeting('channel-id')).rejects.toThrow('Failed to fetch');
});

test('setSiteURL resets the base path for an empty SiteURL', async () => {
    setSiteURL('https://chat.example.com/mattermost');
    setSiteURL(undefined);
    fetchMock.mockResolvedValue(mockResponse({meeting_url: meetingURL}));

    await startMeeting('channel-id');

    expect(fetchMock).toHaveBeenCalledWith(pluginStartURL, expect.anything());
});
