import React from 'react';

import { config } from '@grafana/runtime';
import { Alert, InteractiveTable, LinkButton, Stack, Text } from '@grafana/ui';

import { adminRevokeDevice, adminRevokeUser, Device, listAllDevices, listDevices, revokeDevice } from '../api';
import { deviceColumns, useDeviceList } from './deviceTable';

/** The devices the signed-in user approved; server admins also see everyone's. */
export function Devices() {
  const { devices, error, run } = useDeviceList(listDevices);
  return (
    <Stack direction="column" gap={2}>
      <Text color="secondary">
        Devices where you logged in with <code>gfctl login</code>. Each one acts with your Grafana permissions. Signing
        a device out takes effect within the access token lifetime.
      </Text>
      <DeviceTable
        devices={devices}
        error={error}
        columns={deviceColumns({ onRevoke: (d) => run(() => revokeDevice(d.id)) })}
      />
      <div>
        <LinkButton variant="secondary" href="a/nethinwei-gfctl-app/device">
          Approve a login with a code
        </LinkButton>
      </div>
      {config.bootData.user.isGrafanaAdmin && <AllDevices />}
    </Stack>
  );
}

/** Every user's devices, for server admins. The plugin checks the role with Grafana as well. */
function AllDevices() {
  const { devices, error, run } = useDeviceList(listAllDevices);
  const columns = deviceColumns({
    onRevoke: (d) => run(() => adminRevokeDevice(d.id)),
    onRevokeUser: (login) => run(() => adminRevokeUser(login)),
  });
  return (
    <Stack direction="column" gap={2}>
      <Text element="h3">All devices</Text>
      <Text color="secondary">
        As a server admin you can sign out anyone&apos;s devices. Grafana cannot disable a user who used gfctl, so to
        cut someone off, sign out all their devices and delete the user or remove them from their organizations.
      </Text>
      <DeviceTable devices={devices} error={error} columns={columns} />
    </Stack>
  );
}

interface DeviceTableProps {
  devices: Device[] | null;
  error: string;
  columns: ReturnType<typeof deviceColumns>;
}

function DeviceTable({ devices, error, columns }: DeviceTableProps) {
  return (
    <>
      {error && (
        <Alert severity="error" title="Cannot load devices">
          {error}
        </Alert>
      )}
      {devices && devices.length === 0 && <Text italic>No devices.</Text>}
      {devices && devices.length > 0 && (
        <InteractiveTable columns={columns} data={devices} getRowId={(d: Device) => d.id} />
      )}
    </>
  );
}
