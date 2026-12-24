// Copyright (c) 2015-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

import {startMeeting} from 'client';
import {formatFallbackError, formatPopupBlocked, meetURLPrefix, startMeetingInChannel} from 'meeting';

jest.mock('client', () => ({
    startMeeting: jest.fn(),
}));

const mockStartMeeting = jest.mocked(startMeeting);

const meetingURL = 'https://meet.google.com/abc-defg-hij';
const fallbackMessage = 'Couldn’t start the Google Meet call. Please try again.';
const popupBlockedMessage = 'The Google Meet link was posted, but the browser blocked the new tab. Open it from the channel.';

type FakePopup = {
    close: jest.Mock;
    opener: unknown;
    location: {href: string};
};

function newPopup(): FakePopup {
    return {
        close: jest.fn(),
        opener: {},
        location: {href: ''},
    };
}

beforeEach(() => {
    mockStartMeeting.mockReset();
});

test('opens a blank popup synchronously before awaiting the server and navigates it on success', async () => {
    let resolveStart: (value: string) => void = () => {};
    const start = jest.fn(() => new Promise<string>((resolve) => {
        resolveStart = resolve;
    }));
    const popup = newPopup();
    const openWindow = jest.fn(() => popup);
    const notify = jest.fn();

    const result = startMeetingInChannel('channel-id', {start, openWindow, notify});

    expect(openWindow).toHaveBeenCalledTimes(1);
    expect(start).toHaveBeenCalledWith('channel-id');
    expect(popup.location.href).toBe('');

    resolveStart(meetingURL);
    await result;

    expect(popup.location.href).toBe(meetingURL);
    expect(popup.close).not.toHaveBeenCalled();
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

test('closes the popup and rejects URLs that are not Google Meet links', async () => {
    const popup = newPopup();
    const notify = jest.fn();

    await startMeetingInChannel('channel-id', {
        start: jest.fn().mockResolvedValue('https://example.com/abc-defg-hij'),
        openWindow: () => popup,
        notify,
    });

    expect(notify).toHaveBeenCalledWith(fallbackMessage);
    expect(popup.location.href).toBe('');
    expect(popup.close).toHaveBeenCalled();
});

test('closes the popup and shows the server error when starting a meeting fails', async () => {
    const popup = newPopup();
    const notify = jest.fn();

    await startMeetingInChannel('channel-id', {
        start: jest.fn().mockRejectedValue(new Error('No Google Meet room is configured for this channel')),
        openWindow: () => popup,
        notify,
    });

    expect(notify).toHaveBeenCalledWith('No Google Meet room is configured for this channel');
    expect(popup.location.href).toBe('');
    expect(popup.close).toHaveBeenCalled();
});

test('closes the popup and shows a generic error when the request cannot be sent', async () => {
    const popup = newPopup();
    const notify = jest.fn();

    await startMeetingInChannel('channel-id', {
        start: jest.fn().mockRejectedValue(new TypeError('Failed to fetch')),
        openWindow: () => popup,
        notify,
    });

    expect(notify).toHaveBeenCalledWith(fallbackMessage);
    expect(popup.close).toHaveBeenCalled();
});

test('shows a generic error for non-Error rejections', async () => {
    const popup = newPopup();
    const notify = jest.fn();

    await startMeetingInChannel('channel-id', {
        start: jest.fn().mockRejectedValue('unknown failure'),
        openWindow: () => popup,
        notify,
    });

    expect(notify).toHaveBeenCalledWith(fallbackMessage);
    expect(popup.close).toHaveBeenCalled();
});

test('tells the user when the browser blocks the popup', async () => {
    const notify = jest.fn();

    await startMeetingInChannel('channel-id', {
        start: jest.fn().mockResolvedValue(meetingURL),
        openWindow: () => null,
        notify,
    });

    expect(notify).toHaveBeenCalledWith(popupBlockedMessage);
});

test('uses the plugin client, window.open and window.alert by default', async () => {
    mockStartMeeting.mockResolvedValue(meetingURL);
    const popup = newPopup();
    const openSpy = jest.spyOn(window, 'open').mockReturnValue(popup as unknown as Window);
    const alertSpy = jest.spyOn(window, 'alert').mockImplementation(() => {});

    try {
        await startMeetingInChannel('channel-id');

        expect(mockStartMeeting).toHaveBeenCalledWith('channel-id');
        expect(openSpy).toHaveBeenCalledWith('about:blank', '_blank');
        expect(popup.opener).toBeNull();
        expect(popup.location.href).toBe(meetingURL);
        expect(alertSpy).not.toHaveBeenCalled();
    } finally {
        openSpy.mockRestore();
        alertSpy.mockRestore();
    }
});

test('keeps the configured Meet URL prefix and fallback messages', () => {
    expect(meetURLPrefix).toBe('https://meet.google.com/');
    expect(formatFallbackError()).toBe(fallbackMessage);
    expect(formatPopupBlocked()).toBe(popupBlockedMessage);
});
