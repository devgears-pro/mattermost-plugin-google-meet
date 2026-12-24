// Copyright (c) 2015-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

// Compass tokens are declared in cascade layers, so this is safe to load next to the host's
// copy. Never import '@mattermost/compass-ui/styles/standalone' here: it overrides the user's theme.
import '@mattermost/compass-ui/styles';

import {setSiteURL, startMeeting} from 'client';
import manifest from 'manifest';
import {FormattedMessage, createIntl, createIntlCache} from 'react-intl';
import type {Store} from 'redux';

import type {Channel} from '@mattermost/types/channels';
import type {GlobalState} from '@mattermost/types/store';

import {getCurrentChannelId} from 'mattermost-redux/selectors/entities/channels';
import {getConfig} from 'mattermost-redux/selectors/entities/general';

import GoogleMeetIcon from 'components/google_meet_icon';

import type {PluginRegistry} from 'types/mattermost-webapp';

import en from '../i18n/en.json';

const translations: Record<string, Record<string, string>> = {en};
const intlCache = createIntlCache();

function fallbackError(): string {
    return createIntl({locale: 'en', messages: translations.en}, intlCache).formatMessage({
        id: 'google_meet.start_error',
        defaultMessage: 'Couldn’t start the Google Meet call. Please try again.',
    });
}

// Mattermost 11.7 doesn't expose a toast API to plugins, so an alert is the simplest
// cross-channel way to tell the user a meeting couldn't be started.
function showError(message: string) {
    // eslint-disable-next-line no-alert
    window.alert(message);
}

async function startMeetingInChannel(channelId: string) {
    if (!channelId) {
        showError(fallbackError());
        return;
    }

    try {
        const meetingURL = await startMeeting(channelId);
        if (!meetingURL.startsWith('https://meet.google.com/')) {
            showError(fallbackError());
            return;
        }
        window.open(meetingURL, '_blank', 'noopener,noreferrer');
    } catch (error) {
        const message = error instanceof Error && error.message && !(error instanceof TypeError) ? error.message : fallbackError();
        showError(message);
    }
}

export default class Plugin {
    public async initialize(registry: PluginRegistry, store: Store<GlobalState>) {
        // @see https://developers.mattermost.com/extend/plugins/webapp/reference/
        setSiteURL(getConfig(store.getState()).SiteURL);

        // Strings fall back to their defaultMessage for locales without a file.
        registry.registerTranslations((locale) => translations[locale] ?? {});

        const title = (
            <FormattedMessage
                id='google_meet.title'
                defaultMessage='Google Meet'
            />
        );

        registry.registerChannelHeaderButtonAction(
            <GoogleMeetIcon/>,
            async (channel?: Channel) => {
                const channelId = channel?.id ?? getCurrentChannelId(store.getState());
                await startMeetingInChannel(channelId);
            },
            title,
            title,
        );
    }
}

declare global {
    interface Window {
        registerPlugin(pluginId: string, plugin: Plugin): void;
    }
}

window.registerPlugin(manifest.id, new Plugin());
