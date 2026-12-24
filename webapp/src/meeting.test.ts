// Copyright (c) 2015-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

import {startMeeting} from 'client';
import {formatFallbackError, meetURLPrefix, startMeetingInChannel} from 'meeting';

jest.mock('client', () => ({
    startMeeting: jest.fn(),
}));

const mockStartMeeting = jest.mocked(startMeeting);

const meetingURL = 'https://meet.google.com/abc-defg-hij';
const fallbackMessage = 'Couldn’t start the Google Meet call. Please try again.';

beforeEach(() => {
    mockStartMeeting.mockReset();
});

test('starts a meeting for the channel and opens the returned URL', async () => {
    const start = jest.fn().mockResolvedValue(meetingURL);
    const open = jest.fn();
    const notify = jest.fn();

    await startMeetingInChannel('channel-id', {start, open, notify});

    expect(start).toHaveBeenCalledWith('channel-id');
    expect(open).toHaveBeenCalledWith(meetingURL);
    expect(notify).not.toHaveBeenCalled();
});

test('shows a fallback error when no channel ID is available', async () => {
    const start = jest.fn();
    const open = jest.fn();
    const notify = jest.fn();

    await startMeetingInChannel('', {start, open, notify});

    expect(notify).toHaveBeenCalledWith(fallbackMessage);
    expect(start).not.toHaveBeenCalled();
    expect(open).not.toHaveBeenCalled();
});

test('rejects URLs that are not Google Meet links', async () => {
    const open = jest.fn();
    const notify = jest.fn();

    await startMeetingInChannel('channel-id', {
        start: jest.fn().mockResolvedValue('https://example.com/abc-defg-hij'),
        open,
        notify,
    });

    expect(notify).toHaveBeenCalledWith(fallbackMessage);
    expect(open).not.toHaveBeenCalled();
});

test('shows the server error when starting a meeting fails', async () => {
    const notify = jest.fn();

    await startMeetingInChannel('channel-id', {
        start: jest.fn().mockRejectedValue(new Error('No Google Meet room is configured for this channel')),
        open: jest.fn(),
        notify,
    });

    expect(notify).toHaveBeenCalledWith('No Google Meet room is configured for this channel');
});

test('shows a generic error when the request cannot be sent', async () => {
    const notify = jest.fn();

    await startMeetingInChannel('channel-id', {
        start: jest.fn().mockRejectedValue(new TypeError('Failed to fetch')),
        open: jest.fn(),
        notify,
    });

    expect(notify).toHaveBeenCalledWith(fallbackMessage);
});

test('shows a generic error for non-Error rejections', async () => {
    const notify = jest.fn();

    await startMeetingInChannel('channel-id', {
        start: jest.fn().mockRejectedValue('unknown failure'),
        open: jest.fn(),
        notify,
    });

    expect(notify).toHaveBeenCalledWith(fallbackMessage);
});

test('uses the plugin client, window.open and window.alert by default', async () => {
    mockStartMeeting.mockResolvedValue(meetingURL);
    const openSpy = jest.spyOn(window, 'open').mockImplementation(() => null);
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

test('keeps the configured Meet URL prefix and fallback message', () => {
    expect(meetURLPrefix).toBe('https://meet.google.com/');
    expect(formatFallbackError()).toBe(fallbackMessage);
});
