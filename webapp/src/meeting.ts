// Copyright (c) 2015-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

import {startMeeting} from 'client';
import {createIntl, createIntlCache} from 'react-intl';

import en from '../i18n/en.json';

export const meetURLPattern = /^https:\/\/meet\.google\.com\/[a-z0-9]{3}-[a-z0-9]{4}-[a-z0-9]{3}$/;

type MeetingMessages = Record<string, string>;
const englishMessages: MeetingMessages = en;
const intlCache = createIntlCache();

export type MeetingActionDeps = {
    start: (channelId: string) => Promise<string>;
    openWindow: (url: string) => void;
    notify: (message: string) => void;
};

function formatMessage(id: string, defaultMessage: string): string {
    return createIntl({locale: 'en', messages: englishMessages}, intlCache).formatMessage({id, defaultMessage});
}

export function formatFallbackError(): string {
    return formatMessage('google_meet.start_error', 'Couldn’t start the Google Meet call. Please try again.');
}

export function isMeetURL(value: string): boolean {
    return meetURLPattern.test(value);
}

function showError(message: string): void {
    // Mattermost 11.7 doesn't expose a toast API to plugins, so an alert is the simplest
    // cross-channel way to tell the user a meeting couldn't be started.
    // eslint-disable-next-line no-alert
    window.alert(message);
}

function openInNewTab(url: string): void {
    window.open(url, '_blank', 'noopener,noreferrer');
}

const defaultDeps: MeetingActionDeps = {
    start: startMeeting,
    openWindow: openInNewTab,
    notify: showError,
};

function errorMessage(error: unknown): string {
    if (error instanceof Error && error.message && !(error instanceof TypeError)) {
        return error.message;
    }
    return formatFallbackError();
}

export async function startMeetingInChannel(channelId: string, deps: Partial<MeetingActionDeps> = {}): Promise<void> {
    const {start, openWindow, notify} = {...defaultDeps, ...deps};
    if (!channelId) {
        notify(formatFallbackError());
        return;
    }

    try {
        const meetingURL = await start(channelId);
        if (!isMeetURL(meetingURL)) {
            notify(formatFallbackError());
            return;
        }
        openWindow(meetingURL);
    } catch (error) {
        notify(errorMessage(error));
    }
}
