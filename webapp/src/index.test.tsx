// Copyright (c) 2015-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

import {render, screen} from '@testing-library/react';
import {setSiteURL, startMeeting} from 'client';
import type {ReactElement} from 'react';
import {IntlProvider} from 'react-intl';
import {legacy_createStore as createStore} from 'redux';
import type {Store} from 'redux';

import type {Channel} from '@mattermost/types/channels';
import type {GlobalState} from '@mattermost/types/store';

import type {PluginRegistry} from 'types/mattermost-webapp';

import Plugin from './index';

jest.mock('@mattermost/compass-ui/styles', () => ({}));

jest.mock('client', () => ({
    setSiteURL: jest.fn(),
    startMeeting: jest.fn(),
}));

const mockSetSiteURL = jest.mocked(setSiteURL);
const mockStartMeeting = jest.mocked(startMeeting);

const meetingURL = 'https://meet.google.com/abc-defg-hij';

type HeaderButtonAction = (channel?: Channel) => Promise<void> | void;

type HeaderButtonRegistration = {
    icon: ReactElement;
    action: HeaderButtonAction;
    dropdownText: ReactElement<{id: string; defaultMessage: string}>;
    tooltipText: ReactElement<{id: string; defaultMessage: string}>;
};

function onlyRegistration(registrations: HeaderButtonRegistration[]): HeaderButtonRegistration {
    expect(registrations).toHaveLength(1);
    const registration = registrations[0];
    if (!registration) {
        throw new Error('Expected one channel header button registration');
    }
    return registration;
}

function newTestContext() {
    const registrations: HeaderButtonRegistration[] = [];
    const registerTranslations = jest.fn<void, [(locale: string) => Record<string, string>]>();
    const registry = {
        registerTranslations,
        registerChannelHeaderButtonAction: jest.fn((
            icon: ReactElement,
            action: HeaderButtonAction,
            dropdownText: HeaderButtonRegistration['dropdownText'],
            tooltipText: HeaderButtonRegistration['tooltipText'],
        ) => {
            registrations.push({icon, action, dropdownText, tooltipText});
            return 'button-id';
        }),
    } as unknown as PluginRegistry;

    // The selectors only read entities.general.config and entities.channels.currentChannelId;
    // cast the minimal fixture to the host's full store types.
    const state = {
        entities: {
            general: {config: {SiteURL: 'http://localhost:8065'}},
            channels: {currentChannelId: 'channel-id'},
        },
    } as unknown as GlobalState;
    const store = createStore(() => state) as unknown as Store<GlobalState>;

    return {registry, store, registrations, registerTranslations};
}

beforeEach(() => {
    mockSetSiteURL.mockReset();
    mockStartMeeting.mockReset();
});

afterEach(() => {
    jest.restoreAllMocks();
});

test('registers the channel header button with the Google Meet icon and tooltip', async () => {
    const {registry, store, registrations, registerTranslations} = newTestContext();

    await new Plugin().initialize(registry, store);

    expect(mockSetSiteURL).toHaveBeenCalledWith('http://localhost:8065');
    const getTranslations = registerTranslations.mock.calls[0]?.[0];
    if (!getTranslations) {
        throw new Error('Expected translations to be registered');
    }
    expect(getTranslations('en')).toMatchObject({
        'google_meet.start_error': 'Couldn’t start the Google Meet call. Please try again.',
        'google_meet.title': 'Google Meet',
    });
    expect(getTranslations('en')).not.toHaveProperty('google_meet.popup_blocked');
    expect(getTranslations('uk')).toEqual({});
    expect(registrations).toHaveLength(1);

    const {icon, dropdownText, tooltipText} = onlyRegistration(registrations);
    expect(dropdownText.props).toMatchObject({id: 'google_meet.title', defaultMessage: 'Google Meet'});
    expect(tooltipText.props).toMatchObject({id: 'google_meet.title', defaultMessage: 'Google Meet'});

    render(<IntlProvider locale='en'>{icon}</IntlProvider>);
    expect(screen.getByRole('img', {name: 'Google Meet'})).toBeVisible();
});

test('calls the server for the channel and opens the returned URL in a new tab', async () => {
    const {registry, store, registrations} = newTestContext();
    await new Plugin().initialize(registry, store);
    mockStartMeeting.mockResolvedValue(meetingURL);
    const openSpy = jest.spyOn(window, 'open').mockReturnValue(null);
    const alertSpy = jest.spyOn(window, 'alert').mockImplementation(() => {});

    await onlyRegistration(registrations).action({id: 'channel-id'} as Channel);

    expect(mockStartMeeting).toHaveBeenCalledWith('channel-id');
    expect(openSpy).toHaveBeenCalledWith(meetingURL, '_blank', 'noopener,noreferrer');
    expect(alertSpy).not.toHaveBeenCalled();
});

test('uses the current channel when no channel is passed', async () => {
    const {registry, store, registrations} = newTestContext();
    await new Plugin().initialize(registry, store);
    mockStartMeeting.mockResolvedValue(meetingURL);
    const openSpy = jest.spyOn(window, 'open').mockReturnValue(null);

    await onlyRegistration(registrations).action();

    expect(mockStartMeeting).toHaveBeenCalledWith('channel-id');
    expect(openSpy).toHaveBeenCalledWith(meetingURL, '_blank', 'noopener,noreferrer');
});

test('shows the server error and does not open a tab when starting a meeting fails', async () => {
    const {registry, store, registrations} = newTestContext();
    await new Plugin().initialize(registry, store);
    mockStartMeeting.mockRejectedValue(new Error('Google Meet is not configured. Please contact your system administrator.'));
    const openSpy = jest.spyOn(window, 'open').mockReturnValue(null);
    const alertSpy = jest.spyOn(window, 'alert').mockImplementation(() => {});

    await onlyRegistration(registrations).action({id: 'channel-id'} as Channel);

    expect(alertSpy).toHaveBeenCalledWith('Google Meet is not configured. Please contact your system administrator.');
    expect(openSpy).not.toHaveBeenCalled();
});

test('shows a generic error when the request cannot be sent', async () => {
    const {registry, store, registrations} = newTestContext();
    await new Plugin().initialize(registry, store);
    mockStartMeeting.mockRejectedValue(new TypeError('Failed to fetch'));
    const openSpy = jest.spyOn(window, 'open').mockReturnValue(null);
    const alertSpy = jest.spyOn(window, 'alert').mockImplementation(() => {});

    await onlyRegistration(registrations).action({id: 'channel-id'} as Channel);

    expect(alertSpy).toHaveBeenCalledWith('Couldn’t start the Google Meet call. Please try again.');
    expect(openSpy).not.toHaveBeenCalled();
});
