// Copyright (c) 2015-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

import {startMeeting} from 'client';
import {formatFallbackError, isMeetURL, meetURLPattern, startMeetingInChannel} from 'meeting';

jest.mock('client', () => ({
    startMeeting: jest.fn(),
}));

const mockStartMeeting = jest.mocked(startMeeting);

const meetingURL = 'https://meet.google.com/abc-defg-hij';
const fallbackMessage = 'Couldn’t start the Google Meet call. Please try again.';

beforeEach(() => {
    mockStartMeeting.mockReset();
});

test('starts a meeting and opens the returned URL in a new tab', async () => {
    let resolveStart: (value: string) => void = () => {};
    const start = jest.fn(() => new Promise<string>((resolve) => {
        resolveStart = resolve;
    }));
    const openWindow = jest.fn();
    const notify = jest.fn();

    const result = startMeetingInChannel('channel-id', {start, openWindow, notify});

    expect(start).toHaveBeenCalledWith('channel-id');
    expect(openWindow).not.toHaveBeenCalled();

    resolveStart(meetingURL);
    await result;

    expect(openWindow).toHaveBeenCalledWith(meetingURL);
    expect(notify).not.toHaveBeenCalled();
});

test('shows a fallback error when no channel ID is available', async () => {
    const start = jest.fn();
    const openWindow = jest.fn();
    const notify = jest.fn();

    await startMeetingInChannel('', {start, openWindow, notify});

    expect(notify).toHaveBeenCalledWith(fallbackMessage);
    expect(start).not.toHaveBeenCalled();
    expect(openWindow).not.toHaveBeenCalled();
});

for (const invalidURL of [
    'https://example.com/abc-defg-hij',
    'http://meet.google.com/abc-defg-hij',
    'https://meet.google.com/lookup/abc123',
    'https://meet.google.com/ABC-DEFG-HIJ',
    'https://meet.google.com/abc-defg-hij/extra',
    'https://meet.google.com/abc-defg-hij?authuser=0',
]) {
    test(`does not open a non-canonical or non-Meet URL: ${invalidURL}`, async () => {
        const openWindow = jest.fn();
        const notify = jest.fn();

        await startMeetingInChannel('channel-id', {
            start: jest.fn().mockResolvedValue(invalidURL),
            openWindow,
            notify,
        });

        expect(notify).toHaveBeenCalledWith(fallbackMessage);
        expect(openWindow).not.toHaveBeenCalled();
    });
}

test('shows the server error when starting a meeting fails', async () => {
    const openWindow = jest.fn();
    const notify = jest.fn();

    await startMeetingInChannel('channel-id', {
        start: jest.fn().mockRejectedValue(new Error('Google Meet is not configured. Please contact your system administrator.')),
        openWindow,
        notify,
    });

    expect(notify).toHaveBeenCalledWith('Google Meet is not configured. Please contact your system administrator.');
    expect(openWindow).not.toHaveBeenCalled();
});

test('shows a generic error when the request cannot be sent', async () => {
    const openWindow = jest.fn();
    const notify = jest.fn();

    await startMeetingInChannel('channel-id', {
        start: jest.fn().mockRejectedValue(new TypeError('Failed to fetch')),
        openWindow,
        notify,
    });

    expect(notify).toHaveBeenCalledWith(fallbackMessage);
    expect(openWindow).not.toHaveBeenCalled();
});

test('shows a generic error for non-Error rejections', async () => {
    const openWindow = jest.fn();
    const notify = jest.fn();

    await startMeetingInChannel('channel-id', {
        start: jest.fn().mockRejectedValue('unknown failure'),
        openWindow,
        notify,
    });

    expect(notify).toHaveBeenCalledWith(fallbackMessage);
    expect(openWindow).not.toHaveBeenCalled();
});

test('uses the plugin client, window.open with noopener,noreferrer and window.alert by default', async () => {
    mockStartMeeting.mockResolvedValue(meetingURL);
    const openSpy = jest.spyOn(window, 'open').mockReturnValue(null);
    const alertSpy = jest.spyOn(window, 'alert').mockImplementation(() => {});

    try {
        await startMeetingInChannel('channel-id');

        expect(mockStartMeeting).toHaveBeenCalledWith('channel-id');
        expect(openSpy).toHaveBeenCalledWith(meetingURL, '_blank', 'noopener,noreferrer');
        expect(alertSpy).not.toHaveBeenCalled();
    } finally {
        openSpy.mockRestore();
        alertSpy.mockRestore();
    }
});

test('keeps the canonical Meet URL validation and fallback message', () => {
    expect(meetURLPattern.test(meetingURL)).toBe(true);
    expect(isMeetURL(meetingURL)).toBe(true);
    expect(isMeetURL('https://meet.google.com.evil.example/abc-defg-hij')).toBe(false);
    expect(formatFallbackError()).toBe(fallbackMessage);
});
