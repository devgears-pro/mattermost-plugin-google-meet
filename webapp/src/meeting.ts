// Copyright (c) 2015-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

import {startMeeting} from 'client';
import {createIntl, createIntlCache} from 'react-intl';

import en from '../i18n/en.json';

export const meetURLPrefix = 'https://meet.google.com/';

type MeetingMessages = Record<string, string>;
const englishMessages: MeetingMessages = en;
const intlCache = createIntlCache();

export type MeetingActionDeps = {
    start: (channelId: string) => Promise<string>;
    open: (url: string) => void;
    notify: (message: string) => void;
};

export function formatFallbackError(): string {
    return createIntl({locale: 'en', messages: englishMessages}, intlCache).formatMessage({
        id: 'google_meet.start_error',
        defaultMessage: 'Couldn’t start the Google Meet call. Please try again.',
    });
}

function showError(message: string): void {
    // Mattermost 11.7 doesn't expose a toast API to plugins, so an alert is the simplest
    // cross-channel way to tell the user a meeting couldn't be started.
    // eslint-disable-next-line no-alert
    window.alert(message);
}

const defaultDeps: MeetingActionDeps = {
    start: startMeeting,
    open: (url) => {
        window.open(url, '_blank', 'noopener,noreferrer');
    },
    notify: showError,
};

function errorMessage(error: unknown): string {
    if (error instanceof Error && error.message && !(error instanceof TypeError)) {
        return error.message;
    }
    return formatFallbackError();
}

export async function startMeetingInChannel(channelId: string, deps: Partial<MeetingActionDeps> = {}): Promise<void> {
    const {start, open, notify} = {...defaultDeps, ...deps};
    if (!channelId) {
        notify(formatFallbackError());
        return;
    }

    try {
        const meetingURL = await start(channelId);
        if (!meetingURL.startsWith(meetURLPrefix)) {
            notify(formatFallbackError());
            return;
        }
        open(meetingURL);
    } catch (error) {
        notify(errorMessage(error));
    }
}
