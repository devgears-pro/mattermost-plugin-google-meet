// Copyright (c) 2015-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

export type StartMeetingRequest = {
    channel_id: string;
    topic?: string;
};

export type StartMeetingResponse = {
    meeting_url: string;
};

export type ErrorResponse = {
    error: string;
};
