// Copyright (c) 2015-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

import manifest from 'manifest';

test('Plugin manifest has the Google Meet identity and server requirements', () => {
    expect(manifest).toBeDefined();
    expect(manifest.id).toBe('pro.devgears.google-meet');
    expect(manifest.name).toBe('Google Meet');
    expect(manifest.min_server_version).toBe('11.7.0');
    expect(manifest.icon_path).toBe('assets/icon.svg');
    expect(manifest.version).toBe('0.1.2');
    expect(manifest.release_notes_url).toBe('https://github.com/devgears-pro/mattermost-plugin-google-meet/releases/tag/v0.1.2');
});
