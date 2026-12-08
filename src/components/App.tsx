import React, { useEffect, useState } from 'react';

import { AppRootProps } from '@grafana/data';
import { locationService, PluginPage } from '@grafana/runtime';

import { DeviceApproval } from './DeviceApproval';
import { Devices } from './Devices';

/** Routes: /a/nethinwei-gfctl-app/device?code=… approves a login; anything else lists the user's devices. */
export function App(_props: AppRootProps) {
  const [location, setLocation] = useState(locationService.getLocation());
  useEffect(
    () =>
      locationService
        .getHistory()
        .listen((l: { pathname: string; search: string }) => setLocation(l as typeof location)),
    []
  );

  const isDevice = /\/device\/?$/.test(location.pathname);
  const code = new URLSearchParams(location.search).get('code') ?? '';
  return (
    <PluginPage pageNav={isDevice ? { text: 'Approve a gfctl login' } : undefined}>
      {isDevice ? <DeviceApproval key={code} initialCode={code} /> : <Devices />}
    </PluginPage>
  );
}
