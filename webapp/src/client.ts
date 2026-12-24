// Copyright (c) 2015-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

import manifest from 'manifest';

import type {Options} from '@mattermost/types/client4';

import {Client4} from 'mattermost-redux/client';

import type {ErrorResponse, StartMeetingRequest, StartMeetingResponse} from 'types/api';

let basePath = '';

// Keep only the path of the SiteURL so requests stay same-origin even when the
// browser reached the server through a different hostname.
export function setSiteURL(siteURL: string | undefined): void {
    basePath = siteURL ? new URL(siteURL).pathname.replace(/\/$/, '') : '';
}

function isRecord(value: unknown): value is Record<string, unknown> {
    return typeof value === 'object' && value !== null;
}

function isErrorResponse(value: unknown): value is ErrorResponse {
    return isRecord(value) && typeof value.error === 'string' && value.error.length > 0;
}

function isStartMeetingResponse(value: unknown): value is StartMeetingResponse {
    return isRecord(value) && typeof value.meeting_url === 'string' && value.meeting_url.length > 0;
}

async function readJSON(response: Response): Promise<unknown> {
    try {
        return await response.json();
    } catch {
        return null;
    }
}

async function doFetch(path: string, options: Options = {}): Promise<unknown> {
    // getOptions adds X-Requested-With and, for non-GET requests, the session's CSRF
    // token. Without the token the server forwards the request as unauthenticated.
    const response = await fetch(
        `${basePath}/plugins/${manifest.id}/api/v1${path}`,
        Client4.getOptions(options),
    );

    const body = await readJSON(response);
    if (!response.ok) {
        const message = isErrorResponse(body) ? body.error : `Request failed with status ${response.status}`;
        throw new Error(message);
    }
    return body;
}

export async function startMeeting(channelId: string, topic?: string): Promise<string> {
    const request: StartMeetingRequest = {channel_id: channelId};
    const trimmedTopic = topic?.trim();
    if (trimmedTopic) {
        request.topic = trimmedTopic;
    }

    const body = await doFetch('/start', {
        method: 'post',
        body: JSON.stringify(request),
    });
    if (!isStartMeetingResponse(body)) {
        throw new Error('Invalid response from the Google Meet plugin');
    }
    return body.meeting_url;
}
